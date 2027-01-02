package pluginhost

import (
	"context"
	"errors"
	"os"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

const codeRuntimeRetirementUnknown = "plugin_runtime_retirement_unknown"

// Runtime owns this record BEFORE dropping any serving reference. generation 0
// means Stop the entire original host; positive generations mean Dispose only.
// A timed-out call keeps its original attempt, not another call or a PID proxy.
type runtimeHostRetirement struct {
	host        HostClient
	generations map[int64]bool
	stop        bool
	notify      GenerationSnapshot
	attempt     *runtimeRetirementAttempt
	lastErr     error
}

type runtimeRetirementAttempt struct {
	generation int64
	done       chan struct{}
	confirmed  bool // Written before done closes; read only after receiving done.
	err        error
}

// The caller holds r.mu. This is a local ownership check, never a host RPC.
func (r *Runtime) retirementGateLocked() error {
	if len(r.retirements) != 0 || (r.stopped && r.state != StateStopped) {
		return pluginerr.New(codeRuntimeRetirementUnknown, "原插件宿主或代次尚有未确认的收尾义务")
	}
	for _, host := range r.ownedHostsLocked() {
		if err := runtimeProcessRetirementError(host); err != nil {
			return err
		}
		if hybrid, ok := host.(*HybridHost); ok {
			if err := hybrid.nodeRetirementPendingError(); err != nil {
				return err
			}
		}
	}
	return nil
}

// The caller holds r.mu. Even a pre-Cmd policy owner is visible without PID/RPC.
func (r *Runtime) retirementStatusLocked(out *RuntimeStatus) {
	gate := r.retirementGateLocked()
	if gate == nil {
		return
	}
	out.RetiringCount += len(r.retirements)
	if r.stopped {
		out.State = StateStopping
	} else {
		out.State = StateDegraded
	}
	out.LastError = &FailureRecord{Code: codeRuntimeRetirementUnknown, Message: "原插件宿主、代次或 cleanup 尚未确认", Detail: "retire"}
	if out.HostStatus == nil {
		out.HostStatus = &HostStatusResult{Generations: []int64{}}
	}
	out.HostStatus.Errors = append(out.HostStatus.Errors, HostErrorRecord{Phase: "retire", Code: codeRuntimeRetirementUnknown, Message: "保留原 owner 待收取；未声明 Stopped/Disposed"})
}

func runtimeProcessRetirementError(host HostClient) error {
	switch h := host.(type) {
	case *ProcessHost:
		return h.retirementPendingError()
	case *HybridHost:
		return h.process.retirementPendingError()
	}
	return nil
}

// This is an original-object receipt, not Running/PID absence or an adopted
// wait. Every built-in Stop result must satisfy it, including a nil error.
func runtimeHostStopConfirmed(host HostClient) bool {
	switch h := host.(type) {
	case *ProcessHost:
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.generations) == 0 && len(h.retained) == 0
	case *HybridHost:
		h.mu.RLock()
		empty := len(h.nodeGenerations) == 0 && len(h.cleanupPending) == 0
		h.mu.RUnlock()
		return empty && runtimeHostStopConfirmed(h.process) && h.nodeStopReceipt()
	case *Supervisor:
		done := h.currentLaunch()
		if done == nil {
			return true // This original supervisor acquired no launch.
		}
		select {
		case <-done:
			evt := h.LastExit()
			// Supervisor's fallback code=-1 with no signal is not proof of a
			// known exit; do not convert that report into a confirmed receipt.
			return evt != nil && evt.launch == done && evt.Code != nil && (*evt.Code >= 0 || evt.Signal != "")
		default:
			return false
		}
	}
	return false
}

// Unknown HostClient implementations keep their interface contract. Built-ins
// must always supply their original receipt; nil wrapper errors add no proof.
func runtimeStopResultConfirmed(host HostClient, err error) bool {
	switch host.(type) {
	case *ProcessHost, *HybridHost, *Supervisor:
		return runtimeHostStopConfirmed(host)
	default:
		return err == nil
	}
}

func runtimeGenerationRetirementConfirmed(host HostClient, generation int64, result HostDisposeResult, err error) bool {
	if result.Generation != generation || result.State != "disposed" || runtimeProcessRetirementError(host) != nil {
		return false
	}
	switch h := host.(type) {
	case *ProcessHost:
		return !h.hasGeneration(generation)
	case *HybridHost:
		h.mu.RLock()
		usesNode, pending := h.nodeGenerations[generation], h.cleanupPending[generation]
		last := len(h.nodeGenerations) == 0
		h.mu.RUnlock()
		if h.process.hasGeneration(generation) || usesNode || pending {
			return false
		}
		return !last || h.nodeStopReceipt()
	default:
		return err == nil
	}
}

// The caller holds r.mu. Records, including in-flight calls, are part of
// ownedHostsLocked and cannot be lost when a candidate ticket is consumed.
func (r *Runtime) rememberRetirementLocked(host HostClient, generation int64) *runtimeHostRetirement {
	if host == nil {
		return nil
	}
	if r.retirements == nil {
		r.retirements = make(map[HostClient]*runtimeHostRetirement)
	}
	owned := r.retirements[host]
	if owned == nil {
		owned = &runtimeHostRetirement{host: host, generations: make(map[int64]bool)}
		r.retirements[host] = owned
	}
	if generation == 0 {
		owned.stop = true
	} else {
		owned.generations[generation] = true
	}
	return owned
}

// opMu serializes callers; no Stop, Dispose, or lifecycle RPC holds r.mu.
// Each call has a finite context. An uncooperative original call may outlive it,
// but remains owned by attempt.done and is collected, never launched again.
func (r *Runtime) collectHostRetirementLocked(ctx context.Context, owned *runtimeHostRetirement) error {
	r.syncRegistry()
	defer r.syncRegistry()
	callCtx, cancel := context.WithTimeout(ctx, defaultShutdownTimeout)
	defer cancel()
	var reports error
	for {
		r.mu.Lock()
		if r.retirements[owned.host] != owned {
			r.mu.Unlock()
			return reports
		}
		attempt := owned.attempt
		if attempt == nil {
			if err := callCtx.Err(); err != nil {
				owned.lastErr = errors.Join(pluginerr.New(codeRuntimeRetirementUnknown, "原宿主收尾未确认，保留同一 owner 待收取"), err)
				err := owned.lastErr
				r.mu.Unlock()
				return errors.Join(reports, err)
			}
			generation := int64(0)
			if !owned.stop {
				for gen := range owned.generations {
					if generation == 0 || gen < generation {
						generation = gen
					}
				}
			}
			attempt = &runtimeRetirementAttempt{generation: generation, done: make(chan struct{})}
			owned.attempt = attempt
			notify := owned.notify
			owned.notify = GenerationSnapshot{} // A lifecycle attempt is not replayed.
			r.mu.Unlock()
			go func() {
				defer close(attempt.done)
				if generation == 0 {
					var notifyErr error
					if notify.Generation != 0 {
						notifyErr = notifyProcesses(notify, "retiring")
					}
					stopErr := owned.host.Stop(callCtx)
					pending := runtimeProcessRetirementError(owned.host)
					attempt.confirmed = pending == nil && runtimeStopResultConfirmed(owned.host, stopErr)
					attempt.err = errors.Join(notifyErr, stopErr, pending)
				} else {
					result, err := owned.host.Dispose(callCtx, generation)
					pending := runtimeProcessRetirementError(owned.host)
					attempt.confirmed = pending == nil && runtimeGenerationRetirementConfirmed(owned.host, generation, result, err)
					attempt.err = errors.Join(err, pending)
				}
				if !attempt.confirmed {
					attempt.err = errors.Join(pluginerr.New(codeRuntimeRetirementUnknown, "原宿主未确认 Stop/Dispose，保留原对象及收尾义务"), attempt.err)
				}
			}()
		} else {
			r.mu.Unlock()
		}
		select {
		case <-attempt.done:
			// A completed attempt is collected exactly once, even after a timeout.
		default:
			select {
			case <-attempt.done:
			case <-callCtx.Done():
				r.mu.Lock()
				owned.lastErr = errors.Join(pluginerr.New(codeRuntimeRetirementUnknown, "原宿主收尾调用尚未返回，保留原调用待收取"), callCtx.Err())
				err := owned.lastErr
				r.mu.Unlock()
				return errors.Join(reports, err)
			}
		}
		r.mu.Lock()
		owned.attempt = nil
		owned.lastErr = attempt.err
		if !attempt.confirmed {
			r.mu.Unlock()
			r.recordFailure(codeRuntimeRetirementUnknown, "原插件宿主收尾未确认", "retire", nil)
			return errors.Join(reports, attempt.err)
		}
		// Only confirmation permits deleting serving/snapshot ownership. A
		// confirmed expected nonzero parent wait is logged by ProcessHost, not
		// promoted to an UNKNOWN leak. Report-only errors do not hold forever.
		for gen, snapshot := range r.liveSnapshots {
			if snapshot.host == owned.host && (attempt.generation == 0 || gen == attempt.generation) {
				if timer := r.retiring[gen]; timer != nil {
					timer.Stop()
				}
				delete(r.retiring, gen)
				delete(r.leases, gen)
				delete(r.liveSnapshots, gen)
			}
		}
		if attempt.generation == 0 {
			if r.host == owned.host {
				r.host = nil
				r.generationsOnHost = 0
			}
			delete(r.retirements, owned.host)
		} else {
			delete(owned.generations, attempt.generation)
			if !owned.stop && len(owned.generations) == 0 {
				delete(r.retirements, owned.host)
			}
		}
		r.mu.Unlock()
		reports = errors.Join(reports, attempt.err)
		if attempt.err != nil {
			r.recordFailure(errorCodeOr(attempt.err, CodeRuntimeUnavailable), "原宿主已收完，保留收尾报告错误", "retire-confirmed", nil)
		}
	}
}

func (r *Runtime) collectRetirementsLocked(ctx context.Context) error {
	r.mu.Lock()
	var owners []*runtimeHostRetirement
	for _, owned := range r.retirements {
		owners = append(owners, owned)
	}
	r.mu.Unlock()
	var err error
	for _, owned := range owners {
		err = errors.Join(err, r.collectHostRetirementLocked(ctx, owned))
	}
	return err
}

func (r *Runtime) stopWithRetirement(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, defaultShutdownTimeout)
	defer cancel()
	r.opMu.Lock()
	r.mu.Lock()
	if r.stopped && r.state == StateStopped {
		r.mu.Unlock()
		r.opMu.Unlock()
		return nil
	}
	r.stopped = true // Admission flag only; it is NOT a retirement receipt.
	r.state = StateStopping
	if r.restartTimer != nil {
		r.restartTimer.Stop()
		r.restartTimer = nil
	}
	for _, host := range r.ownedHostsLocked() {
		owned := r.rememberRetirementLocked(host, 0)
		if r.activeSnapshot.Generation != 0 && r.activeSnapshot.host == host && owned.attempt == nil {
			owned.notify = r.activeSnapshot
		}
	}
	if r.pending != nil && r.pending.timer != nil {
		r.pending.timer.Stop()
	}
	// All host/generation obligations above are reachable before these refs go.
	r.pending = nil
	r.activeSnapshot = GenerationSnapshot{}
	for gen, timer := range r.retiring {
		if timer != nil {
			timer.Stop()
		}
		delete(r.retiring, gen)
	}
	if r.stopBackgroundDone == nil {
		done := make(chan struct{})
		r.stopBackgroundDone = done
		go func() { r.bgWG.Wait(); close(done) }()
	}
	backgroundDone := r.stopBackgroundDone
	r.mu.Unlock()
	r.syncRegistry()
	if r.options.OnProviderDescriptors != nil {
		r.options.OnProviderDescriptors(DescriptorCollectResult{})
	}
	err := r.collectRetirementsLocked(ctx)
	r.mu.Lock()
	pending := len(r.retirements) != 0
	r.mu.Unlock()
	r.opMu.Unlock() // Background owners may need opMu to finish their original work.
	if !pending {
		select {
		case <-backgroundDone:
		case <-ctx.Done():
			err = errors.Join(err, pluginerr.New(codeRuntimeRetirementUnknown, "后台原操作尚未收完"), ctx.Err())
			pending = true
		}
	}
	r.opMu.Lock()
	if !pending && r.translationBundleDir != "" {
		if cleanupErr := os.RemoveAll(r.translationBundleDir); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
			pending = true
		} else {
			r.translationBundleDir = ""
		}
	}
	r.mu.Lock()
	if !pending && len(r.retirements) == 0 {
		r.state = StateStopped
		clear(r.leases)
	}
	r.mu.Unlock()
	r.opMu.Unlock()
	r.notifyChange()
	return err
}

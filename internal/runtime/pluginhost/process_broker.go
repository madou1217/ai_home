package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/madou1217/ai_home/internal/adapters/pluginartifact"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

// This is a projection of the existing verified artifact and actual permission
// acceptance, not another token, permission database, or plugin-supplied grant.
type processBrokerAdmission struct {
	home                                           string
	publisher                                      pluginartifact.VerifiedViews
	digest, instance, plugin, version, fingerprint string
}

func processSnapshotDeclared(manifest map[string]any) bool {
	permissions, _ := manifest["permissions"].(map[string]any)
	return permissions["processSnapshot"] == true
}

func validProcessBrokerAdmission(spec PluginSpec) bool {
	a := spec.brokerAdmission
	return spec.Runtime == "process" && processSnapshotDeclared(spec.Manifest) && a != nil &&
		a.home != "" && a.digest != "" && a.digest == spec.Digest &&
		a.instance == spec.InstanceID && a.plugin == spec.PluginID && a.version == spec.Version &&
		a.publisher.Publisher != "" && a.publisher.Grant != "" && a.fingerprint != "" &&
		a.fingerprint == pluginartifact.PermissionFingerprint(spec.Manifest) && a.publisher.Trusted(a.home)
}

const (
	snapshotArenaLimit          = 8 << 20
	snapshotRawLimit            = 1 << 20
	snapshotMetricsLimit        = 768 << 10
	snapshotStderrLimit         = 8 << 10
	snapshotBodyLimit           = 2 << 20
	snapshotFrameLimit          = snapshotBodyLimit + 4096 + 1
	snapshotRowsLimit           = 4096
	snapshotHostReserve         = 32 << 20  // Admission planning, NOT a Go RSS hard limit.
	snapshotChildReserve        = 128 << 20 // NOT a child RSS hard limit.
	snapshotRSSObservationLimit = 64 << 20  // Only the original Wait's usage.
)

type snapshotSpan struct{ off, size uint32 }
type snapshotRow struct {
	pid, ppid            int32
	rss                  uint64
	cpu, cpuTime         float64
	elapsed, args, image snapshotSpan
}
type snapshotIndex struct {
	pid int64
	row uint32
	_   uint32
}

type snapshotArena struct {
	raw                                             [snapshotRawLimit]byte
	stderr                                          [snapshotStderrLimit]byte
	readOut, readErr                                [32768]byte
	parse, redact                                   [65536]byte
	rows                                            [snapshotRowsLimit]snapshotRow
	index                                           [snapshotRowsLimit]snapshotIndex
	text                                            [4 << 20]byte
	frame                                           [snapshotFrameLimit]byte
	escape                                          [16384]byte
	rawUsed, stderrUsed, count, textUsed, frameUsed int
	metricsObservedAt                               time.Time
	metricsStartNS, metricsEndNS                    int64
}

// One shared monotonic origin, meaningful only within the same original parent
// and stdio host connection. Not an OS-wide clock or an atomic process sample.
var snapshotClockOrigin = time.Now()

// One reusable workspace across ALL ProcessHost objects/generations. Acquire
// before allocation/Start; never release while an original writer still uses it.
var snapshotCapacity = struct {
	slot  chan struct{}
	arena *snapshotArena
}{slot: make(chan struct{}, 1)}

// Rejections never allocate one large arena per incoming busy frame. Eight
// bounded original reply owners fit inside the design's 64KiB bookkeeping cap.
type brokerReject struct {
	ctx      context.Context
	frame    [2048]byte
	done     chan struct{}
	cancel   context.CancelFunc
	proc     *processPlugin
	writeErr error
}

var brokerRejectCapacity = struct {
	sync.Mutex
	owners [8]*brokerReject
}{}

// Each entry is an ORIGINAL endpoint. A retry only re-closes that object;
// firstErr is historical evidence, lastErr is the current cleanup obligation.
type snapshotEndpoint struct {
	end               io.Closer
	tried             bool
	firstErr, lastErr error
}

func (e *snapshotEndpoint) closeOriginal() {
	if e.end == nil || (e.tried && e.lastErr == nil) {
		return
	}
	err := e.end.Close()
	if errors.Is(err, os.ErrClosed) {
		err = nil
	}
	e.tried, e.lastErr = true, err
	if e.firstErr == nil {
		e.firstErr = err
	}
}
func (e *snapshotEndpoint) confirmed() bool { return e.end == nil || (e.tried && e.lastErr == nil) }

type snapshotCollectorReceipt struct {
	cmd *exec.Cmd
	// parent stdout/stderr, then the child write endpoints acquired by Pipe.
	endpoints                               [4]snapshotEndpoint
	acquired, waitCalled, waitKnown, ioDone bool
	waitErr                                 error
	maxRSS                                  uint64
}

func (r *snapshotCollectorReceipt) confirmed() bool {
	if r.acquired && (!r.waitCalled || !r.waitKnown) {
		return false
	}
	if !r.ioDone {
		return false
	}
	for i := range r.endpoints {
		if !r.endpoints[i].confirmed() {
			return false
		}
	}
	return true
}

type snapshotCleanupAttempt struct{ done chan struct{} }

type snapshotAttempt struct {
	proc             *processPlugin
	parent           *processPending
	parentID, callID string
	generation       int64
	ctx              context.Context
	cancel           context.CancelFunc
	done             chan struct{}
	arena            *snapshotArena
	children         [2]snapshotCollectorReceipt
	writeErr         error
	runErr           error
	// The run goroutine alone mutates receipts before done. After done, only
	// this one serialized cleanup attempt may touch the original endpoints.
	receiptMu    sync.Mutex
	cleanup      *snapshotCleanupAttempt
	slotReleased bool
}

func (a *snapshotAttempt) collectorsConfirmed() bool {
	for i := range a.children {
		r := &a.children[i]
		if r.cmd != nil && !r.confirmed() {
			return false
		}
	}
	return true
}
func (a *snapshotAttempt) collectorReceiptError() error {
	if !a.collectorsConfirmed() {
		return brokerError("plugin_host_broker_retirement_unknown")
	}
	return nil
}

// No locks are held by the run goroutine while doing external IO/Wait. The
// published done event is the join boundary before any same-original re-close.
func (a *snapshotAttempt) resourcesPending() bool {
	if !channelDone(a.done) {
		return true
	}
	a.receiptMu.Lock()
	defer a.receiptMu.Unlock()
	return !a.slotReleased
}
func (a *snapshotAttempt) releaseCapacityLocked() {
	if a.slotReleased || !a.collectorsConfirmed() {
		return
	}
	a.arena = nil
	a.slotReleased = true
	<-snapshotCapacity.slot // Exactly once, guarded by receiptMu.
}

// A caller is bounded; an in-flight original Close is not abandoned/replaced.
// No Wait is repeated here, including an already-consumed but UNKNOWN Wait.
func (a *snapshotAttempt) recollect(ctx context.Context) {
	select {
	case <-a.done:
	case <-ctx.Done():
		return
	}
	a.receiptMu.Lock()
	if a.slotReleased {
		a.receiptMu.Unlock()
		return
	}
	current := a.cleanup
	start := false
	if current == nil || channelDone(current.done) {
		retryable := false
		for i := range a.children {
			for j := range a.children[i].endpoints {
				e := &a.children[i].endpoints[j]
				retryable = retryable || (e.end != nil && !e.confirmed())
			}
		}
		if !retryable {
			a.receiptMu.Unlock()
			return
		} // Honest Wait UNKNOWN cannot be manufactured.
		current = &snapshotCleanupAttempt{done: make(chan struct{})}
		a.cleanup, start = current, true
	}
	a.receiptMu.Unlock()
	if start {
		go func(original *snapshotCleanupAttempt) {
			// Neither host/state/receipt locks nor a Runtime lock cover Close.
			// There is at most one such original cleanup call in flight.
			for i := range a.children {
				for j := range a.children[i].endpoints {
					if ctx.Err() != nil {
						break
					}
					a.children[i].endpoints[j].closeOriginal()
				}
			}
			a.receiptMu.Lock()
			a.releaseCapacityLocked()
			close(original.done)
			a.receiptMu.Unlock()
			a.proc.reconcileBrokers() // No auto re-dispatch of failed Close.
		}(current)
	}
	select {
	case <-current.done:
	case <-ctx.Done():
	}
}

func brokerError(code string) error { return pluginerr.New(code, "受限宿主快照请求未完成") }
func brokerCode(err error) string {
	if e, ok := pluginerr.From(err); ok {
		return e.Code
	}
	return "plugin_host_process_query_failed"
}
func channelDone(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (proc *processPlugin) brokerParentValid(a *snapshotAttempt) bool {
	proc.stateMu.Lock()
	valid := !proc.closed && !proc.retirementRequired && !proc.brokerClosed && proc.brokerPublished &&
		proc.brokerGeneration == a.generation && proc.pending[a.parentID] == a.parent &&
		!a.parent.closed && a.parent.brokerEpoch == proc.brokerEpoch && a.parent.method == "invoke" && a.parent.ctx.Err() == nil && a.ctx.Err() == nil
	admission := proc.brokerAdmission
	proc.stateMu.Unlock()
	return valid && admission != nil && admission.publisher.Trusted(admission.home)
}

// Called before any external operation, including writing a response. The
// authority is the original route/pending object, never IDs asserted in params.
func (proc *processPlugin) handleProcessBroker(id, parentID, method string, params json.RawMessage) {
	if len(id) == 0 || len(id) > 128 || len(parentID) > 128 || len(method) > 64 {
		return
	}
	proc.stateMu.Lock()
	parent := proc.pending[parentID]
	code := ""
	if method != "host.process.snapshot" {
		code = "plugin_host_permission_unsupported"
	}
	if parent == nil || parent.ctx == nil || parent.method != "invoke" || parent.brokerEpoch != proc.brokerEpoch || parent.closed || parent.ctx.Err() != nil ||
		proc.closed || proc.retirementRequired || proc.brokerClosed || !proc.brokerPublished {
		code = "plugin_host_parent_expired"
	}
	if proc.brokerAdmission == nil {
		code = "plugin_host_permission_denied"
	}
	if code == "" {
		if parent.brokerCalls >= 2 {
			code = "plugin_host_broker_budget"
		}
		for _, previous := range parent.brokerIDs {
			if previous == id {
				code = "plugin_host_broker_budget"
			}
		}
	}
	if code == "" {
		// No arbitrary path, PID, UID, argv, endpoint, or extra JSON field.
		var value map[string]json.RawMessage
		if len(params) > 256 || json.Unmarshal(params, &value) != nil || len(value) != 1 || string(value["schemaVersion"]) != "1" {
			code = "plugin_host_permission_unsupported"
		}
	}
	if code != "" {
		proc.stateMu.Unlock()
		proc.rejectBroker(id, code)
		return
	}
	if proc.brokerAttempt != nil && proc.brokerAttempt.resourcesPending() {
		proc.stateMu.Unlock()
		proc.rejectBroker(id, "plugin_host_broker_busy")
		return
	}
	select {
	case snapshotCapacity.slot <- struct{}{}:
	default:
		proc.stateMu.Unlock()
		proc.rejectBroker(id, "plugin_host_broker_busy")
		return
	}
	// All allocations in this path occur only after the one process-wide slot.
	if unsafe.Sizeof(snapshotArena{})+unsafe.Sizeof(brokerReject{})*8+unsafe.Sizeof(snapshotAttempt{})+unsafe.Sizeof(snapshotCleanupAttempt{}) > snapshotArenaLimit ||
		unsafe.Sizeof(snapshotRow{}) > 128 || unsafe.Sizeof(snapshotIndex{}) > 16 {
		<-snapshotCapacity.slot
		proc.stateMu.Unlock()
		proc.rejectBroker(id, "plugin_host_broker_budget")
		return
	}
	if snapshotCapacity.arena == nil {
		snapshotCapacity.arena = new(snapshotArena)
	}
	ctx, cancel := context.WithTimeout(parent.ctx, 2*time.Second)
	a := &snapshotAttempt{proc: proc, parent: parent, parentID: parentID, callID: id,
		generation: proc.brokerGeneration, ctx: ctx, cancel: cancel, done: make(chan struct{}), arena: snapshotCapacity.arena}
	parent.brokerIDs[parent.brokerCalls] = id
	parent.brokerCalls++
	proc.brokerAttempt = a
	proc.stateMu.Unlock()
	context.AfterFunc(ctx, func() {
		if !channelDone(a.done) {
			proc.reconcileBrokers()
		}
	})
	go a.run()
}

func (a *snapshotAttempt) run() {
	defer a.finish()
	w := a.arena
	w.rawUsed, w.stderrUsed, w.count, w.textUsed, w.frameUsed = 0, 0, 0, 0, 0
	w.metricsObservedAt, w.metricsStartNS, w.metricsEndNS = time.Time{}, 0, 0
	err := error(nil)
	if !a.proc.brokerParentValid(a) {
		err = brokerError("plugin_host_parent_expired")
	}
	if err == nil {
		err = collectProcessSnapshot(a, w)
	}
	if err == nil {
		err = a.collectorReceiptError()
	}
	if err == nil && !a.proc.brokerParentValid(a) {
		err = brokerError("plugin_host_parent_expired")
	}
	if err == nil {
		err = w.encodeSnapshot(a.callID)
	}
	a.runErr = err
	if err != nil {
		w.encodeError(a.callID, brokerCode(err))
	}
	// Never publish a valid late snapshot. Expiration errors are also bounded.
	if !a.proc.brokerParentValid(a) {
		return
	}
	success := err == nil
	a.writeErr = a.proc.writeOwnedBroker(a.ctx, w.frame[:w.frameUsed], func() bool {
		return (!success || a.collectorReceiptError() == nil) && a.proc.brokerParentValid(a)
	})
}

func (a *snapshotAttempt) finish() {
	// The original Wait call, readers/cancellation callback and response Write
	// have returned. Their *confirmation* is a separate gate for slot release;
	// a returned-but-UNKNOWN original Wait must not be manufactured or repeated.
	clear(a.arena.raw[:])
	clear(a.arena.stderr[:])
	clear(a.arena.text[:])
	clear(a.arena.frame[:])
	a.receiptMu.Lock()
	close(a.done) // All original runner/IO/writer work joined before re-close.
	a.releaseCapacityLocked()
	a.receiptMu.Unlock()
	a.cancel()
	a.proc.reconcileBrokers()
}

// Unlike the ordinary writer this function's actual Write/done is owned by
// snapshotAttempt or brokerReject, which remains reachable after ctx returns.
func (proc *processPlugin) writeOwnedBroker(ctx context.Context, frame []byte, valid func() bool) error {
	select {
	case proc.writeSlot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-proc.writeSlot }()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if valid != nil && !valid() {
		return brokerError("plugin_host_parent_expired")
	}
	n, err := proc.stdin.Write(frame) // Already includes LF; no append/copy/Marshal.
	if n != len(frame) && err == nil {
		err = io.ErrShortWrite
	}
	return err
}

func (proc *processPlugin) rejectBroker(id, code string) {
	brokerRejectCapacity.Lock()
	slot := -1
	for i, owner := range brokerRejectCapacity.owners {
		if owner == nil {
			slot = i
			break
		}
	}
	if slot < 0 {
		brokerRejectCapacity.Unlock()
		return
	} // No native work; caller times out truthfully.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	r := &brokerReject{ctx: ctx, done: make(chan struct{}), cancel: cancel, proc: proc}
	brokerRejectCapacity.owners[slot] = r
	brokerRejectCapacity.Unlock()
	// IDs <=128 bytes; static code and preallocated 2KiB frame, escaped before IO.
	b := r.frame[:0]
	b = append(b, `{"id":`...)
	b = appendJSONBytes(b, []byte(id))
	b = append(b, `,"error":{"code":`...)
	b = strconv.AppendQuote(b, code)
	b = append(b, `,"message":"bounded host request rejected"}}`...)
	b = append(b, '\n')
	proc.stateMu.Lock()
	if proc.closed || proc.retirementRequired {
		proc.stateMu.Unlock()
		close(r.done)
		cancel()
		brokerRejectCapacity.Lock()
		brokerRejectCapacity.owners[slot] = nil
		brokerRejectCapacity.Unlock()
		return
	}
	proc.brokerRejects[slot] = r
	proc.stateMu.Unlock()
	proc.publishRetirement()
	context.AfterFunc(ctx, func() {
		if !channelDone(r.done) {
			proc.reconcileBrokers()
		}
	})
	go func() {
		r.writeErr = proc.writeOwnedBroker(ctx, b, nil)
		close(r.done)
		cancel()
		brokerRejectCapacity.Lock()
		brokerRejectCapacity.owners[slot] = nil
		brokerRejectCapacity.Unlock()
		proc.reconcileBrokers()
	}()
}

func (proc *processPlugin) cancelBrokerParent(id string) {
	proc.stateMu.Lock()
	if a := proc.brokerAttempt; a != nil && a.parentID == id && !channelDone(a.done) {
		a.cancel()
	}
	proc.stateMu.Unlock()
}
func (proc *processPlugin) closeBrokers() {
	proc.stateMu.Lock()
	proc.brokerClosed = true
	if a := proc.brokerAttempt; a != nil {
		a.cancel()
	}
	for _, r := range proc.brokerRejects {
		if r != nil {
			r.cancel()
		}
	}
	proc.stateMu.Unlock()
}
func (proc *processPlugin) brokerPendingLocked(onlyCancelled bool) bool {
	if a := proc.brokerAttempt; a != nil && a.resourcesPending() {
		if !onlyCancelled || channelDone(a.done) || a.ctx.Err() != nil {
			return true
		}
	}
	for _, r := range proc.brokerRejects {
		if r != nil && !channelDone(r.done) && (!onlyCancelled || r.ctx.Err() != nil) {
			return true
		}
	}
	return false
}
func (proc *processPlugin) publishRetirement() {
	if proc.onRetirement != nil {
		proc.onRetirement(proc, false)
	} // Bool is not authority.
}
func (proc *processPlugin) reconcileBrokers() {
	proc.stateMu.Lock()
	retiring := proc.retirementRequired || proc.closed
	proc.stateMu.Unlock()
	if retiring {
		proc.stopOriginal(false)
		return
	}
	// trackRetirement reads the current COMPLETE owner under host -> state locks.
	// No asynchronously captured broker-only boolean may erase another duty.
	proc.publishRetirement()
}
func (proc *processPlugin) recollectBrokers(ctx context.Context) {
	proc.stateMu.Lock()
	original := proc.brokerAttempt
	proc.stateMu.Unlock()
	if original != nil {
		original.recollect(ctx)
	}
}

func (w *snapshotArena) textSpan(b []byte) (snapshotSpan, error) {
	if len(b) > len(w.text)-w.textUsed {
		return snapshotSpan{}, brokerError("plugin_host_broker_budget")
	}
	p := snapshotSpan{uint32(w.textUsed), uint32(len(b))}
	copy(w.text[w.textUsed:], b)
	w.textUsed += len(b)
	return p, nil
}
func (w *snapshotArena) span(p snapshotSpan) []byte { return w.text[int(p.off):int(p.off+p.size)] }

// Count JSON escaping before touching the destination. No full DTO Marshal,
// unbounded string copies, or post-allocation size check.
func escapedJSONSize(b []byte) int {
	size := 2
	for _, c := range b {
		if c < 32 {
			size += 6
		} else if c == '\\' || c == '"' {
			size += 2
		} else {
			size++
		}
	}
	return size
}
func appendJSONBytes(dst []byte, b []byte) []byte {
	const hex = "0123456789abcdef"
	dst = append(dst, '"')
	for _, c := range b {
		if c < 32 {
			dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&15])
		} else if c == '\\' || c == '"' {
			dst = append(dst, '\\', c)
		} else {
			dst = append(dst, c)
		}
	}
	return append(dst, '"')
}
func (w *snapshotArena) encodeSnapshot(id string) error {
	if w.metricsObservedAt.IsZero() || w.metricsStartNS < 0 || w.metricsEndNS <= w.metricsStartNS {
		return brokerError("plugin_host_process_query_failed")
	}
	b := w.frame[:0]
	b = append(b, `{"id":`...)
	b = appendJSONBytes(b, []byte(id))
	b = append(b, `,"result":`...)
	bodyStart := len(b)
	b = append(b, `{"schemaVersion":1,"scope":"current-effective-user","imageSource":"ps.comm","observedAt":`...)
	b = strconv.AppendQuote(b, w.metricsObservedAt.UTC().Format(time.RFC3339Nano))
	b = append(b, `,"metricsWindow":{"clock":"original-parent-host-monotonic","startNs":`...)
	b = strconv.AppendInt(b, w.metricsStartNS, 10)
	b = append(b, `,"endNs":`...)
	b = strconv.AppendInt(b, w.metricsEndNS, 10)
	b = append(b, `},"truncated":false,"warnings":["non_atomic_ps_comm_not_executable_attestation","pcpu_is_lifetime_average","cpu_counters_quantized_non_atomic_window"],"processes":[`...)
	for i := 0; i < w.count; i++ {
		row := &w.rows[i]
		// Numeric fields + keys are below 512B; escaped lengths are known first.
		need := 512 + escapedJSONSize(w.span(row.elapsed)) + escapedJSONSize(w.span(row.args)) + escapedJSONSize(w.span(row.image))
		if need+3 > snapshotBodyLimit-(len(b)-bodyStart) || need > len(w.frame)-len(b)-64 {
			return brokerError("plugin_host_broker_budget")
		}
		if i != 0 {
			b = append(b, ',')
		}
		b = append(b, `{"pid":`...)
		b = strconv.AppendInt(b, int64(row.pid), 10)
		b = append(b, `,"ppid":`...)
		b = strconv.AppendInt(b, int64(row.ppid), 10)
		b = append(b, `,"rssKb":`...)
		b = strconv.AppendUint(b, row.rss, 10)
		b = append(b, `,"pcpu":`...)
		b = strconv.AppendFloat(b, row.cpu, 'f', 3, 64)
		b = append(b, `,"cpuTimeSeconds":`...)
		b = strconv.AppendFloat(b, row.cpuTime, 'f', 3, 64)
		b = append(b, `,"etime":`...)
		b = appendJSONBytes(b, w.span(row.elapsed))
		b = append(b, `,"argsRedacted":`...)
		b = appendJSONBytes(b, w.span(row.args))
		b = append(b, `,"image":`...)
		b = appendJSONBytes(b, w.span(row.image))
		b = append(b, '}')
	}
	b = append(b, `]}}`...)
	b = append(b, '\n')
	w.frameUsed = len(b)
	return nil
}
func (w *snapshotArena) encodeError(id, code string) {
	b := w.frame[:0]
	b = append(b, `{"id":`...)
	b = appendJSONBytes(b, []byte(id))
	b = append(b, `,"error":{"code":`...)
	b = strconv.AppendQuote(b, code)
	b = append(b, `,"message":"bounded snapshot failed"}}`...)
	b = append(b, '\n')
	w.frameUsed = len(b)
}

// Safe enums only; native stderr/argv are never used as outward error messages.
func snapshotBudget(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return brokerError("plugin_host_parent_expired")
	}
	if strings.HasPrefix(brokerCode(err), "plugin_host_") {
		return err
	}
	return brokerError("plugin_host_process_query_failed")
}

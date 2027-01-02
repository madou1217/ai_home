package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"
)

// candidateHostLocked is called with opMu held. At the recycle threshold,
// prepare on a separate socket; keep the old host usable until commit and
// activation succeed. A lease can still arrive between prepare and activate.
func (r *Runtime) candidateHostLocked(ctx context.Context) (HostClient, error) {
	r.mu.Lock()
	if err := r.retirementGateLocked(); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	existing := r.host
	recycle := existing != nil && r.generationsOnHost >= r.recycleAfterGenerations && r.totalLeasesLocked() == 0
	r.mu.Unlock()
	if existing != nil && !recycle {
		return existing, nil
	}
	r.mu.Lock()
	r.hostSeq++
	seq := r.hostSeq
	r.mu.Unlock()

	var client HostClient
	var err error
	if r.options.SupervisorFactory != nil {
		client, err = r.options.SupervisorFactory(seq)
	} else {
		socketPath := strings.TrimSpace(r.options.SocketPath)
		// 第 2 个及以后的宿主必须用不同的 IPC 地址。
		//
		// POSIX 上是 unix socket：旧进程还持有时新进程 bind 会失败，所以必须换名。
		// Windows 上是 named pipe，而 **多个进程可以监听同一个 pipe 名**，连接会被
		// 轮询分给其中一个。宿主重启（崩溃恢复、代次回收）后如果沿用同名 pipe，
		// prepare 与 activate 可能落到不同进程——后者没有前者的 candidates，
		// 于是报 plugin_generation_unknown（真机实测就是这个症状）。
		// 因此 Windows 同样要加序号后缀，确保一次运行只有一个宿主持有该地址。
		if seq > 1 {
			defaultSock := socketPath
			if defaultSock == "" {
				defaultSock = ResolvePluginSocket(r.options.AIHomeDir, runtime.GOOS)
			}
			if runtime.GOOS == "windows" {
				socketPath = defaultSock + fmt.Sprintf("-r%d", seq)
			} else {
				socketPath = strings.TrimSuffix(defaultSock, ".sock") + fmt.Sprintf("-r%d.sock", seq)
			}
		}
		nodeHost, nodeErr := NewSupervisor(SupervisorOptions{
			AIHomeDir:   r.options.AIHomeDir,
			RepoRoot:    r.options.RepoRoot,
			SocketPath:  socketPath,
			HostVersion: r.options.HostVersion,
			NodePath:    r.options.NodePath,
			NodeArgs:    r.options.NodeArgs,
			EntryPath:   r.options.EntryPath,
			HooksPath:   r.options.HooksPath,
			OnLog:       r.options.OnLog,
			OnExit:      func(evt ExitEvent) { r.handleUnexpectedExit(client, evt) },
		})
		if nodeErr != nil {
			return nil, nodeErr
		}
		// Node 后端继续承载 JS 插件并提供数据面 socket；process 后端承载任意语言插件。
		hybrid := NewHybridHost(nodeHost, NewProcessHost(r.options.OnLog))
		hybrid.process.onExit = func(generation int64) {
			r.handleChildExit(hybrid, generation, ExitEvent{At: time.Now().UTC()})
		}
		hybrid.SetLog(r.options.OnLog)
		client = hybrid
	}
	if err != nil {
		if client == nil {
			return nil, err
		}
		r.mu.Lock()
		owned := r.rememberRetirementLocked(client, 0)
		r.mu.Unlock()
		return nil, errors.Join(err, r.collectHostRetirementLocked(ctx, owned))
	}
	if client == nil {
		return nil, fmt.Errorf("插件宿主 factory 未返回原 host")
	}
	if err := client.Start(ctx); err != nil {
		r.mu.Lock()
		owned := r.rememberRetirementLocked(client, 0)
		r.mu.Unlock()
		return nil, errors.Join(err, r.collectHostRetirementLocked(ctx, owned))
	}

	if existing == nil {
		r.mu.Lock()
		r.host = client
		r.generationsOnHost = 0
		r.mu.Unlock()
	}
	return client, nil
}

func (r *Runtime) handleUnexpectedExit(host HostClient, evt ExitEvent) {
	r.handleChildExit(host, 0, evt)
}

// A process plugin is private to one generation. A JS child can serve multiple
// generations, but only on the connection that reported the exit. Candidate
// failures are handled by prepare/activate/discard; draining generations already
// have a retirement deadline. Neither should interrupt a healthy publication.
func (r *Runtime) handleChildExit(host HostClient, processGeneration int64, evt ExitEvent) {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	r.mu.Lock()
	active := r.activeSnapshot
	if r.stopped || active.Generation == 0 || active.host != host {
		r.mu.Unlock()
		return
	}
	prefix := "插件宿主意外退出"
	if processGeneration != 0 {
		if processGeneration != active.Generation {
			r.mu.Unlock()
			return
		}
		prefix = "process 插件意外退出"
	} else if h, ok := host.(*HybridHost); ok {
		s, _ := h.node.(*Supervisor)
		if !h.usesNode(active.Generation) || (evt.launch != nil && (s == nil || evt.launch != s.currentLaunch())) {
			r.mu.Unlock()
			return
		}
	}
	r.rememberRetirementLocked(host, active.Generation)
	r.activeSnapshot = GenerationSnapshot{}
	r.host = nil
	r.generationsOnHost = 0
	if !r.lastRecovery.IsZero() && time.Since(r.lastRecovery) < recoveryStabilityWindow {
		r.consecutiveFailures++
	} else {
		r.consecutiveFailures = 0
	}
	r.state = StateDegraded
	r.mu.Unlock()

	// Stop admitting new work. Existing leases (including healthy siblings)
	// release only their own generation and transport when they drain.
	r.recordFailure(CodeHostExited, formatExitDetail(prefix, &evt), evt.Stderr, evt.Code)
	r.syncRegistry()
	if r.options.OnProviderDescriptors != nil {
		r.options.OnProviderDescriptors(DescriptorCollectResult{})
	}
	r.retireLocked(context.Background(), active.Generation)
	r.notifyChange()
	r.scheduleRecovery()
}

// ownedHostsLocked includes private candidates and draining predecessors.
// The caller holds r.mu, and must drop it before any stop or dispose RPC.
func (r *Runtime) ownedHostsLocked() []HostClient {
	var hosts []HostClient
	add := func(host HostClient) {
		if host == nil {
			return
		}
		for _, seen := range hosts {
			if seen == host {
				return
			}
		}
		hosts = append(hosts, host)
	}
	add(r.host)
	if r.pending != nil {
		add(r.pending.host)
	}
	for _, snap := range r.liveSnapshots {
		add(snap.host)
	}
	for host := range r.retirements {
		add(host)
	}
	return hosts
}

func (r *Runtime) dropCandidateLocked(ctx context.Context, host HostClient, generation int64) error {
	err := r.releaseHostGenerationLocked(ctx, host, generation)
	return errors.Join(err, r.stopIfIdleLocked(ctx))
}

func (r *Runtime) releaseHostGenerationLocked(ctx context.Context, host HostClient, generation int64) error {
	if host == nil {
		return nil
	}
	r.mu.Lock()
	shared := r.host == host || (r.pending != nil && r.pending.host == host && r.pending.generation != generation)
	for gen, snapshot := range r.liveSnapshots {
		if gen != generation && snapshot.host == host {
			shared = true
		}
	}
	target := generation
	if !shared {
		target = 0 // A private candidate/predecessor owns the entire original host.
	}
	owned := r.rememberRetirementLocked(host, target)
	r.mu.Unlock()
	err := r.collectHostRetirementLocked(ctx, owned)
	if err != nil {
		r.syncRegistry() // The same retirement gate revokes external discovery.
	}
	return err
}

func (r *Runtime) stopIfIdleLocked(ctx context.Context) error {
	r.mu.Lock()
	if r.pending != nil || len(r.liveSnapshots) > 0 || r.activeSnapshot.Generation != 0 {
		r.mu.Unlock()
		return nil
	}
	host := r.host
	if host == nil {
		r.mu.Unlock()
		return nil
	}
	owned := r.rememberRetirementLocked(host, 0)
	// Keep r.host as well as the retirement record until original Stop confirms.
	r.mu.Unlock()
	return r.collectHostRetirementLocked(ctx, owned)
}

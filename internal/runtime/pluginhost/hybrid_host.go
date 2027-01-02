package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

// HybridHost 按 manifest.runtime 把插件分给两个后端：
//   - node    → 现有 Supervisor（JS 插件运行时）
//   - process → ProcessHost（任意语言，行分隔 JSON-RPC）
//
// Node 后端同时提供数据面 socket；process 插件通过 Runtime.Invoke 调用。
// 一个能力只属于一个后端，Invoke 按 prepare 结果的贡献项路由。
type HybridHost struct {
	node    HostClient
	process *ProcessHost

	// Runtime.opMu serializes the lifecycle. Calls and status reads may race
	// preparation and retirement; every prepared or draining JS generation owns
	// a share of the supervisor until Dispose, not just the latest publication.
	mu               sync.RWMutex
	nodeGenerations  map[int64]bool
	cleanupPending   map[int64]bool
	nodeStopReturned bool
	nodeStopErr      error
	log              func(string)
}

func NewHybridHost(node HostClient, process *ProcessHost) *HybridHost {
	if process == nil {
		process = NewProcessHost(nil)
	}
	return &HybridHost{node: node, process: process, nodeGenerations: make(map[int64]bool), cleanupPending: make(map[int64]bool)}
}

// SetLog 注入宿主日志出口（仅用于诊断；为空时不输出）。
func (host *HybridHost) SetLog(log func(string)) {
	if host == nil {
		return
	}
	host.mu.Lock()
	host.log = log
	host.mu.Unlock()
}

func (host *HybridHost) Start(ctx context.Context) error {
	// Node 后端按需启动：process-only 代次不需要 Node 进程。
	return host.process.Start(ctx)
}

func (host *HybridHost) Stop(ctx context.Context) error {
	// Even a disconnected/PID0 node may still own an unconfirmed original
	// wait. Never skip that original object or clear its maps on wrapper nil.
	nodeErr := host.stopNode(ctx)
	return errors.Join(nodeErr, host.process.Stop(ctx))
}

func (host *HybridHost) stopNode(ctx context.Context) error {
	if host.node == nil {
		return nil
	}
	err := host.node.Stop(ctx)
	confirmed := runtimeStopResultConfirmed(host.node, err)
	host.mu.Lock()
	host.nodeStopReturned, host.nodeStopErr = true, err
	if confirmed {
		clear(host.nodeGenerations)
		clear(host.cleanupPending) // Only the original whole-node stop discharges all.
	}
	host.mu.Unlock()
	if !confirmed {
		return errors.Join(pluginerr.New(codeRuntimeRetirementUnknown, "原 JS 宿主 wait/IO 收取尚未确认"), err)
	}
	return err
}

func (host *HybridHost) nodeStopReceipt() bool {
	if host.node == nil {
		return true
	}
	switch host.node.(type) {
	case *ProcessHost, *HybridHost, *Supervisor:
		return runtimeHostStopConfirmed(host.node) // Fresh original receipt, never cached nil.
	default:
		host.mu.RLock()
		defer host.mu.RUnlock()
		return host.nodeStopReturned && host.nodeStopErr == nil
	}
}

func (host *HybridHost) nodeRetirementPendingError() error {
	host.mu.RLock()
	defer host.mu.RUnlock()
	if len(host.cleanupPending) != 0 {
		return pluginerr.New(codeRuntimeRetirementUnknown, "原 JS 代次 cleanup 尚未确认")
	}
	return nil
}

func (host *HybridHost) usesNode(generation int64) bool {
	host.mu.RLock()
	defer host.mu.RUnlock()
	return host.nodeGenerations[generation]
}

func (host *HybridHost) Prepare(ctx context.Context, generation int64, plugins []PluginSpec) (HostPrepareResult, error) {
	if generation <= 0 {
		return HostPrepareResult{}, pluginerr.New(CodeGenerationInvalid, "插件代次无效")
	}
	host.mu.RLock()
	var pending []int64
	for gen := range host.cleanupPending {
		pending = append(pending, gen)
	}
	host.mu.RUnlock()
	slices.Sort(pending)
	for _, gen := range pending {
		// Runtime.opMu serializes this with retirement attempts. Recollect the
		// same original node obligation, not a fresh host or live generation.
		if _, err := host.Dispose(ctx, gen); err != nil {
			return HostPrepareResult{}, err
		}
	}
	if err := host.nodeRetirementPendingError(); err != nil {
		return HostPrepareResult{}, err
	}
	if host.usesNode(generation) || host.process.hasGeneration(generation) {
		return HostPrepareResult{}, pluginerr.New("plugin_generation_duplicate", "插件代次已存在")
	}
	nodePlugins := make([]PluginSpec, 0, len(plugins))
	processPlugins := make([]PluginSpec, 0)
	for _, spec := range plugins {
		if strings.EqualFold(strings.TrimSpace(spec.Runtime), "process") {
			processPlugins = append(processPlugins, spec)
		} else {
			nodePlugins = append(nodePlugins, spec)
		}
	}
	result := HostPrepareResult{Generation: generation, State: "prepared"}
	var processResult, nodeResult HostPrepareResult
	var processErr, nodeErr error
	runNode := len(nodePlugins) > 0
	if runNode && host.node == nil {
		return HostPrepareResult{}, pluginerr.New(CodeRuntimeUnavailable, "缺少 JS 插件宿主")
	}
	var prepWG sync.WaitGroup
	if len(processPlugins) > 0 {
		prepWG.Go(func() { processResult, processErr = host.process.Prepare(ctx, generation, processPlugins) })
	}
	if runNode {
		prepWG.Go(func() {
			host.mu.Lock()
			startNode := len(host.nodeGenerations) == 0
			if startNode {
				host.nodeStopReturned, host.nodeStopErr = false, nil
			}
			host.mu.Unlock()
			if startNode {
				if nodeErr = host.node.Start(ctx); nodeErr != nil {
					return
				}
			} else if !host.node.Running() {
				// A fresh connection cannot own a predecessor's generations.
				nodeErr = pluginerr.New(CodeRuntimeUnavailable, "JS 插件宿主已断开")
				return
			}
			host.mu.Lock()
			host.nodeGenerations[generation] = true
			host.mu.Unlock()
			nodeResult, nodeErr = host.node.Prepare(ctx, generation, nodePlugins)
		})
	}
	prepWG.Wait()
	if processErr != nil || nodeErr != nil || (runNode && nodeResult.State != "prepared") {
		// The caller may already have cancelled. Reclaim just this candidate on
		// both backends, preserving the original diagnostics and any live leases.
		_, _ = host.Dispose(context.Background(), generation)
		if processErr != nil {
			return HostPrepareResult{}, processErr
		}
		return nodeResult, nodeErr
	}
	result.Contributions = append(processResult.Contributions, nodeResult.Contributions...)
	result.ProcessContributions = processResult.ProcessContributions
	result.Diagnostics = append(processResult.Diagnostics, nodeResult.Diagnostics...)
	result.Errors = append(processResult.Errors, nodeResult.Errors...)
	return result, nil
}

func (host *HybridHost) Activate(ctx context.Context, generation int64, retainPrevious bool) (HostActivateResult, error) {
	usesNode := host.usesNode(generation)
	if !usesNode && !host.process.hasGeneration(generation) {
		return HostActivateResult{}, pluginerr.New(CodeGenerationUnknown, "没有准备好的插件代次")
	}
	if usesNode && !host.node.Running() {
		return HostActivateResult{}, pluginerr.New(CodeRuntimeUnavailable, "JS 插件宿主已断开")
	}
	// Each process belongs to one generation. Only switch the shared JS host
	// after all of the candidate's private processes have accepted activation.
	if err := host.process.activatePlugins(ctx, generation, retainPrevious); err != nil {
		return HostActivateResult{}, err
	}
	if usesNode {
		reply, err := host.node.Activate(ctx, generation, true)
		if err != nil {
			return HostActivateResult{}, err
		}
		if reply.Generation != generation || reply.State != "active" || !host.node.Running() {
			return HostActivateResult{}, pluginerr.New(CodeRuntimeUnavailable, "JS 插件激活未确认")
		}
	}
	activated, err := host.process.publish(generation)
	if err != nil {
		return HostActivateResult{}, err
	}
	if !retainPrevious && activated.Previous != 0 && activated.Previous != generation {
		_, _ = host.Dispose(ctx, activated.Previous)
	}
	return activated, nil
}

func (host *HybridHost) backend(generation int64, id string) (HostClient, error) {
	if host.process.route(generation, id) != nil {
		return host.process, nil
	}
	if host.usesNode(generation) {
		return host.node, nil
	}
	// Never implicitly start Node for an unknown contribution, e.g. after the
	// last JS plugin was disabled or a late call to a retired generation.
	return nil, pluginerr.New("plugin_process_route_missing", "没有插件承载该能力："+id)
}

func (host *HybridHost) Invoke(ctx context.Context, generation int64, contributionID string, value any, timeout time.Duration) (json.RawMessage, error) {
	backend, err := host.backend(generation, contributionID)
	if err != nil {
		return nil, err
	}
	return backend.Invoke(ctx, generation, contributionID, value, timeout)
}

func (host *HybridHost) InvokeRaw(ctx context.Context, generation int64, contributionID string, value any, timeout time.Duration) (json.RawMessage, []byte, error) {
	backend, err := host.backend(generation, contributionID)
	if err != nil {
		return nil, nil, err
	}
	if rawClient, ok := backend.(HostRawClient); ok {
		return rawClient.InvokeRaw(ctx, generation, contributionID, value, timeout)
	}
	raw, err := backend.Invoke(ctx, generation, contributionID, value, timeout)
	return raw, nil, err
}

func (host *HybridHost) InvokeReverse(ctx context.Context, generation int64, contributionID string, value any, timeout time.Duration, onCall func(context.Context, string, json.RawMessage) (any, error)) (json.RawMessage, error) {
	backend, err := host.backend(generation, contributionID)
	if err != nil {
		return nil, err
	}
	reverse, ok := backend.(HostReverseClient)
	if !ok {
		return nil, pluginerr.New("plugin_rpc_invalid", "当前宿主不支持反向调用")
	}
	return reverse.InvokeReverse(ctx, generation, contributionID, value, timeout, onCall)
}

func (host *HybridHost) Dispose(ctx context.Context, generation int64) (HostDisposeResult, error) {
	if generation <= 0 {
		return HostDisposeResult{}, pluginerr.New(CodeGenerationInvalid, "插件代次无效")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	result, processErr := host.process.Dispose(ctx, generation)
	host.mu.Lock()
	usesNode := host.nodeGenerations[generation] || host.cleanupPending[generation]
	if usesNode {
		// Transfer before deleting the serving membership. Retries must see
		// this obligation even after usesNode(generation) becomes false.
		host.cleanupPending[generation] = true
		delete(host.nodeGenerations, generation)
	}
	last := len(host.nodeGenerations) == 0
	host.mu.Unlock()
	if !usesNode {
		return result, processErr
	}
	var nodeErr error
	if last {
		cleanup, cancel := context.WithTimeout(ctx, defaultShutdownTimeout)
		nodeErr = host.stopNode(cleanup)
		cancel()
	} else {
		_, nodeErr = host.disposeNode(ctx, generation)
	}
	host.mu.RLock()
	pending := host.cleanupPending[generation]
	host.mu.RUnlock()
	if pending {
		result.State = "unknown"
		result.Errors = append(result.Errors, HostErrorRecord{Phase: "retire", Code: codeRuntimeRetirementUnknown, Message: "原 JS 代次 cleanup 尚未确认"})
	}
	return result, errors.Join(processErr, nodeErr)
}

func (host *HybridHost) disposeNode(ctx context.Context, generation int64) (HostDisposeResult, error) {
	cleanup, cancel := context.WithTimeout(ctx, defaultShutdownTimeout)
	defer cancel()
	// Supervisor.Dispose can return disposed/nil without an RPC when its
	// client is unavailable. Bind the original client+launch around that call;
	// such a fallback is not an acknowledgement unless the original node's
	// actual wait/IO receipt independently confirms that it has retired.
	supervisor, concrete := host.node.(*Supervisor)
	var originalLaunch <-chan struct{}
	clientStillOriginal := func() bool { return true }
	if concrete {
		supervisor.mu.Lock()
		client, launch := supervisor.client, supervisor.exitCh
		supervisor.mu.Unlock()
		originalLaunch = launch
		clientStillOriginal = func() bool {
			supervisor.mu.Lock()
			same := client != nil && launch != nil && supervisor.client == client && supervisor.exitCh == launch
			supervisor.mu.Unlock()
			return same && !client.Closed()
		}
	}
	disposed, err := host.node.Dispose(cleanup, generation)
	confirmed := err == nil && disposed.Generation == generation && disposed.State == "disposed"
	if concrete {
		confirmed = confirmed && clientStillOriginal()
		if supervisor.currentLaunch() == originalLaunch && runtimeHostStopConfirmed(supervisor) {
			// This is a local disposal result based on a genuine original node
			// retirement receipt, not a fabricated RPC acknowledgement or wait.
			confirmed = true
			disposed = HostDisposeResult{Generation: generation, State: "disposed"}
		}
	}
	if confirmed {
		host.mu.Lock()
		delete(host.cleanupPending, generation)
		host.mu.Unlock()
	} else {
		disposed = HostDisposeResult{Generation: generation, State: "unknown"}
		err = errors.Join(pluginerr.New(codeRuntimeRetirementUnknown, "原 JS 代次回收未确认"), err)
	}
	if err != nil {
		host.mu.RLock()
		log := host.log
		host.mu.RUnlock()
		if log != nil {
			log(fmt.Sprintf("JS plugin generation %d cleanup result: %s", generation, errorCodeOr(err, CodeRuntimeUnavailable)))
		}
	}
	return disposed, err
}

func (host *HybridHost) Status(ctx context.Context) (HostStatusResult, error) {
	result := HostStatusResult{Generations: []int64{}}
	if host.nodeRunning() {
		nodeStatus, err := host.node.Status(ctx)
		if err == nil {
			result = nodeStatus
		}
	}
	processStatus, err := host.process.Status(ctx)
	if err != nil {
		return result, err
	}
	result.ActiveGeneration = processStatus.ActiveGeneration
	if len(processStatus.Errors) != 0 {
		result.Errors = append(result.Errors, processStatus.Errors...)
	}
	seen := map[int64]bool{}
	for _, generation := range result.Generations {
		seen[generation] = true
	}
	for _, generation := range processStatus.Generations {
		if !seen[generation] {
			result.Generations = append(result.Generations, generation)
		}
	}
	slices.Sort(result.Generations)
	return result, nil
}

func (host *HybridHost) Ping(ctx context.Context) error {
	if host.nodeRunning() {
		if err := host.node.Ping(ctx); err != nil {
			return err
		}
	}
	return host.process.Ping(ctx)
}

func (host *HybridHost) SocketPath() string {
	if !host.nodeRunning() {
		return ""
	}
	return host.node.SocketPath()
}

func (host *HybridHost) Token() string {
	if !host.nodeRunning() {
		return ""
	}
	return host.node.Token()
}

func (host *HybridHost) PID() int {
	if !host.nodeRunning() {
		return host.process.PID()
	}
	return host.node.PID()
}

func (host *HybridHost) Running() bool {
	if host.nodeRunning() {
		return true
	}
	return host.process.Running()
}

func (host *HybridHost) nodeRunning() bool {
	host.mu.RLock()
	defer host.mu.RUnlock()
	return len(host.nodeGenerations) != 0 && host.node.Running()
}

var (
	_ HostClient    = (*HybridHost)(nil)
	_ HostRawClient = (*HybridHost)(nil)
)

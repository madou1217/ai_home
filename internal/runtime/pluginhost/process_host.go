package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
	"github.com/madou1217/ai_home/internal/runtime/runtimebin"
)

// ProcessHost 是语言无关插件运行时：每个 process 插件一个子进程，走行分隔 JSON-RPC。
//
// 它不是 JavaScript 宿主协议（帧/二进制 payload）的替代，而是给任意语言插件的最小通道：
//
//	请求  {"id":"...","method":"prepare|activate|invoke|dispose|status|shutdown","params":{...}}
//	响应  {"id":"...","result":{...}} 或 {"id":"...","error":{"code":"...","message":"..."}}
//
// JavaScript 运行时插件由 Supervisor 承载；任意语言的 process 插件由本文件承载，二者由 HybridHost 路由。
type ProcessHost struct {
	onLog       func(string)
	onExit      func(int64)
	mu          sync.Mutex
	generations map[int64]processGeneration
	active      int64
	retained    map[*processPlugin]struct{} // Original Cmd/policy obligations, never PID adoption.
}

// A candidate may use the same instance and contribution IDs as a serving
// generation. Publish the whole route table together, never one plugin at a time.
type processGeneration struct {
	procs  []*processPlugin
	routes map[string]*processPlugin
}

type processPlugin struct {
	lifecycle                          bool
	cmd                                *exec.Cmd
	stdin                              io.WriteCloser
	reader                             *bufio.Reader
	stderr                             *tailBuffer
	writeSlot                          chan struct{}
	retiring                           bool
	stateMu                            sync.Mutex
	nextID                             int64
	pending                            map[string]*processPending
	stopOnce                           sync.Once
	stopMu                             sync.Mutex
	preStartPipes                      []io.Closer
	started                            bool
	pipeErr                            error
	sandboxCleanup                     func() error
	onRetirement                       func(*processPlugin, bool)
	onWait                             func(bool, error)
	waitKnown                          bool
	waitErr                            error
	cleanupErr                         error
	instanceID                         string
	closed                             bool
	retirementRequired, sandboxCleaned bool
	brokerAdmission                    *processBrokerAdmission
	bridge                             *processBridgeController
	brokerGeneration                   int64
	brokerEpoch                        uint64
	brokerPublished, brokerClosed      bool
	brokerAttempt                      *snapshotAttempt
	brokerRejects                      [8]*brokerReject
}

type processPending struct {
	replies     chan processReply
	onCall      func(context.Context, string, json.RawMessage) (any, error)
	ctx         context.Context
	method      string
	closed      bool
	brokerCalls uint8
	brokerEpoch uint64
	brokerIDs   [2]string
}

type processReply struct {
	value json.RawMessage
	err   error
}

type tailBuffer struct {
	mu    sync.Mutex
	value []byte
	limit int
}

func (buffer *tailBuffer) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	buffer.value = append(buffer.value, data...)
	if buffer.limit > 0 && len(buffer.value) > buffer.limit {
		buffer.value = buffer.value[len(buffer.value)-buffer.limit:]
	}
	return len(data), nil
}

func (buffer *tailBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return string(buffer.value)
}

func NewProcessHost(onLog func(string)) *ProcessHost {
	return &ProcessHost{onLog: onLog, generations: make(map[int64]processGeneration), retained: make(map[*processPlugin]struct{})}
}

func (host *ProcessHost) Start(context.Context) error { return host.retirementPendingError() }

func (host *ProcessHost) Stop(ctx context.Context) error {
	_, err := host.Dispose(ctx, 0)
	return err
}

func stopProcesses(procs []*processPlugin) {
	var wg sync.WaitGroup
	for _, proc := range procs {
		if proc != nil {
			wg.Go(proc.stop)
		}
	}
	wg.Wait()
}

func (host *ProcessHost) Prepare(ctx context.Context, generation int64, plugins []PluginSpec) (HostPrepareResult, error) {
	if err := host.retirementPendingError(); err != nil {
		return HostPrepareResult{}, err
	}
	if generation <= 0 {
		return HostPrepareResult{}, pluginerr.New(CodeGenerationInvalid, "插件代次无效")
	}
	result := HostPrepareResult{Generation: generation, State: "prepared"}
	specs := make([]PluginSpec, 0, len(plugins))
	for _, spec := range plugins {
		if strings.ToLower(strings.TrimSpace(spec.Runtime)) != "process" {
			continue
		}
		if len(manifestContributions(spec.Manifest)) == 0 {
			return HostPrepareResult{}, pluginerr.New("plugin_process_contributions_missing", "process 插件没有声明 contributes")
		}
		specs = append(specs, spec)
	}
	if len(specs) == 0 {
		return result, nil
	}
	started := make([]*processPlugin, len(specs))
	errs := make([]error, len(specs))
	if len(specs) == 1 {
		started[0], errs[0] = host.startPlugin(ctx, generation, specs[0])
	} else {
		var wg sync.WaitGroup
		for i, spec := range specs {
			wg.Add(1)
			go func(idx int, s PluginSpec) {
				defer wg.Done()
				started[idx], errs[idx] = host.startPlugin(ctx, generation, s)
			}(i, spec)
		}
		wg.Wait()
	}
	for _, err := range errs {
		if err != nil {
			stopProcesses(started)
			return HostPrepareResult{}, err
		}
	}
	routes := make(map[string]*processPlugin)
	for i, spec := range specs {
		contributions := manifestContributions(spec.Manifest)
		for _, id := range contributions {
			routes[id] = started[i]
		}
		result.Contributions = append(result.Contributions, contributions...)
	}
	result.ProcessContributions = slices.Clone(result.Contributions)
	host.mu.Lock()
	if _, exists := host.generations[generation]; exists {
		host.mu.Unlock()
		stopProcesses(started)
		return HostPrepareResult{}, pluginerr.New("plugin_generation_duplicate", "插件代次已存在")
	}
	host.generations[generation] = processGeneration{procs: started, routes: routes}
	host.mu.Unlock()
	return result, nil
}

func (host *ProcessHost) startPlugin(ctx context.Context, generation int64, spec PluginSpec) (*processPlugin, error) {
	argv := spec.ExecArgv
	if len(argv) == 0 {
		argv = []string{spec.EntryPath}
	}
	command := argv[0]
	if strings.HasPrefix(command, "./") || strings.HasPrefix(command, "../") {
		command = filepath.Join(spec.Directory, command)
	}
	command = runtimebin.PluginCommand(command)
	env := runtimebin.WithNodeEnv(processEnvironment(spec.ExecEnv), runtimebin.ResolveNode(""))
	cmd, cleanup, err := newProcessSandboxCommand(spec, command, argv[1:], env)
	proc := &processPlugin{
		cmd: cmd, sandboxCleanup: cleanup, onRetirement: host.trackRetirement, instanceID: spec.InstanceID,
		stderr: &tailBuffer{limit: 8192}, pending: map[string]*processPending{}, writeSlot: make(chan struct{}, 1),
	}
	if err == nil && spec.bridgeAdmission != nil {
		proc.bridge, err = newProcessBridgeController(proc, spec)
	}
	if err != nil {
		// Allocation may have failed after acquiring a policy but before Cmd.
		proc.stop()
		return nil, errors.Join(err, proc.retirementError())
	}
	if validProcessBrokerAdmission(spec) {
		admission := *spec.brokerAdmission
		admission.publisher.Entries = nil // Only immutable trust identity is needed.
		proc.brokerAdmission, proc.brokerGeneration = &admission, generation
	}
	proc.onWait = func(known bool, waitErr error) {
		if host.onLog != nil && cmd.Process != nil {
			exitCode := -1
			if cmd.ProcessState != nil {
				exitCode = cmd.ProcessState.ExitCode()
			}
			host.onLog(fmt.Sprintf("plugin_sandbox_original_wait pid=%d known=%t exit=%d error=%t", cmd.Process.Pid, known, exitCode, waitErr != nil))
		}
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		proc.stop()
		return nil, errors.Join(pluginerr.New(codeProcessSandboxPipe, "无法建立隔离插件 stdio 管道"), err, proc.retirementError())
	}
	proc.stdin = stdin
	proc.preStartPipes = append(proc.preStartPipes, stdin)
	if child, ok := cmd.Stdin.(io.Closer); ok {
		proc.preStartPipes = append(proc.preStartPipes, child)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		proc.stop()
		return nil, errors.Join(pluginerr.New(codeProcessSandboxPipe, "无法建立隔离插件 stdio 管道"), err, proc.retirementError())
	}
	proc.preStartPipes = append(proc.preStartPipes, stdout)
	if child, ok := cmd.Stdout.(io.Closer); ok {
		proc.preStartPipes = append(proc.preStartPipes, child)
	}
	proc.reader = bufio.NewReader(stdout)
	cmd.Stderr = proc.stderr
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		// A failed Start normally has no Process. If one was returned, retain
		// the same Cmd and reap it before deleting its private policy.
		proc.stop()
		return nil, errors.Join(pluginerr.New(codeProcessSandboxStart, "process 插件隔离启动失败"), err, proc.retirementError())
	}
	proc.started = true
	proc.preStartPipes = nil // Successful Start transferred child ends to os/exec.
	go func() {
		if proc.readLoop() && host.onExit != nil {
			// The generation is unique, including across failed preparations. Never
			// wait for the publisher from inside stopOnce or with a process lock.
			host.onExit(generation)
		}
	}()
	prepareCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	childSpec := spec
	if proc.bridge != nil {
		childSpec.Configuration = map[string]any{} // Upstream credentials remain host-private.
	}
	response, err := proc.call(prepareCtx, "prepare", map[string]any{
		"generation": generation,
		"plugins":    []PluginSpec{childSpec},
	})
	if err != nil {
		proc.stop()
		return nil, errors.Join(err, proc.retirementError())
	}
	if !processAccepted(response, "prepared") {
		proc.stop()
		return nil, errors.Join(pluginerr.New(CodeCandidateRejected, "process 插件拒绝准备："+spec.InstanceID), proc.retirementError())
	}
	var caps struct {
		Lifecycle int `json:"lifecycleVersion"`
	}
	if json.Unmarshal(response, &caps) == nil {
		proc.lifecycle = caps.Lifecycle == 1
	}
	if proc.bridge != nil && !proc.lifecycle {
		proc.stop()
		return nil, errors.Join(pluginerr.New(CodeCandidateRejected, "proxyBridge 必须声明 lifecycleVersion:1，不能在 prepare/activate 提前监听"), proc.retirementError())
	}
	host.log("process plugin ready: " + spec.InstanceID)
	return proc, nil
}

// Older process plugins acknowledge lifecycle requests with {ok:true}.
func processAccepted(raw json.RawMessage, state string) bool {
	var reply struct {
		State string `json:"state"`
		OK    *bool  `json:"ok"`
	}
	if json.Unmarshal(raw, &reply) != nil || (reply.OK != nil && !*reply.OK) {
		return false
	}
	return reply.State == state || (reply.State == "" && reply.OK != nil)
}

func (host *ProcessHost) hasGeneration(generation int64) bool {
	host.mu.Lock()
	defer host.mu.Unlock()
	_, ok := host.generations[generation]
	return ok
}

func (host *ProcessHost) activatePlugins(ctx context.Context, generation int64, retainPrevious bool) error {
	if err := host.retirementPendingError(); err != nil {
		return err
	}
	host.mu.Lock()
	procs := host.generations[generation].procs
	host.mu.Unlock()
	for _, proc := range procs {
		raw, err := proc.call(ctx, "activate", map[string]any{"generation": generation, "retainPrevious": retainPrevious})
		if err != nil {
			return err
		}
		if !processAccepted(raw, "active") {
			return pluginerr.New(CodeCandidateRejected, "process 插件拒绝激活")
		}
	}
	return nil
}

func (host *ProcessHost) publish(generation int64) (HostActivateResult, error) {
	if err := host.retirementPendingError(); err != nil {
		return HostActivateResult{}, err
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	// The first child can close its pipe while a later child (or the shared
	// JS host) is still activating. Do not retire a healthy predecessor for it.
	for _, proc := range host.generations[generation].procs {
		if !proc.alive() {
			return HostActivateResult{}, pluginerr.New(CodeHostExited, "process 插件在激活期间退出")
		}
	}
	previous := host.active
	if previous != generation {
		for _, proc := range host.generations[previous].procs {
			proc.closeBrokers()
		}
	}
	for _, proc := range host.generations[generation].procs {
		proc.stateMu.Lock()
		proc.brokerPublished = true
		proc.brokerClosed = false
		proc.brokerEpoch++
		proc.stateMu.Unlock()
	}
	host.active = generation
	return HostActivateResult{Generation: generation, State: "active", Previous: previous}, nil
}

func (host *ProcessHost) Activate(ctx context.Context, generation int64, retainPrevious bool) (HostActivateResult, error) {
	if !host.hasGeneration(generation) {
		return HostActivateResult{}, pluginerr.New(CodeGenerationUnknown, "没有准备好的插件代次")
	}
	if err := host.activatePlugins(ctx, generation, retainPrevious); err != nil {
		return HostActivateResult{}, err
	}
	activated, err := host.publish(generation)
	if err != nil {
		return HostActivateResult{}, err
	}
	if !retainPrevious && activated.Previous > 0 && activated.Previous != generation {
		if _, err := host.Dispose(ctx, activated.Previous); err != nil {
			return activated, err
		}
	}
	return activated, nil
}

func (host *ProcessHost) route(generation int64, contributionID string) *processPlugin {
	host.mu.Lock()
	defer host.mu.Unlock()
	return host.generations[generation].routes[contributionID]
}

func (host *ProcessHost) Invoke(ctx context.Context, generation int64, contributionID string, value any, timeout time.Duration) (json.RawMessage, error) {
	return host.InvokeReverse(ctx, generation, contributionID, value, timeout, nil)
}

func (host *ProcessHost) InvokeReverse(ctx context.Context, generation int64, contributionID string, value any, timeout time.Duration, onCall func(context.Context, string, json.RawMessage) (any, error)) (json.RawMessage, error) {
	if err := host.retirementPendingError(); err != nil {
		return nil, err
	}
	proc := host.route(generation, contributionID)
	if proc == nil {
		return nil, pluginerr.New("plugin_process_route_missing", "没有 process 插件承载该能力："+contributionID)
	}
	if proc.bridge != nil {
		return proc.bridge.invoke(ctx, contributionID, value, timeout)
	}
	return proc.InvokeReverse(ctx, generation, contributionID, value, timeout, onCall)
}

func (host *ProcessHost) trackRetirement(proc *processPlugin, _ bool) {
	// All publishers (stop, ctx, done, reject, cleanup) serialize here and inspect
	// current complete ownership, rather than applying a stale caller boolean.
	// Lock order matches publish()/Dispose(): host -> state; no IO/Wait here.
	host.mu.Lock()
	proc.stateMu.Lock()
	pending := proc.currentRetirementPendingLocked()
	if pending {
		if host.retained == nil {
			host.retained = make(map[*processPlugin]struct{})
		}
		host.retained[proc] = struct{}{}
	} else {
		delete(host.retained, proc)
	}
	proc.stateMu.Unlock()
	host.mu.Unlock()
	if pending {
		host.log("plugin_sandbox_original_retirement_unknown")
	}
}

func (host *ProcessHost) retirementPendingError() error {
	host.mu.Lock()
	defer host.mu.Unlock()
	if len(host.retained) != 0 {
		return pluginerr.New("plugin_sandbox_retirement_unknown", "原 process、管道或隔离策略尚有未确认的收尾义务")
	}
	return nil
}

func (host *ProcessHost) retainedErrorsLocked() []HostErrorRecord {
	var out []HostErrorRecord
	for proc := range host.retained {
		out = append(out, HostErrorRecord{InstanceID: proc.instanceID, Phase: "retire", Code: "plugin_sandbox_retirement_unknown", Message: "原 Cmd wait、管道 close 或隔离策略 cleanup 尚未确认"})
	}
	return out
}

func (host *ProcessHost) Dispose(_ context.Context, generation int64) (HostDisposeResult, error) {
	host.mu.Lock()
	var stopped []*processPlugin
	for proc := range host.retained {
		stopped = append(stopped, proc) // Retry only original cleanup; never repeat Cmd.Wait.
	}
	for gen, group := range host.generations {
		if generation == 0 || gen == generation {
			// Transfer ORIGINAL owners BEFORE removing the last route/reference.
			if host.retained == nil {
				host.retained = make(map[*processPlugin]struct{})
			}
			for _, proc := range group.procs {
				proc.stateMu.Lock()
				proc.retirementRequired = true
				proc.brokerClosed = true
				proc.stateMu.Unlock()
				host.retained[proc] = struct{}{}
			}
			delete(host.generations, gen)
			stopped = append(stopped, group.procs...)
		}
	}
	if generation == 0 || host.active == generation {
		host.active = 0
	}
	host.mu.Unlock()
	stopProcesses(stopped)
	host.mu.Lock()
	unknown := host.retainedErrorsLocked()
	host.mu.Unlock()
	if len(unknown) != 0 {
		return HostDisposeResult{Generation: generation, State: "unknown", Errors: unknown}, pluginerr.New("plugin_sandbox_retirement_unknown", "原 process 或隔离策略尚有未确认的收尾义务")
	}
	return HostDisposeResult{Generation: generation, State: "disposed"}, nil
}

func (host *ProcessHost) Status(context.Context) (HostStatusResult, error) {
	host.mu.Lock()
	defer host.mu.Unlock()
	result := HostStatusResult{Generations: []int64{}, ActiveGeneration: host.active, Errors: host.retainedErrorsLocked()}
	for generation := range host.generations {
		result.Generations = append(result.Generations, generation)
	}
	slices.Sort(result.Generations)
	return result, nil
}

func (host *ProcessHost) Ping(ctx context.Context) error {
	host.mu.Lock()
	unknown := len(host.retained) != 0
	var procs []*processPlugin
	for _, group := range host.generations {
		procs = append(procs, group.procs...)
	}
	host.mu.Unlock()
	if unknown {
		return pluginerr.New("plugin_sandbox_retirement_unknown", "原 process 或隔离策略尚有未确认的收尾义务")
	}
	for _, proc := range procs {
		if _, err := proc.call(ctx, "status", map[string]any{}); err != nil {
			return err
		}
	}
	return nil
}

func (host *ProcessHost) SocketPath() string { return "" }
func (host *ProcessHost) Token() string      { return "" }
func (host *ProcessHost) PID() int {
	host.mu.Lock()
	defer host.mu.Unlock()
	if pid := host.generations[host.active].livePID(); pid != 0 {
		return pid
	}
	for _, group := range host.generations {
		if pid := group.livePID(); pid != 0 {
			return pid
		}
	}
	return 0
}

func (group processGeneration) livePID() int {
	for _, proc := range group.procs {
		if proc.alive() {
			return proc.cmd.Process.Pid
		}
	}
	return 0
}

func (proc *processPlugin) alive() bool {
	proc.stateMu.Lock()
	defer proc.stateMu.Unlock()
	return !proc.closed
}

func (host *ProcessHost) Running() bool {
	return host.PID() != 0
}

func (host *ProcessHost) log(message string) {
	if host.onLog != nil && strings.TrimSpace(message) != "" {
		host.onLog(message)
	}
}

func (proc *processPlugin) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return proc.callWith(ctx, method, params, nil)
}

func (proc *processPlugin) callWith(ctx context.Context, method string, params any, onCall func(context.Context, string, json.RawMessage) (any, error)) (json.RawMessage, error) {
	proc.stateMu.Lock()
	if proc.closed || proc.retirementRequired {
		proc.stateMu.Unlock()
		return nil, pluginerr.New("plugin_rpc_closed", "process 插件已退出")
	}
	proc.nextID++
	id := fmt.Sprintf("%d", proc.nextID)
	pending := &processPending{replies: make(chan processReply, 1), onCall: onCall, ctx: ctx, method: method, brokerEpoch: proc.brokerEpoch}
	proc.pending[id] = pending
	proc.stateMu.Unlock()
	defer func() {
		proc.stateMu.Lock()
		pending.closed = true
		delete(proc.pending, id)
		proc.stateMu.Unlock()
		proc.cancelBrokerParent(id)
	}()

	request, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err := proc.writeLine(ctx, method, request); err != nil {
		if ctx.Err() != nil {
			return nil, pluginerr.New("plugin_rpc_timeout", "process 插件写入超时")
		}
		return nil, pluginerr.New("plugin_rpc_closed", "process 插件写入失败："+err.Error())
	}
	select {
	case <-ctx.Done():
		// A caller owns one RPC, not the lifetime of this shared plugin.
		// Its cancelled status request must not kill concurrent lifecycle work
		// or leave every contribution routed to a permanently closed process.
		// The deferred pending removal discards a late response safely; only
		// generation disposal and host shutdown own process termination.
		return nil, pluginerr.New("plugin_rpc_timeout", "process 插件调用超时")
	case reply := <-pending.replies:
		return reply.value, reply.err
	}
}

const maxProcessLineBytes = 4 << 20

var errProcessLineTooLong = errors.New("process 插件响应超过上限")

func readBoundedLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(line)+len(part) > limit+1 {
			return nil, errProcessLineTooLong
		}
		line = append(line, part...)
		if err == bufio.ErrBufferFull {
			continue
		}
		return line, err
	}
}

// readLoop returns true on spontaneous EOF, false on explicit disposal.
func (proc *processPlugin) readLoop() bool {
	defer proc.stop()
	for {
		line, err := readBoundedLine(proc.reader, maxProcessLineBytes)
		if len(line) > 0 {
			proc.handleLine(line)
		}
		if err != nil {
			proc.stateMu.Lock()
			unexpected := !proc.closed
			proc.closed = true
			pending := make([]*processPending, 0, len(proc.pending))
			for _, item := range proc.pending {
				pending = append(pending, item)
			}
			proc.stateMu.Unlock()
			for _, item := range pending {
				select {
				case item.replies <- processReply{err: pluginerr.New("plugin_rpc_closed", "process 插件已退出")}:
				default: // The final response was already delivered before EOF.
				}
			}
			return unexpected
		}
	}
}

func (proc *processPlugin) handleLine(line []byte) {
	var message struct {
		ID     string          `json:"id"`
		Parent string          `json:"parent"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &message) != nil || message.ID == "" {
		return
	}
	if message.Parent != "" && strings.HasPrefix(message.Method, "host.process.") {
		proc.handleProcessBroker(message.ID, message.Parent, message.Method, message.Params)
		return
	}
	if message.Parent != "" && message.Method != "" {
		proc.stateMu.Lock()
		pending := proc.pending[message.Parent]
		proc.stateMu.Unlock()
		if pending == nil || pending.onCall == nil {
			proc.writeResponse(message.ID, nil, pluginerr.New("plugin_rpc_invalid", "反向调用父请求不存在"))
			return
		}
		go func() {
			result, err := pending.onCall(context.Background(), message.Method, message.Params)
			proc.writeResponse(message.ID, result, err)
		}()
		return
	}
	proc.stateMu.Lock()
	pending := proc.pending[message.ID]
	proc.stateMu.Unlock()
	if pending == nil {
		return
	}
	if message.Error != nil {
		pending.replies <- processReply{err: pluginerr.New(firstNonEmpty(message.Error.Code, "plugin_rpc_error"), message.Error.Message)}
		return
	}
	value := message.Result
	if len(value) == 0 {
		value = json.RawMessage("null")
	}
	pending.replies <- processReply{value: value}
}

func (proc *processPlugin) writeResponse(id string, result any, callErr error) {
	payload := map[string]any{"id": id}
	if callErr != nil {
		code := "plugin_rpc_error"
		message := callErr.Error()
		if coded, ok := pluginerr.From(callErr); ok {
			code = firstNonEmpty(coded.Code, code)
			message = coded.Message
		}
		payload["error"] = map[string]any{"code": code, "message": message}
	} else {
		payload["result"] = result
	}
	encoded, _ := json.Marshal(payload)
	_ = proc.writeLine(context.Background(), "response", encoded)
}

// InvokeReverse 允许 process 插件在 invoke 中通过 call 帧反向调用网关。
func (proc *processPlugin) InvokeReverse(ctx context.Context, generation int64, contributionID string, value any, timeout time.Duration, onCall func(context.Context, string, json.RawMessage) (any, error)) (json.RawMessage, error) {
	callCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return proc.callWith(callCtx, "invoke", map[string]any{
		"generation": generation, "contributionId": contributionID, "value": value,
	}, onCall)
}

// EOF and explicit disposal can race. Neither a closed transport nor a failed
// handshake relieves us of reaping the child and the cmd's stderr pipe.
func (proc *processPlugin) stop() { proc.stopOriginal(true) }

// Async notifications may finish policy collection, but never recursively
// re-dispatch a failed endpoint Close. Explicit Stop/Dispose may retry it once.
func (proc *processPlugin) stopOriginal(recollect bool) {
	proc.stateMu.Lock()
	proc.retirementRequired = true
	proc.stateMu.Unlock()
	proc.publishRetirement()
	proc.closeBrokers()
	bridgeCtx, bridgeCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	proc.stopBridge(bridgeCtx) // Native IO outside host/state/stop mutexes.
	bridgeCancel()
	proc.stopMu.Lock()
	defer proc.stopMu.Unlock()
	proc.stopOnce.Do(func() {
		proc.stateMu.Lock()
		proc.closed = true
		proc.stateMu.Unlock()
		if proc.cmd != nil && proc.cmd.Process != nil {
			_ = proc.cmd.Process.Kill()
		}
		var pipeErr error
		if !proc.started {
			// No Start owns these endpoints, including cmd.Stdin's child reader.
			for _, end := range proc.preStartPipes {
				if err := end.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
					pipeErr = errors.Join(pipeErr, err)
				}
			}
		} else if proc.stdin != nil {
			if err := proc.stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				pipeErr = err
			}
		}
		var waitErr error
		waitKnown := proc.cmd == nil || proc.cmd.Process == nil // No child was acquired.
		if !waitKnown {
			waitErr = proc.cmd.Wait() // Exactly the original Cmd, exactly once.
			waitKnown = proc.cmd.ProcessState != nil
		}
		proc.stateMu.Lock()
		proc.waitKnown, proc.waitErr, proc.pipeErr = waitKnown, waitErr, pipeErr
		proc.stateMu.Unlock()
		if proc.onWait != nil && proc.cmd != nil && proc.cmd.Process != nil {
			proc.onWait(waitKnown, waitErr)
		}
	})
	if recollect {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		proc.recollectBrokers(ctx) // Join same work/cleanup; bounded caller, no repeated Wait.
		cancel()
	}
	proc.stateMu.Lock()
	waitKnown, pipeErr := proc.waitKnown, proc.pipeErr
	brokerPending := proc.brokerPendingLocked(false) || (proc.bridge != nil && proc.bridge.pendingLocked(true))
	policyPending := !proc.sandboxCleaned
	proc.stateMu.Unlock()
	if waitKnown && pipeErr == nil && !brokerPending && policyPending && proc.sandboxCleanup != nil {
		cleanupErr := proc.sandboxCleanup() // Failed removals keep their original owner.
		proc.stateMu.Lock()
		proc.cleanupErr = cleanupErr
		proc.sandboxCleaned = cleanupErr == nil
		proc.stateMu.Unlock()
	}
	proc.publishRetirement()
}

// Caller holds stateMu. A serving generation owns a known-live plugin; a
// retired/closed plugin must prove its original Wait/IO/policy AND all brokers.
func (proc *processPlugin) currentRetirementPendingLocked() bool {
	retiring := proc.retirementRequired || proc.closed
	bridgePending := proc.bridge != nil && proc.bridge.pendingLocked(retiring)
	if retiring {
		return !proc.waitKnown || proc.pipeErr != nil || proc.cleanupErr != nil ||
			(proc.sandboxCleanup != nil && !proc.sandboxCleaned) || proc.brokerPendingLocked(false) || bridgePending
	}
	return proc.pipeErr != nil || proc.cleanupErr != nil || proc.brokerPendingLocked(true) || bridgePending
}
func (proc *processPlugin) retirementPendingError() error {
	proc.stateMu.Lock()
	defer proc.stateMu.Unlock()
	if proc.currentRetirementPendingLocked() {
		return errors.Join(pluginerr.New("plugin_sandbox_retirement_unknown", "原 Cmd wait、管道、broker 或策略 cleanup 尚未确认"), proc.pipeErr, proc.cleanupErr)
	}
	return nil // Known nonzero/signal/report errors alone are not owner leaks.
}

func (proc *processPlugin) retirementError() error {
	pending := proc.retirementPendingError()
	proc.stateMu.Lock()
	defer proc.stateMu.Unlock()
	return errors.Join(pending, proc.waitErr, proc.pipeErr, proc.cleanupErr)
}

func processEnvironment(extra []string) []string {
	allow := map[string]bool{}
	for _, name := range EnvAllowlist {
		allow[name] = true
	}
	for _, name := range extra {
		allow[name] = true
	}
	env := make([]string, 0, len(allow))
	for _, item := range os.Environ() {
		name, _, found := strings.Cut(item, "=")
		if found && allow[name] {
			env = append(env, item)
		}
	}
	// Signed plugin directories are immutable. Python imports must not create
	// __pycache__ files that would invalidate artifact verification on restart.
	env = append(env, "PYTHONDONTWRITEBYTECODE=1")
	return env
}

func manifestContributions(manifest map[string]any) []string {
	out := make([]string, 0)
	list, _ := manifest["contributes"].([]any)
	for _, item := range list {
		entry, _ := item.(map[string]any)
		id, _ := entry["id"].(string)
		if strings.TrimSpace(id) != "" {
			out = append(out, id)
		}
	}
	return out
}

var _ HostClient = (*ProcessHost)(nil)

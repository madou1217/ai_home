package egress

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/egresssource"
	"github.com/madou1217/ai_home/internal/runtime/platform"
)

const (
	// DefaultStartupTimeout 与 Node STARTUP_TIMEOUT_MS 对齐（15s）。
	DefaultStartupTimeout = 15 * time.Second
	// DefaultStartupPollInterval 与 Node STARTUP_POLL_INTERVAL_MS 对齐（200ms）。
	DefaultStartupPollInterval = 200 * time.Millisecond
	// DefaultSwitchSettleDelay 与 Node SWITCH_SETTLE_MS 对齐（120ms）。
	DefaultSwitchSettleDelay = 120 * time.Millisecond
	// DefaultReapTimeout 与 Node REAP_TIMEOUT_MS 对齐（3s）。
	DefaultReapTimeout = 3 * time.Second
	// DefaultStartRetryBackoff 与 Node START_RETRY_BACKOFF_MS 对齐（60s）。
	DefaultStartRetryBackoff = 60 * time.Second
	// DefaultPlanInterval 与 Node EGRESS_POOL_PLAN_INTERVAL_MS 对齐（60s）。
	DefaultPlanInterval = 60 * time.Second
	// DefaultGeoPerTick 与 Node GEO_PER_TICK 对齐（12）。
	DefaultGeoPerTick = 12
	// DefaultProbesPerTick 与 Node PROBES_PER_TICK 对齐（6）。
	DefaultProbesPerTick = 6
	// ReconcileEveryGeoUpdates 与 Node RECONCILE_EVERY 对齐（每补 4 个节点位置重排一次车道）。
	ReconcileEveryGeoUpdates = 4
	// InitialReadyGeoLimit / InitialReadyProbeLimit 与 server.js 池就绪首轮补全对齐。
	InitialReadyGeoLimit   = 1000
	InitialReadyProbeLimit = 20

	defaultProbeBatchSize = 64
	dnsProbeHostLimit     = 3
)

// CoreProcess 抽象 mihomo 子进程句柄，便于单测注入替身。
type CoreProcess interface {
	PID() int
	SignalTerm() error
	Kill() error
	Wait() error
}

type execCoreProcess struct {
	cmd     *exec.Cmd
	pid     int
	done    chan struct{}
	waitErr error
}

func defaultSpawnCore(_ context.Context, binaryPath string, args []string) (CoreProcess, error) {
	cmd := exec.Command(binaryPath, args...)
	detachPoolCore(cmd)
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	proc := &execCoreProcess{
		cmd:  cmd,
		pid:  pid,
		done: make(chan struct{}),
	}
	go func() {
		proc.waitErr = cmd.Wait()
		close(proc.done)
	}()
	return proc, nil
}

func (p *execCoreProcess) PID() int { return p.pid }

func (p *execCoreProcess) SignalTerm() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Signal(syscall.SIGTERM)
}

func (p *execCoreProcess) Kill() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

func (p *execCoreProcess) Wait() error {
	<-p.done
	return p.waitErr
}

// DNSProbeStatus 记录启动前内核 DNS 就绪自检结果。
type DNSProbeStatus struct {
	OK      bool   `json:"ok"`
	Host    string `json:"host,omitempty"`
	Address string `json:"address,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// PoolStartResult 描述 StartPool 的执行结果。
type PoolStartResult struct {
	OK        bool   `json:"ok"`
	ProxyURL  string `json:"proxyUrl,omitempty"`
	NodeCount int    `json:"nodeCount,omitempty"`
	Error     string `json:"error,omitempty"`
}

// MaintenanceOptions 覆盖单轮维护的数量配额。
type MaintenanceOptions struct {
	GeoLimit   int
	ProbeLimit int
}

// MaintenanceResult 返回单轮后台维护完成的地理位置与上游实测更新数。
type MaintenanceResult struct {
	Geo    int    `json:"geo"`
	Probes int    `json:"probes"`
	Error  string `json:"error,omitempty"`
}

// ProbeDueOptions 控制到期节点探测的数量与模式。
type ProbeDueOptions struct {
	All   bool
	Limit int
}

type startCall struct {
	generation uint64
	done       chan struct{}
	result     PoolStartResult
}

type maintenanceCall struct {
	done   chan struct{}
	result MaintenanceResult
}

// PoolSupervisor 管理本机回环 mihomo 子进程启动、孤儿回收、DNS 自检与定期探测。
type PoolSupervisor struct {
	mgr                 *Manager
	aiHomeDir           string
	enabled             bool
	mixedPort           int
	controllerPort      int
	probePort           int
	lanePorts           []int
	startupTimeout      time.Duration
	startupPollInterval time.Duration
	switchSettleDelay   time.Duration
	reapTimeout         time.Duration
	startRetryBackoff   time.Duration
	probeInterval       time.Duration
	probeBatchSize      int
	probeConcurrency    int
	corePath            string
	coreKind            PoolCoreKind
	coreVersion         string
	globalGroup         string
	interfacesFunc      func() ([]NetInterfaceEntry, error)
	spawnCore           func(ctx context.Context, binaryPath string, args []string) (CoreProcess, error)
	killPID             func(pid int) error
	pidAlive            func(pid int) bool
	// processAlivePID 是原始 OS 进程存活判断（不经 isTrackedAlivePID 的
	// 自我跟踪），用于接管的孤儿内核存活检查与停止等待。
	processAlivePID func(pid int) bool
	ownerPID        int
	platform        string
	logger          func(string)

	mu                sync.Mutex
	generation        uint64
	started           bool
	childAlive        bool
	releasing         bool
	proc              CoreProcess
	spawnedCorePID    int
	taskLeases        int
	publishedState    *PoolStateFile
	retryGeneration   bool
	reloadInFlight    bool
	controllerSecret  string
	workDir           string
	lastError         string
	dnsProbe          *DNSProbeStatus
	nodeNames         []string
	activeNodeIndex   int
	startInFlight     *startCall
	lastFailedStartAt int64
	lastStartResult   *PoolStartResult
	probeLoopCancel   context.CancelFunc
	probeLoopDone     chan struct{}
	ensureWG          sync.WaitGroup
}

func newPoolSupervisor(mgr *Manager, opts ManagerOptions) *PoolSupervisor {
	enabled := true
	if opts.Enabled != nil {
		enabled = *opts.Enabled
	}
	mixedPort := opts.MixedPort
	if mixedPort <= 0 {
		mixedPort = DefaultMixedPort
	}
	controllerPort := opts.ControllerPort
	if controllerPort <= 0 {
		controllerPort = DefaultControllerPort
	}
	probePort := opts.ProbePort
	if opts.DisableProbePort {
		probePort = 0
	} else if probePort <= 0 {
		probePort = DefaultProbePort
	}
	laneSlots := opts.LaneSlots
	if opts.DisableLanes {
		laneSlots = 0
	} else if laneSlots <= 0 {
		laneSlots = DefaultLaneSlots
	}
	laneBase := opts.LanePortBase
	if laneBase <= 0 {
		laneBase = DefaultLanePortBase
	}
	var lanePorts []int
	if laneSlots > 0 {
		lanePorts = make([]int, laneSlots)
		for i := 0; i < laneSlots; i++ {
			lanePorts[i] = laneBase + i
		}
	}

	startupTimeout := opts.StartupTimeout
	if startupTimeout <= 0 {
		startupTimeout = DefaultStartupTimeout
	}
	pollInterval := opts.StartupPollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultStartupPollInterval
	}
	settle := opts.SwitchSettleDelay
	if opts.DisableSwitchSettle {
		settle = 0
	} else if settle <= 0 {
		settle = DefaultSwitchSettleDelay
	}
	reapTimeout := opts.ReapTimeout
	if reapTimeout <= 0 {
		reapTimeout = DefaultReapTimeout
	}
	retryBackoff := opts.StartRetryBackoff
	if retryBackoff == 0 {
		retryBackoff = DefaultStartRetryBackoff
	} else if retryBackoff < 0 {
		retryBackoff = 0
	}
	probeInterval := opts.ProbeInterval
	if opts.DisableProbeLoop {
		probeInterval = 0
	} else if probeInterval <= 0 {
		probeInterval = DefaultProbeIntervalMS * time.Millisecond
	}
	probeBatch := opts.ProbeBatchSize
	if probeBatch <= 0 {
		probeBatch = defaultProbeBatchSize
	}
	probeConcurrency := opts.ProbeConcurrency
	if probeConcurrency <= 0 {
		probeConcurrency = DefaultProbeConcurrency
	}
	spawnCore := opts.SpawnCore
	if spawnCore == nil {
		spawnCore = defaultSpawnCore
	}
	killPID := opts.KillPID
	if killPID == nil {
		killPID = platform.Terminate
	}
	ownerPID := opts.OwnerPID
	if ownerPID <= 0 {
		ownerPID = os.Getpid()
	}

	return &PoolSupervisor{
		mgr:                 mgr,
		aiHomeDir:           strings.TrimSpace(opts.AIHomeDir),
		enabled:             enabled,
		mixedPort:           mixedPort,
		controllerPort:      controllerPort,
		probePort:           probePort,
		lanePorts:           lanePorts,
		startupTimeout:      startupTimeout,
		startupPollInterval: pollInterval,
		switchSettleDelay:   settle,
		reapTimeout:         reapTimeout,
		startRetryBackoff:   retryBackoff,
		probeInterval:       probeInterval,
		probeBatchSize:      probeBatch,
		probeConcurrency:    probeConcurrency,
		corePath:            strings.TrimSpace(opts.CorePath),
		coreKind:            PoolCoreMihomo,
		globalGroup:         mihomoGlobalGroup,
		interfacesFunc:      opts.InterfacesFunc,
		spawnCore:           spawnCore,
		killPID:             killPID,
		ownerPID:            ownerPID,
		platform:            strings.TrimSpace(opts.Platform),
		logger:              mgr.logger,
	}
}

func (s *PoolSupervisor) isTrackedAlivePID(pid int) bool {
	if s == nil || pid <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.childAlive && s.spawnedCorePID > 0 && pid == s.spawnedCorePID {
		return true
	}
	if (s.started || s.startInFlight != nil) && pid == s.ownerPID {
		return true
	}
	return false
}

// Ready 返回出口池子进程是否就绪。
func (s *PoolSupervisor) Ready() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started && s.childAlive
}

// IsStarting 返回当前是否有启动过程正在进行。
func (s *PoolSupervisor) IsStarting() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startInFlight != nil
}

// ProxyURL 返回出口池默认出站代理地址；未就绪返回空串。
func (s *PoolSupervisor) ProxyURL() string {
	if !s.Ready() {
		return ""
	}
	return fmt.Sprintf("http://%s:%d", PoolBindHost, s.mixedPort)
}

// CanAttemptStart 返回当前是否允许尝试启动出口池（未处于失败退避冷却内）。
func (s *PoolSupervisor) CanAttemptStart() bool {
	if s == nil || !s.enabled {
		return false
	}
	nowMS := s.mgr.nowMS()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started && s.childAlive {
		return false
	}
	if s.lastFailedStartAt > 0 && s.startRetryBackoff > 0 && nowMS-s.lastFailedStartAt < s.startRetryBackoff.Milliseconds() {
		return false
	}
	return true
}

// LastError 返回最近一次启动或运行时错误码。
func (s *PoolSupervisor) LastError() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastError != "" {
		return s.lastError
	}
	if s.lastStartResult != nil && !s.lastStartResult.OK {
		return s.lastStartResult.Error
	}
	return ""
}

// Start 同步启动出口池（并发调用复用同一次启动结果）。
func (s *PoolSupervisor) Start(ctx context.Context) PoolStartResult {
	return s.start(ctx, nil)
}

// A queued reload cannot undo a later explicit Stop.
func (s *PoolSupervisor) start(ctx context.Context, expectedGen *uint64) PoolStartResult {
	if s == nil || !s.enabled {
		return PoolStartResult{OK: false, Error: "egress_pool_disabled"}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	requested := s.generation
	if expectedGen != nil {
		requested = *expectedGen
	}
	for {
		if s.releasing || s.generation != requested {
			s.mu.Unlock()
			return PoolStartResult{Error: "egress_pool_stopped_during_start"}
		}
		if s.started && s.childAlive {
			url := fmt.Sprintf("http://%s:%d", PoolBindHost, s.mixedPort)
			cnt := len(s.nodeNames)
			s.mu.Unlock()
			return PoolStartResult{OK: true, ProxyURL: url, NodeCount: cnt}
		}
		call := s.startInFlight
		if call == nil {
			break
		}
		s.mu.Unlock()
		select {
		case <-call.done:
			if call.generation == requested {
				return call.result
			}
			// An earlier generation was still unwinding when we arrived.
			// Its result belongs to that core, not to this restart.
			s.mu.Lock()
		case <-ctx.Done():
			return PoolStartResult{Error: "egress_pool_start_canceled"}
		}
	}
	call := &startCall{generation: requested, done: make(chan struct{})}
	s.startInFlight = call
	s.retryGeneration = false
	gen := s.generation
	s.mu.Unlock()

	result := s.startOnce(ctx, gen)
	if result.Error == errLaneRebind.Error() && s.currentGen() == gen+1 && ctx.Err() == nil {
		gen++
		result = s.startOnce(ctx, gen)
	}

	s.mu.Lock()
	if result.OK && (gen != s.generation || !s.started || !s.childAlive) {
		result = PoolStartResult{Error: "egress_pool_stopped_during_start"}
	}
	if result.OK {
		s.retryGeneration = false
	}
	if result.OK || s.retryGeneration {
		s.lastFailedStartAt = 0
	} else {
		s.lastFailedStartAt = s.mgr.nowMS()
	}
	copied := result
	s.lastStartResult = &copied
	if s.startInFlight == call {
		s.startInFlight = nil
	}
	call.result = result
	close(call.done)
	s.mu.Unlock()

	return result
}

// EnsureStarted 在满足条件时异步触发一次后台启动（未就绪、未启动中、冷却已过），不阻塞调用方。
func (s *PoolSupervisor) EnsureStarted(ctx context.Context) bool {
	if s == nil || !s.enabled {
		return false
	}
	nowMS := s.mgr.nowMS()
	s.mu.Lock()
	if s.releasing || (s.started && s.childAlive) || s.startInFlight != nil {
		s.mu.Unlock()
		return false
	}
	if s.lastFailedStartAt > 0 && s.startRetryBackoff > 0 && nowMS-s.lastFailedStartAt < s.startRetryBackoff.Milliseconds() {
		s.mu.Unlock()
		return false
	}
	s.ensureWG.Add(1)
	s.mu.Unlock()

	runCtx := context.Background()
	if ctx != nil && ctx.Err() == nil {
		// 不跟随单次 HTTP 请求取消，避免首请求结束后中途杀掉冷启动。
	}
	go func() {
		defer s.ensureWG.Done()
		_ = s.Start(runCtx)
	}()
	return true
}

func (s *PoolSupervisor) currentGen() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

func (s *PoolSupervisor) setErrorResult(errCode string) PoolStartResult {
	s.mu.Lock()
	s.lastError = errCode
	s.mu.Unlock()
	return PoolStartResult{OK: false, Error: errCode}
}

func (s *PoolSupervisor) startOnce(ctx context.Context, gen uint64) PoolStartResult {
	if ctx.Err() != nil || s.currentGen() != gen {
		return PoolStartResult{Error: "egress_pool_stopped_during_start"}
	}
	data, err := ReadProxyPoolData(s.aiHomeDir)
	if err != nil {
		return s.setErrorResult(err.Error())
	}
	nodes := usablePoolNodes(data)
	if len(nodes) == 0 {
		return s.setErrorResult("egress_pool_no_nodes")
	}

	var core *PoolCore
	if s.corePath != "" {
		explicit, explicitErr := newExplicitPoolCore(s.corePath)
		if explicitErr != nil {
			return s.setErrorResult(explicitErr.Error())
		}
		core = explicit
	} else {
		resolved, resolveErr := s.mgr.resolvePoolCore(ctx, nodes)
		if resolveErr != nil || resolved == nil {
			return s.setErrorResult("egress_pool_core_not_found")
		}
		core = resolved
	}

	stoppedMeanwhile := func() bool {
		return ctx.Err() != nil || s.currentGen() != gen
	}

	if result, adopted := s.adoptRunningPoolCore(ctx, gen, core, data, nodes); adopted {
		return result
	}
	if stoppedMeanwhile() {
		return s.setErrorResult("egress_pool_stopped_during_start")
	}
	if prior, _ := ReadPoolStateFile(s.aiHomeDir); prior == nil || prior.OwnerPID == s.ownerPID || !s.rawPIDAlive(prior.OwnerPID) {
		_ = ClearRestartHandoff(s.aiHomeDir)
	}

	s.reapOwnOrphan(ctx)
	if stoppedMeanwhile() {
		return s.setErrorResult("egress_pool_stopped_during_start")
	}

	if ControllerPortAnswers(ctx, s.controllerPort, s.mgr.httpClient) {
		return s.setErrorResult("egress_pool_controller_port_in_use")
	}
	if stoppedMeanwhile() {
		return s.setErrorResult("egress_pool_stopped_during_start")
	}

	secretBuf := make([]byte, 24)
	if _, err := rand.Read(secretBuf); err != nil {
		return s.setErrorResult("egress_pool_secret_failed")
	}
	secret := hex.EncodeToString(secretBuf)

	lanePorts, err := s.listenerPorts()
	if err != nil {
		return s.setErrorResult(err.Error())
	}
	built, err := core.BuildConfig(ctx, PoolConfigInput{
		MixedPort:      s.mixedPort,
		ControllerPort: s.controllerPort,
		Secret:         secret,
		InterfacesFunc: s.interfacesFunc,
		ProbePort:      s.probePort,
		LanePorts:      lanePorts,
		Routing:        ReadRoutingPolicy(ctx, s.aiHomeDir),
	}, nodes)
	if err != nil {
		return s.setErrorResult("egress_pool_config_failed:" + err.Error())
	}

	workDir := filepath.Join(s.aiHomeDir, "run", "egress-pool")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return s.setErrorResult("egress_pool_workdir_failed:" + err.Error())
	}
	_ = os.Chmod(workDir, 0o700)
	configPath := filepath.Join(workDir, core.ConfigFileName)
	if err := os.WriteFile(configPath, built.JSONBytes, 0o600); err != nil {
		return s.setErrorResult("egress_pool_workdir_failed:" + err.Error())
	}
	_ = os.Chmod(configPath, 0o600)
	if err := core.CheckConfig(configPath, workDir); err != nil {
		return s.setErrorResult(err.Error())
	}

	proc, err := s.spawnCore(ctx, core.Path, core.RunArgs(configPath, workDir))
	if err != nil || proc == nil {
		errMsg := "nil_process"
		if err != nil {
			errMsg = err.Error()
		}
		return s.setErrorResult("egress_pool_spawn_failed:" + errMsg)
	}

	corePID := proc.PID()
	s.mu.Lock()
	if s.generation != gen {
		s.mu.Unlock()
		terminateCoreProcess(proc)
		return s.setErrorResult("egress_pool_stopped_during_start")
	}
	s.workDir = workDir
	s.controllerSecret = secret
	s.coreKind = core.Kind
	s.coreVersion = core.Version
	s.globalGroup = core.GlobalGroup
	s.proc = proc
	s.spawnedCorePID = corePID
	s.taskLeases = 0
	s.childAlive = true
	s.lastError = ""
	s.mu.Unlock()

	exitedCh := make(chan struct{})
	go func() {
		_ = proc.Wait()
		close(exitedCh)
		s.mu.Lock()
		if s.proc == proc {
			s.childAlive = false
			s.started = false
			published := s.publishedState
			s.publishedState = nil
			s.mu.Unlock()
			s.mgr.removePoolGeneration(published)
			return
		}
		s.mu.Unlock()
	}()

	ctrl := NewControllerClient(s.controllerPort, secret, s.mgr.httpClient)
	if readyErr := s.waitForReady(ctx, ctrl, gen, exitedCh); readyErr != "" {
		s.Stop()
		return s.setErrorResult(readyErr)
	}
	if stoppedMeanwhile() {
		s.Stop()
		return s.setErrorResult("egress_pool_stopped_during_start")
	}

	dnsProbe := DNSProbeStatus{OK: true}
	if core.Engine == nil {
		// 内置回退路径沿用 DNS 可解析性自检；插件由插件自行保证。
		dnsProbe = verifyNodeResolvable(ctx, ctrl, nodes)
	}
	s.mu.Lock()
	s.dnsProbe = &dnsProbe
	s.mu.Unlock()
	if !dnsProbe.OK {
		reason := dnsProbe.Reason
		if reason == "" {
			reason = "egress_pool_dns_unresolved"
		}
		s.logger(fmt.Sprintf("egress-pool dns check failed: %s (host=%s)", reason, dnsProbe.Host))
		s.Stop()
		return s.setErrorResult(reason)
	}

	proxyURL := fmt.Sprintf("http://%s:%d", PoolBindHost, s.mixedPort)
	policy, err := ReadNodePolicyStrict(ctx, s.aiHomeDir)
	if err != nil {
		s.Stop()
		return s.setErrorResult(err.Error())
	}
	source := indexSourceNodes(data.Nodes)
	s.mgr.syncMu.Lock()
	s.mgr.health.bindSourceEntries(built.NodeEntries, source)
	activeIndex := s.mgr.health.PickBest(nil, &policy, s.mgr.nowMS())
	s.mgr.syncMu.Unlock()
	if activeIndex >= 0 && activeIndex < len(built.NodeNames) {
		if err := ctrl.SelectProxy(ctx, s.globalGroup, built.NodeNames[activeIndex]); err != nil {
			s.Stop()
			return s.setErrorResult("egress_pool_select_failed")
		}
	}

	nodeIDs := make(map[string]string, len(built.NodeEntries))
	for _, entry := range built.NodeEntries {
		nodeIDs[entry.Name] = entry.NodeID
	}
	initialState := &PoolStateFile{
		NodeIDs: nodeIDs, EngineFingerprint: engineFingerprint(nodes),
		Version:        stateFileVersion,
		OwnerPID:       s.ownerPID,
		CorePID:        corePID,
		ProxyURL:       proxyURL,
		ControllerPort: s.controllerPort,
		Secret:         secret,
		CoreKind:       string(core.Kind),
		CoreVersion:    core.Version,
		GlobalGroup:    core.GlobalGroup,
		StartedAt:      s.mgr.nowMS(),
		Lanes:          map[string]string{},
		SessionLanes:   map[string][]string{},
	}
	if err := s.activatePool(ctx, gen, initialState, built.NodeNames, activeIndex, core.ConfigFileName, workDir); err != nil {
		return s.setErrorResult(err.Error())
	}

	s.startProbeLoop(gen)
	s.mgr.triggerInitialMaintenance()
	s.mgr.EmitChanged("pool-ready")

	s.logger(fmt.Sprintf("egress-pool ready: %d nodes on %s", len(built.NodeNames), proxyURL))
	return PoolStartResult{
		OK:        true,
		ProxyURL:  proxyURL,
		NodeCount: len(built.NodeNames),
	}
}

func (s *PoolSupervisor) waitForReady(ctx context.Context, ctrl *ControllerClient, gen uint64, exitedCh <-chan struct{}) string {
	deadline := time.Now().Add(s.startupTimeout)
	for {
		if ctx.Err() != nil || s.currentGen() != gen {
			return "egress_pool_stopped_during_start"
		}
		select {
		case <-exitedCh:
			return "egress_pool_core_exited"
		default:
		}
		reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		ok, err := ctrl.Version(reqCtx)
		cancel()
		if err == nil && ok {
			select {
			case <-exitedCh:
				return "egress_pool_core_exited"
			default:
				return ""
			}
		}
		if time.Now().After(deadline) {
			return "egress_pool_startup_timeout"
		}
		timer := time.NewTimer(s.startupPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "egress_pool_stopped_during_start"
		case <-exitedCh:
			timer.Stop()
			return "egress_pool_core_exited"
		case <-timer.C:
		}
	}
}

func verifyNodeResolvable(ctx context.Context, ctrl *ControllerClient, nodes []ProxyNode) DNSProbeStatus {
	var hosts []string
	seen := make(map[string]struct{}, dnsProbeHostLimit)
	for _, entry := range nodes {
		server := strings.TrimSpace(entry.Server)
		if server == "" || IsIPLiteral(server) {
			continue
		}
		if _, dup := seen[server]; dup {
			continue
		}
		seen[server] = struct{}{}
		hosts = append(hosts, server)
		if len(hosts) >= dnsProbeHostLimit {
			break
		}
	}
	if len(hosts) == 0 {
		return DNSProbeStatus{OK: true}
	}
	for _, host := range hosts {
		addr, err := ctrl.DNSQuery(ctx, host, "A")
		if err != nil || addr == "" {
			continue
		}
		if IsTUNAddress(addr) {
			return DNSProbeStatus{
				OK:      false,
				Host:    host,
				Address: addr,
				Reason:  "egress_pool_dns_fake_ip",
			}
		}
		return DNSProbeStatus{
			OK:      true,
			Host:    host,
			Address: addr,
		}
	}
	return DNSProbeStatus{
		OK:     false,
		Host:   hosts[0],
		Reason: "egress_pool_dns_unresolved",
	}
}

func (s *PoolSupervisor) reapOwnOrphan(ctx context.Context) string {
	state, err := ReadPoolStateFile(s.aiHomeDir)
	if err != nil || state == nil {
		return ""
	}
	if state.OwnerPID != s.ownerPID && s.pidAlive(state.OwnerPID) {
		return ""
	}
	if !s.pidAlive(state.CorePID) {
		s.mgr.removePoolGeneration(state)
		return ""
	}
	// PID 可能被系统复用给别的代理内核（例如 Clash Verge 的 mihomo）。只有能读到
	// 命令行且确实指向 AIH 的 egress-pool 工作目录时才允许继续探测/结束它；身份
	// 不符时只清掉陈旧状态，绝不向外部进程发信号。读不到命令行（旧平台/权限）
	// 时保留原有 secret 校验路径，避免误伤受支持的环境。
	if coreCommand := processCommand(ctx, state.CorePID); coreCommand != "" && !looksLikeAIHPoolCore(coreCommand) {
		s.mgr.removePoolGeneration(state)
		s.logger(fmt.Sprintf("egress-pool ignored stale state: pid %d is not an AIH core", state.CorePID))
		return "stale_identity"
	}
	if state.Secret == "" || state.ControllerPort <= 0 {
		return ""
	}
	ctrl := NewControllerClient(state.ControllerPort, state.Secret, s.mgr.httpClient)
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	ok, err := ctrl.Version(reqCtx)
	cancel()
	if err != nil || !ok {
		return ""
	}
	if err := s.killPID(state.CorePID); err != nil {
		return ""
	}
	deadline := time.Now().Add(s.reapTimeout)
	for time.Now().Before(deadline) && s.pidAlive(state.CorePID) {
		timer := time.NewTimer(s.startupPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ""
		case <-timer.C:
		}
	}
	s.mgr.removePoolGeneration(state)
	s.logger(fmt.Sprintf("egress-pool reaped orphaned core pid %d", state.CorePID))
	return "reaped"
}

func (s *PoolSupervisor) startProbeLoop(gen uint64) {
	s.stopProbeLoop()
	if s.probeInterval <= 0 {
		return
	}
	loopCtx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	if s.generation != gen || !s.started || !s.childAlive {
		s.mu.Unlock()
		cancel()
		return
	}
	done := make(chan struct{})
	s.probeLoopCancel = cancel
	s.probeLoopDone = done
	s.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(s.probeInterval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				_ = s.mgr.ProbeDueNodes(loopCtx, ProbeDueOptions{Limit: s.probeBatchSize})
			}
		}
	}()
}

func (s *PoolSupervisor) stopProbeLoop() {
	s.mu.Lock()
	cancel, done := s.probeLoopCancel, s.probeLoopDone
	s.probeLoopCancel, s.probeLoopDone = nil, nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// Stop 停止 mihomo 子进程与探测协程并移除运行文件；幂等。
func (s *PoolSupervisor) Stop() {
	s.stopOwned(0)
}

// A stale controller failure must never stop its successor. Initial startup
// handles its own errors; only a ready, matching generation is eligible here.
func (s *PoolSupervisor) stopOwned(pid int) bool {
	return s.stopMatching(pid, 0)
}

// Recheck the idle observation after the session and account lookups, under
// the same lock that pins a generation for a newly issued task lease.
func (s *PoolSupervisor) stopMatching(pid int, idleSince int64) bool {
	return s.stopGeneration(pid, idleSince, nil, false)
}

func (s *PoolSupervisor) stopGeneration(pid int, idleSince int64, expected *PoolStateFile, retry bool) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	if idleSince > 0 && (!s.started || !s.childAlive || s.taskLeases != 0 || s.mgr.lastPoolActivityMS.Load() != idleSince) {
		s.mu.Unlock()
		return false
	}
	if pid != 0 && (!s.started || !s.childAlive || s.spawnedCorePID != pid) {
		s.mu.Unlock()
		return false
	}
	if expected != nil && s.publishedState != expected {
		s.mu.Unlock()
		return false
	}
	s.retryGeneration = retry
	s.releasing = false
	s.generation++
	wasStarted := s.started
	published := s.publishedState
	proc := s.proc
	corePID := s.spawnedCorePID
	// Wait only for this generation, never a successor's probe loop.
	cancelProbe, probeDone := s.probeLoopCancel, s.probeLoopDone
	s.probeLoopCancel, s.probeLoopDone = nil, nil
	s.started = false
	s.childAlive = false
	s.publishedState = nil
	s.proc = nil
	s.spawnedCorePID = 0
	s.nodeNames = nil
	s.mu.Unlock()
	s.mgr.removePoolGeneration(published)

	if cancelProbe != nil {
		cancelProbe()
		<-probeDone
	}

	if wasStarted && s.mgr != nil && s.mgr.health != nil {
		_ = s.mgr.health.Save()
	}
	if proc != nil {
		terminateCoreProcess(proc)
	} else if wasStarted && corePID > 0 && s.rawPIDAlive(corePID) {
		// 接管的内核没有子进程句柄，按 PID 终止并等待退出。
		_ = s.killPID(corePID)
		deadline := time.Now().Add(s.reapTimeout)
		for time.Now().Before(deadline) && s.rawPIDAlive(corePID) {
			timer := time.NewTimer(s.startupPollInterval)
			<-timer.C
		}
	}
	return true
}

func terminateCoreProcess(proc CoreProcess) {
	if proc == nil {
		return
	}
	_ = proc.SignalTerm()
	done := make(chan struct{})
	go func() {
		_ = proc.Wait()
		close(done)
	}()
	timer := time.NewTimer(1500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		_ = proc.Kill()
		<-done
	}
}

// Start 启动出口池后台守护与定期规划/维护循环（若已有 pool 绑定则在后台拉起内核）。
func (m *Manager) Start(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.daemonMu.Lock()
	if m.daemonActive {
		m.daemonMu.Unlock()
		return nil
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	daemonCtx, cancel := context.WithCancel(baseCtx)
	m.daemonActive = true
	m.daemonCancel = cancel
	sourceStamps := egresssource.Read(m.aiHomeDir)
	// 记录启动时的池节点指纹；维护循环据此发现订阅/节点变化并重建配置。
	m.cachePoolFingerprint(PoolFingerprint(m.aiHomeDir))

	// 有账号绑定了出口池（如 sticky 车道）时，服务启动后异步拉起内核：
	// 不阻塞服务主启动，同时保证 WebUI 与长驻 CLI 会话立即可用。
	// 没有任何账号绑定出口池时仍保持懒启动（空闲零内核进程）。
	if m.supervisor != nil && m.supervisor.enabled && HasAnyEgressPoolBinding(daemonCtx, m.aiHomeDir) {
		m.daemonWG.Add(1)
		go func() {
			defer m.daemonWG.Done()
			res := m.supervisor.Start(daemonCtx)
			if res.OK {
				m.touchPoolActivity()
			} else if m.logger != nil {
				m.logger("egress pool skipped: " + res.Error)
			}
		}()
	}

	if m.supervisor != nil && m.supervisor.enabled && m.planInterval > 0 {
		m.daemonWG.Add(1)
		go m.watchPoolSources(daemonCtx, sourceStamps)
		m.daemonWG.Add(1)
		go func() {
			defer m.daemonWG.Done()
			ticker := time.NewTicker(m.planInterval)
			defer ticker.Stop()
			for {
				select {
				case <-daemonCtx.Done():
					return
				case <-ticker.C:
					// 池未就绪时也要检查订阅/节点变化：懒启动模式下只更新指纹，不拉起空闲内核。
					m.reloadPoolIfChanged(daemonCtx)
					if !m.IsPoolReady() {
						continue
					}
					if m.idleTimeout > 0 {
						last := m.lastPoolActivityMS.Load()
						// 有账号显式绑定了出口池（含 sticky 车道）时不能因空闲停掉内核：
						// 终端 CLI（如 aih codex / aih ss）直连车道端口且不会刷新 lastPoolActivityMS，
						// 停核会直接中断活跃会话并导致 WebUI 报 egress_pool_lane_not_ready。
						if last > 0 && time.Duration(m.nowMS()-last)*time.Millisecond >= m.idleTimeout &&
							!hasLiveSessionLease(m.aiHomeDir, m.pidAlive) &&
							!HasAnyEgressPoolBinding(daemonCtx, m.aiHomeDir) && m.supervisor.stopMatching(0, last) {
							if m.logger != nil {
								m.logger("egress pool idle timeout reached; core stopped")
							}
							m.EmitChanged("pool-stopped")
							continue
						}
					}
					_ = m.ReconcileLanes(daemonCtx)
					_ = m.MaintenanceTick(daemonCtx, MaintenanceOptions{})
				}
			}
		}()
	}
	m.daemonMu.Unlock()
	return nil
}

// Close 停止出口池后台守护、定期维护循环及 mihomo 子进程（实现 io.Closer）。
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.daemonMu.Lock()
	cancel := m.daemonCancel
	m.daemonCancel = nil
	m.daemonActive = false
	m.daemonMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if m.supervisor != nil {
		// 服务重启交接：旧服务保留出口池内核与车道监听，由新服务接管，
		// 避免重启窗口内运行中的 CLI 会话因本地代理消失而 ECONNREFUSED。
		if restartHandoffRequested(m.aiHomeDir, time.Now()) && m.supervisor.releaseForHandoff() {
			_ = ClearRestartHandoff(m.aiHomeDir)
		} else {
			m.supervisor.Stop()
		}
		m.supervisor.ensureWG.Wait()
	}
	m.daemonWG.Wait()
	for _, engine := range m.enginePlugins {
		if closer, ok := engine.(io.Closer); ok {
			_ = closer.Close()
		}
	}
	return nil
}

func (m *Manager) triggerInitialMaintenance() {
	m.daemonMu.Lock()
	active := m.daemonActive
	daemonCancel := m.daemonCancel
	m.daemonMu.Unlock()
	if !active || daemonCancel == nil {
		return
	}
	m.daemonWG.Add(1)
	go func() {
		defer m.daemonWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = m.MaintenanceTick(ctx, MaintenanceOptions{
			GeoLimit:   InitialReadyGeoLimit,
			ProbeLimit: InitialReadyProbeLimit,
		})
	}()
}

// IsPoolReady 判断本机出口池当前是否处于可用运行态。
func (m *Manager) IsPoolReady() bool {
	if m == nil {
		return false
	}
	if m.supervisor != nil && m.supervisor.Ready() {
		return true
	}
	state, _ := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	return state != nil
}

// StartPool 同步启动或复用出口池内核。
func (m *Manager) StartPool(ctx context.Context) PoolStartResult {
	if m == nil || m.supervisor == nil {
		return PoolStartResult{OK: false, Error: "egress_pool_unavailable"}
	}
	res := m.supervisor.Start(ctx)
	if res.OK {
		m.touchPoolActivity()
	}
	return res
}

// EnsurePoolStarted 惰性异步触发出口池启动（遵守失败退避冷却），不阻塞当前调用。
func (m *Manager) EnsurePoolStarted(ctx context.Context) bool {
	if m == nil || m.supervisor == nil {
		return false
	}
	m.touchPoolActivity()
	return m.supervisor.EnsureStarted(ctx)
}

// StopPool 停止当前托管的出口池内核。
func (m *Manager) StopPool() {
	if m != nil && m.supervisor != nil {
		m.supervisor.Stop()
		m.EmitChanged("pool-stopped")
	}
}

// ProbeDueNodes 探测一批到期（冷却中/被拦截/未探测过）的节点。
func (m *Manager) ProbeDueNodes(ctx context.Context, opts ProbeDueOptions) []NodeProbeOutcome {
	if !m.IsPoolReady() {
		return nil
	}
	m.probeJobMu.Lock()
	if m.backgroundProbe {
		m.probeJobMu.Unlock()
		return nil
	}
	m.backgroundProbe = true
	m.probeJobMu.Unlock()
	defer func() {
		m.probeJobMu.Lock()
		m.backgroundProbe = false
		m.probeJobMu.Unlock()
	}()

	concurrency, limit := 1, opts.Limit
	if opts.All || limit > defaultProbeBatchSize {
		concurrency = DefaultProbeConcurrency
		if m.supervisor != nil && m.supervisor.probeConcurrency > 0 {
			concurrency = m.supervisor.probeConcurrency
		}
	}
	if opts.All {
		limit = 0
	} else if limit <= 0 {
		limit = defaultProbeBatchSize
	}
	batch, err := m.prepareProbes(ctx, "", limit)
	if err != nil {
		return nil
	}
	results, err := m.runProbes(ctx, batch, concurrency)
	if err != nil || len(results) == 0 {
		return nil
	}
	_ = m.ReconcileLanes(ctx)
	m.EmitChanged("probe")
	return results
}

// MaintenanceTick 执行一轮后台维护：优先补齐挂起车道的节点地理位置，再被动探测过期上游实测，并在变更后重排车道。
func (m *Manager) MaintenanceTick(ctx context.Context, opts MaintenanceOptions) MaintenanceResult {
	if m == nil {
		return MaintenanceResult{}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.maintMu.Lock()
	if m.maintInFlight != nil {
		call := m.maintInFlight
		m.maintMu.Unlock()
		select {
		case <-call.done:
			return call.result
		case <-ctx.Done():
			return MaintenanceResult{}
		}
	}
	call := &maintenanceCall{done: make(chan struct{})}
	m.maintInFlight = call
	m.maintMu.Unlock()

	res := m.runMaintenanceTick(ctx, opts)

	m.maintMu.Lock()
	if m.maintInFlight == call {
		m.maintInFlight = nil
	}
	call.result = res
	close(call.done)
	m.maintMu.Unlock()
	return res
}

func (m *Manager) runMaintenanceTick(ctx context.Context, opts MaintenanceOptions) MaintenanceResult {
	// 订阅源增删、节点同步会改写 proxy-pool.json；池配置只在启动时编译，
	// 因此这里先比对指纹，变化时重建内核，避免池长期停留在旧节点集合。
	m.reloadPoolIfChanged(ctx)
	if !m.IsPoolReady() {
		return MaintenanceResult{}
	}
	computed := m.computeCurrentPlan(ctx)
	if len(computed.Plan) == 0 {
		return MaintenanceResult{}
	}

	geoLimit := opts.GeoLimit
	if geoLimit <= 0 {
		geoLimit = m.geoPerTick
	}
	probeLimit := opts.ProbeLimit
	if probeLimit <= 0 {
		probeLimit = m.probesPerTick
	}

	geoCount := m.refreshMaintenanceGeos(ctx, computed, geoLimit)
	if ctx.Err() != nil {
		return MaintenanceResult{Geo: geoCount}
	}
	probeCount := m.refreshMaintenanceEvidence(ctx, m.computeCurrentPlan(ctx), probeLimit)
	if geoCount > 0 || probeCount > 0 {
		_ = m.ReconcileLanes(ctx)
	}
	return MaintenanceResult{Geo: geoCount, Probes: probeCount}
}

func (m *Manager) refreshMaintenanceGeos(ctx context.Context, computed PlannedEgressResult, limit int) int {
	if limit <= 0 {
		return 0
	}
	hasPending := false
	for _, acc := range computed.Accounts {
		if acc != nil && acc.Pending > 0 {
			hasPending = true
			break
		}
	}
	priority := make(map[string]bool)
	var ordered []string
	if hasPending {
		for _, node := range computed.Nodes {
			if !node.manualOff && (node.Geo == nil || strings.TrimSpace(node.Geo.Country) == "") {
				priority[node.NodeID] = true
				ordered = append(ordered, node.NodeID)
			}
		}
	}
	for _, node := range computed.Nodes {
		if !node.manualOff && !priority[node.NodeID] {
			ordered = append(ordered, node.NodeID)
		}
	}

	atMS := m.nowMS()
	var due []string
	for _, name := range ordered {
		if len(due) >= limit {
			break
		}
		cached := m.health.GeoOf(name)
		if cached == nil || cached.At+m.nodeGeoTTLMS <= atMS {
			due = append(due, name)
		}
	}

	changed := 0
	for _, name := range due {
		if ctx.Err() != nil || !m.IsPoolReady() {
			break
		}
		loc, err := m.LookupNodeGeo(ctx, name, true)
		if err == nil && loc != nil && strings.TrimSpace(loc.Country) != "" {
			changed++
			if changed%ReconcileEveryGeoUpdates == 0 {
				_ = m.ReconcileLanes(ctx)
			}
		}
	}
	return changed
}

func (m *Manager) refreshMaintenanceEvidence(ctx context.Context, computed PlannedEgressResult, limit int) int {
	if limit <= 0 {
		return 0
	}
	byUpstream := make(map[string]map[string]bool)
	byName := make(map[string]string, len(computed.Nodes))
	for _, node := range computed.Nodes {
		if !node.manualOff {
			byName[node.Name] = node.NodeID
		}
	}
	for _, lane := range computed.Plan {
		uid := strings.TrimSpace(lane.Upstream)
		if uid == "" || uid == "unknown" {
			continue
		}
		set := byUpstream[uid]
		if set == nil {
			set = make(map[string]bool)
			byUpstream[uid] = set
		}
		names := lane.ScopeNames
		if len(names) == 0 {
			names = lane.Allowed
		}
		for _, n := range names {
			if id := byName[n]; id != "" {
				set[id] = true
			}
		}
	}
	if len(byUpstream) == 0 {
		return 0
	}

	upstreamIDs := make([]string, 0, len(byUpstream))
	for uid := range byUpstream {
		upstreamIDs = append(upstreamIDs, uid)
	}
	sort.Strings(upstreamIDs)

	probed := 0
	atMS := m.nowMS()
	for _, uid := range upstreamIDs {
		if probed >= limit || ctx.Err() != nil {
			break
		}
		upInfo := computed.Upstreams[uid]
		if upInfo == nil {
			continue
		}
		upCtx := ReadUpstreamDecisionContext(ctx, m.aiHomeDir, upInfo)
		if upCtx == nil {
			continue
		}
		ttl := upCtx.TTLMS
		if ttl <= 0 {
			ttl = DefaultEvidenceTTLMS
		}
		evidenceMap := ReadUpstreamEvidence(ctx, m.aiHomeDir, uid)

		nodeNames := make([]string, 0, len(byUpstream[uid]))
		for n := range byUpstream[uid] {
			nodeNames = append(nodeNames, n)
		}
		sort.Strings(nodeNames)

		for _, name := range nodeNames {
			if probed >= limit || ctx.Err() != nil || !m.IsPoolReady() {
				break
			}
			node, found := m.health.NodeInfo(name)
			if !found {
				continue
			}
			exitKey := NodeExitKey(node.NodeID)
			if exitKey != "" {
				if entry, exists := evidenceMap[exitKey]; exists && entry.At+ttl > atMS && entry.Endpoint == node.Identity {
					continue
				}
			}
			_ = m.ProbeUpstreamViaNode(ctx, upInfo, name)
			probed++
		}
	}
	return probed
}

// RotatePoolNode 在 GLOBAL 策略组上切到下一个未冷却/未拦截节点（fromNode 非当前活动节点时不前进）。
func (m *Manager) RotatePoolNode(ctx context.Context, fromNode string, reason string) string {
	if !m.IsPoolReady() {
		return ""
	}

	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	snap := &runtimeSnapshot{}
	if err := m.captureRuntimeSource(ctx, snap, false); err != nil || snap.state == nil {
		return ""
	}
	state := snap.state
	ctrl := NewControllerClient(state.ControllerPort, state.Secret, m.httpClient)
	proxies, err := ctrl.GetProxies(ctx)
	if err != nil {
		return ""
	}
	active := strings.TrimSpace(proxies[poolGlobalGroup(state)].Now)
	expected := strings.TrimSpace(fromNode)
	if expected != "" && active != "" && expected != active {
		return active
	}
	nextName := snapshotChoices(snap.snapshots).next(active, nil, nil)
	if nextName == "" || nextName == active || m.checkSelectionSource(snap) != nil {
		return ""
	}
	if _, err := applySelections(ctx, ctrl, proxies, map[string]string{poolGlobalGroup(state): nextName}); err != nil {
		return ""
	}
	if reason == "" {
		reason = "rotate"
	}
	m.health.RecordSwitch(active, nextName, reason)
	if m.supervisor != nil && m.supervisor.switchSettleDelay > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(m.supervisor.switchSettleDelay):
		}
	}
	return nextName
}

// RotateAccountLane 为指定账号的车道切换下一个节点；无专属车道时不影响 GLOBAL。
func (m *Manager) RotateAccountLane(ctx context.Context, accountRef string, fromNode string, reason string) string {
	ref := strings.TrimSpace(accountRef)
	if ref == "" {
		return m.RotatePoolNode(ctx, fromNode, reason)
	}
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	snap := &runtimeSnapshot{}
	if err := m.captureRuntimeSource(ctx, snap, true); err != nil || snap.state == nil || m.compilePlan(ctx, snap) != nil {
		return ""
	}
	computed := snap.plan
	laneIdx := -1
	var matchedSpec LanePlanSpec
	for idx, spec := range computed.Plan {
		for _, a := range spec.Accounts {
			if a == ref {
				if spec.SessionSlot <= 0 {
					laneIdx = snap.laneSlots[idx]
					matchedSpec = spec
					break
				}
			}
		}
		if laneIdx >= 0 {
			break
		}
	}
	if laneIdx < 0 {
		return ""
	}

	state, cfg := snap.state, snap.cfg
	if laneIdx >= len(cfg.LanePorts) || snap.grantedLane(matchedSpec, laneIdx) == "" {
		return "" // no permission to rotate an unassigned or reallocated port
	}
	ctrl := NewControllerClient(state.ControllerPort, state.Secret, m.httpClient)
	proxies, err := ctrl.GetProxies(ctx)
	if err != nil {
		return ""
	}
	groupName := LaneGroupName(laneIdx)
	active := strings.TrimSpace(proxies[groupName].Now)
	expected := strings.TrimSpace(fromNode)
	if expected != "" && active != "" && expected != active {
		return active
	}

	allowedSet := make(map[string]bool, len(matchedSpec.Allowed))
	for _, n := range matchedSpec.Allowed {
		allowedSet[n] = true
	}
	avoidSet := make(map[string]bool)
	if matchedSpec.AvoidGroup != "" {
		for pos, spec := range computed.Plan {
			idx := snap.laneSlots[pos]
			if idx != laneIdx && spec.AvoidGroup == matchedSpec.AvoidGroup {
				if otherNow := strings.TrimSpace(proxies[LaneGroupName(idx)].Now); otherNow != "" {
					avoidSet[otherNow] = true
				}
			}
		}
	}
	nextName := snapshotChoices(snap.snapshots).next(active, allowedSet, avoidSet)
	if nextName == "" || nextName == active || m.checkSelectionSource(snap) != nil {
		return ""
	}
	if _, err := applySelections(ctx, ctrl, proxies, map[string]string{groupName: nextName}); err != nil {
		return ""
	}
	if reason == "" {
		reason = "rotate"
	}
	if active != nextName {
		m.health.RecordSwitch(active, nextName, fmt.Sprintf("%s@lane-%d", reason, laneIdx))
	}
	if m.supervisor != nil && m.supervisor.switchSettleDelay > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(m.supervisor.switchSettleDelay):
		}
	}
	return nextName
}

// CurrentAccountPoolNode 返回指定账号当前车道（或全局组）的节点名。
func (m *Manager) CurrentAccountPoolNode(ctx context.Context, accountRef string) string {
	snap, err := m.loadRuntimeSnapshot(ctx)
	if err != nil || !snap.ready {
		return ""
	}
	ref := strings.TrimSpace(accountRef)
	if ref == "" {
		return snap.activeNode
	}
	for _, lane := range snap.lanes {
		if lane.ProxyURL != "" && (lane.SessionSlot == nil || *lane.SessionSlot == 0) && slices.Contains(lane.Accounts, ref) {
			return lane.ActiveNode
		}
	}
	return ""
}

// CurrentAccountProxyURL 返回账号当前应使用的本地出口池回环地址（blocked/overflow/未就绪返回空串，绝不回落）。
func (m *Manager) CurrentAccountProxyURL(ctx context.Context, accountRef string, session bool) string {
	state, _ := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	if state == nil {
		return ""
	}
	if ref := strings.TrimSpace(accountRef); ref != "" {
		lane, err := poolLaneFromState(state, m.aiHomeDir, ref, session, m.ownerPID, m.pidAlive, m.nowMS())
		if err != nil || lane == "" {
			return ""
		}
		m.touchPoolActivity()
		return lane
	}
	if !poolLanesCurrent(m.aiHomeDir, state) {
		return ""
	}
	trimmed := strings.TrimSpace(state.ProxyURL)
	if trimmed != "" {
		m.touchPoolActivity()
	}
	return trimmed
}

// DescribePoolUnavailable 返回出口池或账号车道不可用时的诊断原因。
func (m *Manager) DescribePoolUnavailable(ctx context.Context, accountRef string) string {
	state, liveErr := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	if state == nil {
		if m.supervisor != nil {
			if supErr := m.supervisor.LastError(); supErr != "" {
				return supErr
			}
			if m.supervisor.IsStarting() {
				return "egress_pool_starting"
			}
		}
		if liveErr != "" {
			return liveErr
		}
		return "egress_pool_not_ready"
	}
	ref := strings.TrimSpace(accountRef)
	if ref != "" {
		computed := m.computeCurrentPlan(ctx)
		if info := computed.Accounts[ref]; info != nil {
			if info.BlockedReason != "" {
				return info.BlockedReason
			}
			if _, exists := state.Lanes[ref]; !exists || state.Lanes[ref] == "" {
				return "egress_pool_lane_not_ready"
			}
		}
	}
	return "egress_pool_not_ready"
}

// RecordNodeOutcome 记录一次经出口请求结果；失败时写入冷却并对受影响策略组/车道轮换节点。
func (m *Manager) RecordNodeOutcome(ctx context.Context, nodeName string, ok bool, failureKind string, accountRef string, model string, retryAfterMS int64) {
	node := strings.TrimSpace(nodeName)
	if node == "" || m == nil || m.health == nil {
		return
	}
	if ok {
		m.health.RecordSuccess(node, accountRef)
		return
	}
	if m.health.RecordFailure(node, failureKind, accountRef, model, retryAfterMS) <= 0 {
		return
	}
	// A single plan updates GLOBAL and every affected lane, including
	// selectors whose only node is now on cooldown (must switch to REJECT).
	_ = m.ReconcileLanes(ctx)
}

func activePoolLaneForAccount(snap *runtimeSnapshot, ref string) (LaneView, bool) {
	if snap == nil {
		return LaneView{}, false
	}
	for _, lane := range snap.lanes {
		if lane.ProxyURL != "" && (lane.SessionSlot == nil || *lane.SessionSlot == 0) && slices.Contains(lane.Accounts, ref) {
			return lane, true
		}
	}
	return LaneView{}, false
}

// FailoverAccountLaneOnTransportError 在请求未进入上游业务处理（握手/拨号/EOF/超时）时，
// 串行冷却故障节点并把受影响车道切换到健康节点；若并发请求在本次尝试开始后已经完成轮换，
// 则直接复用新节点，避免惊群重复冷却健康节点。
func (m *Manager) FailoverAccountLaneOnTransportError(
	ctx context.Context,
	accountRef string,
	model string,
	proxyURL string,
	reason string,
	startedAt time.Time,
) (fromNode string, toNode string, rotated bool) {
	if m == nil || m.health == nil {
		return "", "", false
	}
	ref := strings.TrimSpace(accountRef)
	if ref == "" {
		return "", "", false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	m.failoverMu.Lock()
	defer m.failoverMu.Unlock()

	if m.lastLaneRotation != nil {
		if rec, ok := m.lastLaneRotation[ref]; ok &&
			rec.toNode != "" &&
			!strings.EqualFold(rec.toNode, "REJECT") &&
			!startedAt.IsZero() &&
			rec.at.After(startedAt) {
			return rec.fromNode, rec.toNode, true
		}
	}

	beforeSnap, err := m.loadRuntimeSnapshot(opCtx)
	if err != nil || beforeSnap == nil || !beforeSnap.ready {
		return "", "", false
	}
	lane, found := activePoolLaneForAccount(beforeSnap, ref)
	if !found {
		return "", "", false
	}
	if trimmedProxy := strings.TrimSpace(proxyURL); trimmedProxy != "" && strings.TrimSpace(lane.ProxyURL) != trimmedProxy {
		return "", "", false
	}
	fromNode = strings.TrimSpace(lane.ActiveNode)
	if fromNode == "" || strings.EqualFold(fromNode, "REJECT") || strings.EqualFold(fromNode, "DIRECT") {
		return "", "", false
	}

	beforeAccountNodes := make(map[string]string)
	for _, l := range beforeSnap.lanes {
		if l.ProxyURL == "" || (l.SessionSlot != nil && *l.SessionSlot != 0) {
			continue
		}
		node := strings.TrimSpace(l.ActiveNode)
		for _, acc := range l.Accounts {
			beforeAccountNodes[acc] = node
		}
	}

	m.RecordNodeOutcome(opCtx, fromNode, false, "network", ref, strings.TrimSpace(model), 0)

	afterSnap, err := m.loadRuntimeSnapshot(opCtx)
	if err == nil && afterSnap != nil && afterSnap.ready {
		if afterLane, ok := activePoolLaneForAccount(afterSnap, ref); ok {
			toNode = strings.TrimSpace(afterLane.ActiveNode)
		}
	}

	usedRotate := false
	if toNode == "" || toNode == fromNode {
		usedRotate = true
		rotatedName := strings.TrimSpace(m.RotateAccountLane(
			opCtx,
			ref,
			fromNode,
			firstNonEmpty(strings.TrimSpace(reason), "inference_transport_failover"),
		))
		if rotatedName != "" {
			toNode = rotatedName
			afterSnap, err = m.loadRuntimeSnapshot(opCtx)
		}
	}

	if toNode != "" && toNode != fromNode && !strings.EqualFold(toNode, "REJECT") && !strings.EqualFold(toNode, "DIRECT") {
		if !usedRotate {
			settle := DefaultSwitchSettleDelay
			if m.supervisor != nil {
				settle = m.supervisor.switchSettleDelay
			}
			if settle > 0 {
				select {
				case <-opCtx.Done():
				case <-time.After(settle):
				}
			}
		}
		now := time.Now()
		if m.now != nil {
			now = m.now()
		}
		if m.lastLaneRotation == nil {
			m.lastLaneRotation = make(map[string]laneRotationRecord)
		}
		m.lastLaneRotation[ref] = laneRotationRecord{
			fromNode:       fromNode,
			toNode:         toNode,
			at:             now,
			pendingSuccess: true,
		}
		if afterSnap != nil && afterSnap.ready {
			for _, l := range afterSnap.lanes {
				if l.ProxyURL == "" || (l.SessionSlot != nil && *l.SessionSlot != 0) {
					continue
				}
				afterNode := strings.TrimSpace(l.ActiveNode)
				if afterNode == "" || strings.EqualFold(afterNode, "REJECT") {
					continue
				}
				for _, acc := range l.Accounts {
					if beforeNode := beforeAccountNodes[acc]; beforeNode != afterNode {
						m.lastLaneRotation[acc] = laneRotationRecord{
							fromNode:       beforeNode,
							toNode:         afterNode,
							at:             now,
							pendingSuccess: true,
						}
					}
				}
			}
		}
		return fromNode, toNode, true
	}
	return fromNode, toNode, false
}

// NoteAccountLaneSuccess 在轮换后的首次请求成功时异步复位新节点的连续失败计数。
// 正常热路径仅在 failoverMu 下检查单条 pendingSuccess 标志，无额外控制面开销。
func (m *Manager) NoteAccountLaneSuccess(accountRef string) {
	if m == nil || m.health == nil {
		return
	}
	ref := strings.TrimSpace(accountRef)
	if ref == "" {
		return
	}
	m.failoverMu.Lock()
	rec, ok := m.lastLaneRotation[ref]
	if !ok || !rec.pendingSuccess || rec.toNode == "" {
		m.failoverMu.Unlock()
		return
	}
	rec.pendingSuccess = false
	m.lastLaneRotation[ref] = rec
	node := rec.toNode
	m.failoverMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		m.RecordNodeOutcome(ctx, node, true, "", ref, "", 0)
	}()
}

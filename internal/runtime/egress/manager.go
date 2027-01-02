package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/egressengine"
	"github.com/madou1217/ai_home/core/providers"
	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
	"github.com/madou1217/ai_home/internal/runtime/egresssource"
)

var _ io.Closer = (*Manager)(nil)

const (
	// DefaultProbeIntervalMS 与 Node EGRESS_POOL_PROBE_INTERVAL_MS 对齐（60s）。
	DefaultProbeIntervalMS = 60 * 1000
)

// WatchEvent 描述向 WebUI /egress-upstreams/watch 订阅者广播的变更通知。
type WatchEvent struct {
	Type   string `json:"type"`
	Reason string `json:"reason,omitempty"`
	At     int64  `json:"at"`
}

// ManagerOptions 配置 Go 出口池与上游管理运行时。
type ManagerOptions struct {
	AIHomeDir            string
	HomeDir              string
	Now                  func() time.Time
	PIDAlive             func(int) bool
	HTTPClient           *http.Client
	ProbeURL             string
	ProbeTimeoutMS       int
	UpstreamProbeTimeout time.Duration
	NodeGeoTTLMS         int64
	DisableAutoDirectGeo bool

	Enabled             *bool
	MixedPort           int
	ControllerPort      int
	ProbePort           int
	DisableProbePort    bool
	LanePortBase        int
	LaneSlots           int
	DisableLanes        bool
	StartupTimeout      time.Duration
	StartupPollInterval time.Duration
	SwitchSettleDelay   time.Duration
	DisableSwitchSettle bool
	ReapTimeout         time.Duration
	StartRetryBackoff   time.Duration
	PlanInterval        time.Duration
	ProbeInterval       time.Duration
	DisableProbeLoop    bool
	ProbeBatchSize      int
	ProbeConcurrency    int
	GeoPerTick          int
	ProbesPerTick       int
	CorePath            string
	InterfacesFunc      func() ([]NetInterfaceEntry, error)
	SpawnCore           func(ctx context.Context, binaryPath string, args []string) (CoreProcess, error)
	KillPID             func(pid int) error
	OwnerPID            int
	Platform            string
	SystemProxyDetector func(context.Context) (agyegress.SystemProxyStatus, error)
	TUNDetector         func(context.Context) (agyegress.TUNStatus, error)
	ProxyProbeFunc      func(ctx context.Context, proxyURL string) ProxyProbeResult
	DesktopBridge       DesktopClientBridge
	Catalog             *providers.Catalog
	LocalGeoHTTPClient  *http.Client
	Logger              func(string)
	// EnginePlugins 是已启动的 egress.engine 进程插件。
	EnginePlugins []egressengine.Engine
	// DisableBuiltinEngines 为 true 时不再回落到主体内置的过渡内核实现；
	// 生产组合根应开启，测试可保留回退。
	DisableBuiltinEngines bool
	// LazyStart 为 true 时，Start() 不在服务启动期预先拉起出口池内核，
	// 仅在实际解析池出口或显式调用 StartPool 时按需拉起。
	LazyStart bool
	// IdleTimeout 大于 0 时，出口池在无活动且无存活会话车道持续达到该时长后自动停止内核。
	IdleTimeout time.Duration
}

// LaneView 描述一条活跃车道的展示状态。
type LaneView struct {
	Index        int      `json:"index"`
	Key          string   `json:"key"`
	ProxyURL     string   `json:"proxyUrl"`
	ActiveNode   string   `json:"activeNode"`
	ActiveNodeID string   `json:"activeNodeId,omitempty"`
	AllowedCount int      `json:"allowedCount"`
	Accounts     []string `json:"accounts"`
	Strategy     string   `json:"strategy"`
	Upstream     string   `json:"upstream"`
	Blocked      string   `json:"blocked"`
	SessionSlot  *int     `json:"sessionSlot,omitempty"`
}

// PoolStatusView 是出口池服务的运行时状态快照。
type PoolStatusView struct {
	ActiveNodeID           string     `json:"activeNodeId,omitempty"`
	ActiveNodeLabel        string     `json:"activeNodeLabel,omitempty"`
	Ready                  bool       `json:"ready"`
	ProxyURL               string     `json:"proxyUrl"`
	NodeCount              int        `json:"nodeCount"`
	ActiveNodeIndex        int        `json:"activeNodeIndex"`
	ActiveNode             string     `json:"activeNode"`
	WorkDir                string     `json:"workDir,omitempty"`
	LastError              string     `json:"lastError"`
	CoolingCount           int        `json:"coolingCount"`
	ProbeIntervalMS        int64      `json:"probeIntervalMs"`
	ProbePort              int        `json:"probePort"`
	LaneSlots              int        `json:"laneSlots"`
	LaneCount              int        `json:"laneCount"`
	LaneOverflowAccounts   []string   `json:"laneOverflowAccounts,omitempty"`
	ReducedSessionAccounts []string   `json:"reducedSessionAccounts,omitempty"`
	SharedFallbackAccounts []string   `json:"sharedFallbackAccounts,omitempty"`
	Lanes                  []LaneView `json:"lanes"`
	LaneOverflow           []string   `json:"laneOverflow"`
}

// PoolNodeCounts 统计各类筛选标签的节点数量。
type PoolNodeCounts struct {
	All     int `json:"all"`
	Healthy int `json:"healthy"`
	Cooling int `json:"cooling"`
	Blocked int `json:"blocked"`
	Used    int `json:"used"`
}

// PoolPagination 描述分页切片元信息。
type PoolPagination struct {
	Page      int `json:"page"`
	PageSize  int `json:"pageSize"`
	Total     int `json:"total"`
	PageCount int `json:"pageCount"`
}

// PoolQueryOptions 指定 /egress-pool 的分页与筛选参数。
type PoolQueryOptions struct {
	PoolID   string
	HasPage  bool
	Page     int
	PageSize int
	Filter   string
	Query    string
}

// PoolDescribeResult 是 GET /egress-pool 的完整领域结果。
type PoolDescribeResult struct {
	Pools         []PoolSummary         `json:"pools"`
	Available     bool                  `json:"available"`
	Status        *PoolStatusView       `json:"status"`
	Nodes         []NodeSnapshotView    `json:"nodes"`
	Events        []HealthEvent         `json:"events"`
	NodePolicy    *NodePolicySummary    `json:"nodePolicy"`
	NodeCounts    *PoolNodeCounts       `json:"nodeCounts,omitempty"`
	Pagination    *PoolPagination       `json:"pagination,omitempty"`
	BoundAccounts []BoundAccountSummary `json:"boundAccounts"`
	ServerTime    int64                 `json:"serverTime"`
	Version       string                `json:"version"`
}

// PoolActionResult 是节点 / 策略操作返回给 HTTP 层的统一结构。
type PoolActionResult struct {
	OK         bool               `json:"ok"`
	Error      string             `json:"error,omitempty"`
	Node       string             `json:"node,omitempty"`
	Blocked    *bool              `json:"blocked,omitempty"`
	Removed    *int               `json:"removed,omitempty"`
	Results    []NodeProbeOutcome `json:"results,omitempty"`
	NodePolicy *NodePolicySummary `json:"nodePolicy,omitempty"`
}

type laneRotationRecord struct {
	fromNode       string
	toNode         string
	at             time.Time
	pendingSuccess bool
}

// Manager 负责在 Go 中提供出口池查询/控制、车道规划、上游地区策略与实测探测能力。
type Manager struct {
	viewGeneration       atomic.Uint64
	aiHomeDir            string
	homeDir              string
	now                  func() time.Time
	pidAlive             func(int) bool
	httpClient           *http.Client
	probeURL             string
	probeTimeoutMS       int
	upstreamProbeTimeout time.Duration
	nodeGeoTTLMS         int64
	disableAutoDirectGeo bool

	mu           sync.Mutex
	syncMu       sync.Mutex
	probeMu      sync.Mutex
	reconcileMu  sync.Mutex
	generationMu sync.Mutex
	health       *NodeHealthLedger
	entities     *EntityStore
	assignments  *AssignmentService
	evidence     *EvidenceStore
	geoCache     *NetworkGeoCache
	supervisor   *PoolSupervisor

	platform              string
	ownerPID              int
	systemProxyDetector   func(context.Context) (agyegress.SystemProxyStatus, error)
	tunDetector           func(context.Context) (agyegress.TUNStatus, error)
	proxyProbeFunc        func(ctx context.Context, proxyURL string) ProxyProbeResult
	desktopBridge         DesktopClientBridge
	enginePlugins         []egressengine.Engine
	disableBuiltinEngines bool
	lazyStart             bool
	idleTimeout           time.Duration
	lastPoolActivityMS    atomic.Int64
	catalog               *providers.Catalog
	localGeoHTTPClient    *http.Client
	planInterval          time.Duration
	geoPerTick            int
	probesPerTick         int
	logger                func(string)

	watchMu  sync.Mutex
	watchers map[chan WatchEvent]struct{}

	probeJobMu      sync.Mutex
	backgroundProbe bool

	daemonMu     sync.Mutex
	daemonActive bool

	poolMu          sync.Mutex
	poolFingerprint string
	daemonCancel    context.CancelFunc
	daemonWG        sync.WaitGroup

	maintMu       sync.Mutex
	maintInFlight *maintenanceCall

	accountMutMu  sync.Mutex

	failoverMu       sync.Mutex
	lastLaneRotation map[string]laneRotationRecord
	accountMutMap map[string]*sync.Mutex

	desktopOpMu  sync.Mutex
	desktopOpMap map[string]*sync.Mutex
}

// NewManager 创建一个绑定到 aiHomeDir 的出口池与上游管理器。
func NewManager(opts ManagerOptions) *Manager {
	aiHome := strings.TrimSpace(opts.AIHomeDir)
	home := strings.TrimSpace(opts.HomeDir)
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	nowMS := func() int64 { return nowFn().UnixMilli() }
	rawPIDAlive := opts.PIDAlive
	probeURL := strings.TrimSpace(opts.ProbeURL)
	if probeURL == "" {
		probeURL = DefaultProxyProbeURL
	}
	probeTimeoutMS := opts.ProbeTimeoutMS
	if probeTimeoutMS <= 0 {
		probeTimeoutMS = DefaultProbeTimeoutMS
	}
	upTimeout := opts.UpstreamProbeTimeout
	if upTimeout <= 0 {
		upTimeout = DefaultUpstreamProbeTimeoutMS * time.Millisecond
	}
	geoTTL := opts.NodeGeoTTLMS
	if geoTTL <= 0 {
		geoTTL = NodeGeoTTLMS
	}
	planInterval := opts.PlanInterval
	if planInterval <= 0 {
		planInterval = DefaultPlanInterval
	}
	geoPerTick := opts.GeoPerTick
	if geoPerTick <= 0 {
		geoPerTick = DefaultGeoPerTick
	}
	probesPerTick := opts.ProbesPerTick
	if probesPerTick <= 0 {
		probesPerTick = DefaultProbesPerTick
	}
	ownerPID := opts.OwnerPID
	if ownerPID <= 0 {
		ownerPID = os.Getpid()
	}
	logger := opts.Logger
	if logger == nil {
		logger = func(string) {}
	}

	entityStore := NewEntityStore(aiHome, nowMS)
	assignmentSvc := NewAssignmentService(aiHome, entityStore)
	evidenceStore := NewEvidenceStore(aiHome, nowMS)
	geoCache := NewNetworkGeoCache(aiHome, home, nowMS)
	if opts.LocalGeoHTTPClient != nil {
		client := opts.LocalGeoHTTPClient
		geoCache.lookupFn = func(ctx context.Context, proxyURL string, nowMS int64) (GeoLocation, error) {
			return LookupIPGeoWithFallback(ctx, aiHome, home, proxyURL, client, nowMS)
		}
	}

	m := &Manager{
		aiHomeDir:             aiHome,
		homeDir:               home,
		now:                   nowFn,
		httpClient:            opts.HTTPClient,
		probeURL:              probeURL,
		probeTimeoutMS:        probeTimeoutMS,
		upstreamProbeTimeout:  upTimeout,
		nodeGeoTTLMS:          geoTTL,
		disableAutoDirectGeo:  opts.DisableAutoDirectGeo,
		health:                LoadNodeHealthLedger(aiHome, nowMS),
		entities:              entityStore,
		assignments:           assignmentSvc,
		evidence:              evidenceStore,
		geoCache:              geoCache,
		platform:              strings.TrimSpace(opts.Platform),
		ownerPID:              ownerPID,
		systemProxyDetector:   opts.SystemProxyDetector,
		tunDetector:           opts.TUNDetector,
		proxyProbeFunc:        opts.ProxyProbeFunc,
		desktopBridge:         opts.DesktopBridge,
		enginePlugins:         append([]egressengine.Engine(nil), opts.EnginePlugins...),
		disableBuiltinEngines: opts.DisableBuiltinEngines,
		lazyStart:             opts.LazyStart,
		idleTimeout:           opts.IdleTimeout,
		catalog:               opts.Catalog,
		localGeoHTTPClient:    opts.LocalGeoHTTPClient,
		planInterval:          planInterval,
		geoPerTick:            geoPerTick,
		probesPerTick:         probesPerTick,
		logger:                logger,
		watchers:              make(map[chan WatchEvent]struct{}),
		accountMutMap:         make(map[string]*sync.Mutex),
		desktopOpMap:          make(map[string]*sync.Mutex),
	}

	m.health.onCooldownChange = func() { m.EmitChanged("cooldown") }
	m.supervisor = newPoolSupervisor(m, opts)
	rawProcessAlive := rawPIDAlive
	if rawProcessAlive == nil {
		rawProcessAlive = DefaultPIDAlive
	}
	m.supervisor.processAlivePID = rawProcessAlive
	if rawPIDAlive != nil {
		m.pidAlive = rawPIDAlive
	} else {
		m.pidAlive = func(pid int) bool {
			if m.supervisor != nil && m.supervisor.isTrackedAlivePID(pid) {
				return true
			}
			return DefaultPIDAlive(pid)
		}
	}
	m.supervisor.pidAlive = m.pidAlive
	return m
}

// GetAssignment 返回指定账号的出口池分配投影（兼容层 + 实体存储聚合）。
func (m *Manager) GetAssignment(ctx context.Context, accountRef string) (*AccountEgressAssignment, error) {
	return m.assignments.GetAssignment(ctx, accountRef)
}

func (m *Manager) nowMS() int64 {
	return m.now().UnixMilli()
}

func (m *Manager) touchPoolActivity() {
	if m == nil {
		return
	}
	m.lastPoolActivityMS.Store(m.nowMS())
}

// NodePreferenceScore 返回受管出口名当前的偏好分（越大越优先）。
//
// 这是「哪个出口更值得先用」对外的唯一入口：租约候选排序、SSH 与池内节点
// 共用同一份账本推导，避免出现「面板说 A 更好、自动代理却永远先试 B」。
// 未装配健康账本时返回 0，调用方据此保持确定性顺序。
func (m *Manager) NodePreferenceScore(name string, atMS int64) int {
	if m == nil || m.health == nil {
		return 0
	}
	return m.health.PreferenceScore(name, atMS)
}

// NodePreferenceScoreByIdentity 按稳定出口身份查偏好分（租约候选用它排序）。
func (m *Manager) NodePreferenceScoreByIdentity(identity string, atMS int64) int {
	if m == nil || m.health == nil {
		return 0
	}
	return m.health.PreferenceScoreByIdentity(identity, atMS)
}

// NodeCoolingByIdentity 返回按出口身份查询到的冷却截止时间（毫秒）。
func (m *Manager) NodeCoolingByIdentity(identity string) (int64, bool) {
	if m == nil || m.health == nil {
		return 0, false
	}
	return m.health.CoolingUntilByIdentity(identity, m.nowMS())
}

// NodeGeoByIdentity 按稳定出口身份返回最近一次解析的出口位置。
// 只读缓存；没有解析过时返回 nil，候选筛选据此把未知地区排除在范围外。
func (m *Manager) NodeGeoByIdentity(identity string) *GeoLocation {
	if m == nil || m.health == nil {
		return nil
	}
	return m.health.GeoOfIdentity(identity)
}

// RecordEgressOutcomeByIdentity 按出口身份记录任务级结果（自动代理用这个）。
func (m *Manager) RecordEgressOutcomeByIdentity(identity string, ok bool, reason string) {
	if m == nil || m.health == nil {
		return
	}
	kind := taskNetworkKind
	if ok {
		kind = ""
	}
	m.health.RecordOutcomeByIdentity(identity, ok, kind)
	_ = reason
}

// RecordEgressOutcome 把一次任务级出口使用结果写回健康账本。
//
// 自动代理选出口后，成功/失败必须回写，否则下一次仍按同一顺序先试同一个出口；
// 这也是「记住上次成功的出口」的唯一实现——不新增存储，复用既有 uses/
// successes/failures/lastSuccessAt 事实。未知节点名（如 SSH 出口）安全忽略。
func (m *Manager) RecordEgressOutcome(name string, ok bool, reason string) {
	if m == nil || m.health == nil {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	if ok {
		m.health.RecordSuccess(name, "")
		return
	}
	// kind 决定冷却时长；任务级失败归为 task_network，避免连坐账号专属车道。
	m.health.RecordFailure(name, taskNetworkKind, "", strings.TrimSpace(reason), 0)
}

// SubscribeWatch 注册一条 SSE 变更监听流，返回事件通道与取消函数。
func (m *Manager) SubscribeWatch() (<-chan WatchEvent, func()) {
	ch := make(chan WatchEvent, 16)
	m.watchMu.Lock()
	m.watchers[ch] = struct{}{}
	m.watchMu.Unlock()
	cancel := func() {
		m.watchMu.Lock()
		if _, ok := m.watchers[ch]; ok {
			delete(m.watchers, ch)
			close(ch)
		}
		m.watchMu.Unlock()
	}
	return ch, cancel
}

// ViewGeneration invalidates all projections before listeners re-fetch.
func (m *Manager) ViewGeneration() uint64 { return m.viewGeneration.Load() }

// EmitChanged 向所有活跃的 WebUI 上游监听流广播变更事件。
func (m *Manager) EmitChanged(reason string) {
	m.viewGeneration.Add(1)
	evt := WatchEvent{
		Type:   "egress-upstreams-changed",
		Reason: strings.TrimSpace(reason),
		At:     m.nowMS(),
	}
	m.watchMu.Lock()
	defer m.watchMu.Unlock()
	for ch := range m.watchers {
		select {
		case ch <- evt:
		default:
		}
	}
}

type runtimeSnapshot struct {
	laneSlots    []int
	pendingLanes *laneReservations

	membership  membershipIndex
	stamps      egresssource.Revision
	refs        nodeIndex
	assignments []AccountEgressAssignment
	available   bool
	ready       bool
	lastError   string
	state       *PoolStateFile
	cfg         *PoolRuntimeConfig
	proxies     map[string]ControllerProxyInfo
	activeNode  string
	policy      NodePolicy
	snapshots   []NodeSnapshotView
	events      []HealthEvent
	plannerNode []PlannerNode
	catalog     []CatalogGroup
	lanes       []LaneView
	overflow    []string
	accounts    []AccountRecord
	bindings    []AccountBindingRecord
	overrides   ServerUpstreamOverrides
	plan        PlannedEgressResult
	plannedAt   int64
}

func (m *Manager) loadRuntimeSnapshot(ctx context.Context) (*runtimeSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	snap := &runtimeSnapshot{}
	if err := m.captureRuntimeSource(ctx, snap, true); err != nil {
		return nil, err
	}
	state := snap.state
	snap.available = state != nil || len(snap.snapshots) > 0
	if state == nil && m.supervisor != nil {
		if supErr := m.supervisor.LastError(); supErr != "" {
			snap.lastError = supErr
		}
	}
	if state != nil && state.ControllerPort > 0 && state.Secret != "" {
		ctrl := NewControllerClient(state.ControllerPort, state.Secret, m.httpClient)
		if proxies, err := ctrl.GetProxies(ctx); err == nil {
			snap.ready = true
			snap.proxies = proxies
			if g, ok := proxies[poolGlobalGroup(state)]; ok && !isRejectTarget(g.Now) {
				snap.activeNode = strings.TrimSpace(g.Now)
			}
		}
	}
	if state != nil && !snap.ready {
		snap.lastError = "egress_pool_controller_unavailable"
	}
	if err := m.compilePlan(ctx, snap); err != nil {
		return nil, err
	}
	if snap.state != nil {
		if err := m.checkSelectionSource(snap); err != nil {
			return nil, err
		}
	} else if snap.stamps != egresssource.Read(m.aiHomeDir) {
		return nil, errPoolGenerationChanged
	}
	snap.lanes, snap.overflow = buildLaneViews(snap)
	projectLaneAccounts(snap.snapshots, snap.lanes)
	return snap, nil
}

func buildLaneViews(snap *runtimeSnapshot) ([]LaneView, []string) {
	laneSlots := DefaultLaneSlots
	if snap.cfg != nil {
		laneSlots = len(snap.cfg.LanePorts)
	}
	nodeIDByName := make(map[string]string, len(snap.snapshots))
	for _, s := range snap.snapshots {
		nodeIDByName[s.Name] = s.NodeID
	}

	choices := snapshotChoices(snap.snapshots)
	views := make([]LaneView, 0, len(snap.plan.Plan))
	var overflow []string
	for pos, spec := range snap.plan.Plan {
		idx := snap.laneSlots[pos]
		if idx >= laneSlots {
			if len(spec.Allowed) > 0 {
				overflow = append(overflow, spec.Key)
			}
			continue
		}
		active := ""
		groupName := LaneGroupName(idx)
		if snap.proxies != nil {
			if pInfo, ok := snap.proxies[groupName]; ok {
				active = strings.TrimSpace(pInfo.Now)
			}
		}
		proxyURL := ""
		if snap.ready && choices.available(active) && slices.Contains(spec.Allowed, active) {
			proxyURL = snap.grantedLane(spec, idx)
		}
		if proxyURL == "" {
			active = ""
			if spec.BlockedReason == "" {
				spec.BlockedReason = "egress_pool_lane_not_ready"
			}
		}
		lv := LaneView{
			Index:        idx,
			Key:          spec.Key,
			ProxyURL:     proxyURL,
			ActiveNode:   active,
			ActiveNodeID: nodeIDByName[active],
			AllowedCount: len(spec.Allowed),
			Accounts:     append([]string{}, spec.Accounts...),
			Strategy:     spec.Strategy,
			Upstream:     spec.Upstream,
			Blocked:      spec.BlockedReason,
		}
		if spec.SessionSlot >= 0 {
			slot := spec.SessionSlot
			lv.SessionSlot = &slot
		}
		views = append(views, lv)
	}
	if overflow == nil {
		overflow = []string{}
	}
	return views, overflow
}

// SelectPoolNode 切换 GLOBAL 组到指定节点。
func (m *Manager) SelectPoolNode(ctx context.Context, nodeName string) PoolActionResult {
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	target := strings.TrimSpace(nodeName)
	snap := &runtimeSnapshot{}
	if err := m.captureRuntimeSource(ctx, snap, false); err != nil || snap.state == nil {
		return PoolActionResult{OK: false, Error: "egress_pool_not_ready"}
	}
	state := snap.state
	ctrl := NewControllerClient(state.ControllerPort, state.Secret, m.httpClient)
	if id := snap.refs.resolve(target); id != "" {
		target = snap.snapshots[snap.refs.byID[id]].Name
	} else if _, ok := state.NodeIDs[target]; !ok {
		return PoolActionResult{OK: false, Error: "egress_pool_node_unknown"}
	}
	if !snapshotChoices(snap.snapshots).available(target) {
		return PoolActionResult{OK: false, Error: "egress_pool_node_blocked"}
	}
	proxies, err := ctrl.GetProxies(ctx)
	if err != nil {
		return PoolActionResult{OK: false, Error: "egress_pool_controller_unavailable"}
	}
	global := poolGlobalGroup(state)
	previous := strings.TrimSpace(proxies[global].Now)
	if err := m.checkSelectionSource(snap); err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	if _, err := applySelections(ctx, ctrl, proxies, map[string]string{global: target}); err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	if previous != target {
		m.health.PushEvent(HealthEvent{
			At:     m.nowMS(),
			Type:   "switch",
			From:   previous,
			Node:   target,
			Reason: "select",
		})
		_ = m.health.Save()
	}
	m.EmitChanged("select")
	return PoolActionResult{OK: true, Node: target}
}

// ClearPoolNodeCooldown 人工解除指定节点冷却。
func (m *Manager) ClearPoolNodeCooldown(ctx context.Context, nodeName string) PoolActionResult {
	target := strings.TrimSpace(nodeName)
	if target == "" {
		return PoolActionResult{OK: false, Error: "egress_pool_node_unknown"}
	}
	m.mu.Lock()
	if err := m.syncHealthBindingsLocked(); err != nil {
		m.mu.Unlock()
		return PoolActionResult{OK: false, Error: "egress_pool_nodes_read_failed"}
	}
	if !m.health.ClearCooldown(target) {
		m.mu.Unlock()
		return PoolActionResult{OK: false, Error: "egress_pool_node_unknown"}
	}
	_ = m.health.Save()
	m.mu.Unlock()
	err := m.ReconcileLanes(ctx)
	m.EmitChanged("clear-cooldown")
	if err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	return PoolActionResult{OK: true}
}

// SetPoolNodeBlocked 手动关闭或放行指定节点（按出口身份持久化，并同步重算车道）。
func (m *Manager) SetPoolNodeBlocked(ctx context.Context, nodeName string, blocked bool, reason string) PoolActionResult {
	target := strings.TrimSpace(nodeName)
	m.mu.Lock()
	if err := m.syncHealthBindingsLocked(); err != nil {
		m.mu.Unlock()
		return PoolActionResult{OK: false, Error: "egress_pool_nodes_read_failed"}
	}
	info, ok := m.health.NodeInfo(target)
	if !ok {
		m.mu.Unlock()
		return PoolActionResult{OK: false, Error: "egress_pool_node_unknown"}
	}
	updated, err := setRuntimeNodeDisabled(ctx, m.aiHomeDir, info, blocked, reason, m.nowMS())
	if err != nil {
		m.mu.Unlock()
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	evtType := "node_unblocked"
	if blocked {
		evtType = "node_blocked"
	}
	m.health.PushEvent(HealthEvent{
		At:     m.nowMS(),
		Type:   evtType,
		Node:   target,
		Reason: strings.TrimSpace(reason),
	})
	_ = m.health.Save()
	m.mu.Unlock()

	err = m.ReconcileLanes(ctx)
	m.EmitChanged("node-policy")
	if err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	summary := DescribeNodePolicy(updated)
	b := blocked
	return PoolActionResult{OK: true, Blocked: &b, NodePolicy: &summary}
}

// ReadNodePolicySummary 读取节点拦截策略摘要。
func (m *Manager) ReadNodePolicySummary(ctx context.Context) NodePolicySummary {
	return DescribeNodePolicy(ReadNodePolicy(ctx, m.aiHomeDir))
}

// UpdateNodePolicy 更新节点拦截策略。
func (m *Manager) UpdateNodePolicy(ctx context.Context, patch NodePolicyPatch) PoolActionResult {
	m.mu.Lock()
	updated, err := WriteNodePolicy(ctx, m.aiHomeDir, patch, m.nowMS())
	m.mu.Unlock()
	if err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	err = m.ReconcileLanes(ctx)
	m.EmitChanged("node-policy")
	if err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	summary := DescribeNodePolicy(updated)
	return PoolActionResult{OK: true, NodePolicy: &summary}
}

// ClearDisabledNodePolicy 清空手动关闭节点记录。
func (m *Manager) ClearDisabledNodePolicy(ctx context.Context) PoolActionResult {
	m.mu.Lock()
	removed, updated, err := ClearDisabledNodes(ctx, m.aiHomeDir, m.nowMS())
	m.mu.Unlock()
	if err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	err = m.ReconcileLanes(ctx)
	m.EmitChanged("node-policy")
	if err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	summary := DescribeNodePolicy(updated)
	return PoolActionResult{OK: true, Removed: &removed, NodePolicy: &summary}
}

func (m *Manager) resourceProjection(ctx context.Context) *resourceProjection {
	snap, err := m.loadRuntimeSnapshot(ctx)
	if err != nil {
		return nil
	}
	return projectResources(ctx, m.entities, snap)
}

// ListPoolGroupsTree 返回「节点池组 → 节点池 → 节点」三层只读视图。
func (m *Manager) ListPoolGroupsTree(ctx context.Context) []ResourceGroupView {
	if r := m.resourceProjection(ctx); r != nil {
		return r.tree()
	}
	return []ResourceGroupView{}
}

// ListPoolsView 返回全部代理池视图。
func (m *Manager) ListPoolsView(ctx context.Context) []ResourcePoolView {
	r := m.resourceProjection(ctx)
	if r == nil {
		return []ResourcePoolView{}
	}
	pools := make([]ResourcePoolView, 0, len(r.directory.pools))
	for _, p := range r.directory.pools {
		view, _ := r.pool(p.PoolID)
		pools = append(pools, *view)
	}
	if _, exists := r.directory.byPool["unassigned"]; !exists && len(r.unassigned) > 0 {
		view, _ := r.pool("unassigned")
		pools = append(pools, *view)
	}
	return pools
}

// GetPoolView 仅展开指定池。
func (m *Manager) GetPoolView(ctx context.Context, poolID string) (*ResourcePoolView, bool) {
	if r := m.resourceProjection(ctx); r != nil {
		return r.pool(strings.TrimSpace(poolID))
	}
	return nil, false
}

// GetNodeView 返回节点及全部归属；只有唯一归属才返回单数 membership。
func (m *Manager) GetNodeView(ctx context.Context, nodeID string) (*ResourceNodeView, bool) {
	if r := m.resourceProjection(ctx); r != nil {
		return r.node(strings.TrimSpace(nodeID))
	}
	return nil, false
}

// BuildDiagnosticView 返回限定范围内的实测诊断视图。
func (m *Manager) BuildDiagnosticView(ctx context.Context, query AccountDiagnosticQuery) AccountDiagnosticView {
	return BuildAccountDiagnosticView(ctx, m.evidence, query)
}

// ReconcileLanes 根据最新绑定与策略重新计算车道；若本地 mihomo 控制面存活，则即时同步各车道选择与 state.json。
func (m *Manager) ReconcileLanes(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	snap := &runtimeSnapshot{}
	m.reconcileMu.Lock()
	err := m.reconcileLanesLocked(ctx, snap)
	m.reconcileMu.Unlock()
	if !errors.Is(err, errLaneRebind) {
		return err
	}
	// Startup itself reconciles lanes. Never hold the controller lock across
	// the restart, and do not spend its timeout waiting in the planning queue.
	restart, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return m.restartReservedLanes(restart, snap.state)
}

func (m *Manager) reconcileLanesLocked(ctx context.Context, snap *runtimeSnapshot) (result error) {
	// A disconnected editor must not abort a committed policy update.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err := m.captureRuntimeSource(ctx, snap, true)
	state, cfg := snap.state, snap.cfg
	if state == nil {
		return err
	}
	defer func() {
		if result != nil && !errors.Is(result, errLaneRebind) && !errors.Is(result, errPoolGenerationChanged) && state.CorePID > 0 && m.supervisor != nil && m.supervisor.stopOwned(state.CorePID) {
			m.EmitChanged("pool-stopped")
		}
	}()
	if err != nil {
		return err
	}
	ctrl := NewControllerClient(state.ControllerPort, state.Secret, m.httpClient)
	proxies, err := ctrl.GetProxies(ctx)
	if err != nil {
		return errors.New("egress_pool_controller_unavailable")
	}
	if err := m.compilePlan(ctx, snap); err != nil {
		return err
	}
	if err := m.checkSelectionSource(snap); err != nil {
		return err
	}
	if err := m.reserveLaneSlots(snap); err != nil {
		return err
	}
	choices := snapshotChoices(snap.snapshots)
	laneSlots := len(cfg.LanePorts)
	// Unassigned and blocked ports must reject traffic even for existing clients.
	desired := make(map[string]string, len(cfg.LanePorts)+1)
	for i := range cfg.LanePorts {
		desired[LaneGroupName(i)] = ""
	}
	global := poolGlobalGroup(state)
	current := proxies[global].Now
	if !choices.available(current) {
		desired[global] = choices.best(nil, nil, false)
	}
	nextLanes := make(map[string]string)
	var overflow map[string]bool
	nextSessionLanes := make(map[string][]string)
	selectedByAvoid := make(map[string]map[string]bool)

	for pos, spec := range snap.plan.Plan {
		idx := snap.laneSlots[pos]
		if idx >= laneSlots {
			for _, ref := range spec.Accounts {
				nextLanes[ref] = ""
				if len(spec.Allowed) > 0 {
					if overflow == nil {
						overflow = make(map[string]bool)
					}
					overflow[ref] = true
				}
			}
			continue
		}
		port := cfg.LanePorts[idx]
		groupName := LaneGroupName(idx)
		currentActive := strings.TrimSpace(proxies[groupName].Now)
		avoid := selectedByAvoid[spec.AvoidGroup]
		chosen := ""
		canKeepCurrent := choices.available(currentActive) || (spec.SlowFallback && choices.availableSlow(currentActive))
		if !avoid[currentActive] && canKeepCurrent && slices.Contains(spec.Allowed, currentActive) {
			chosen = currentActive
		} else if len(spec.Allowed) > 0 {
			chosen = choices.best(spec.Allowed, avoid, spec.SessionSlot < 0)
		}
		desired[groupName] = chosen
		if chosen != "" && spec.AvoidGroup != "" {
			if selectedByAvoid[spec.AvoidGroup] == nil {
				selectedByAvoid[spec.AvoidGroup] = make(map[string]bool)
			}
			selectedByAvoid[spec.AvoidGroup][chosen] = true
		}
		laneURL := ""
		if port > 0 && len(spec.Allowed) > 0 && chosen != "" {
			laneURL = fmt.Sprintf("http://127.0.0.1:%d", port)
		}
		if spec.SessionSlot >= 0 {
			for _, ref := range spec.Accounts {
				if spec.SessionSlot == 0 {
					nextLanes[ref] = laneURL
				}
				if laneURL != "" && len(nextSessionLanes[ref]) == spec.SessionSlot {
					nextSessionLanes[ref] = append(nextSessionLanes[ref], laneURL)
				}
			}
		} else {
			for _, ref := range spec.Accounts {
				nextLanes[ref] = laneURL
			}
		}
	}

	if err := m.checkSelectionSource(snap); err != nil {
		return err
	}
	switched, err := applySelections(ctx, ctrl, proxies, desired)
	if err != nil {
		return err
	}
	revision := snap.stamps.String()
	lanesChanged := state.SourceRevision != revision || !maps.Equal(state.Lanes, nextLanes) ||
		!maps.Equal(state.LaneOverflow, overflow) || !maps.EqualFunc(state.SessionLanes, nextSessionLanes, slices.Equal[[]string])
	state.SourceRevision = revision
	state.Lanes = nextLanes
	state.LaneOverflow = overflow
	state.SessionLanes = nextSessionLanes
	if lanesChanged {
		if err := m.publishPoolLanes(state); err != nil {
			return err
		}
	} else if err := m.checkSelectionSource(snap); err != nil {
		return err
	}
	if switched || lanesChanged {
		m.EmitChanged("reconcile-lanes")
	}
	return nil
}

func writeStateFileAtomic(aiHomeDir string, data []byte) error {
	return writePoolFileAtomic(aiHomeDir, "state.json", data)
}

func writePoolFileAtomic(aiHomeDir, name string, data []byte) error {
	p := filepath.Join(strings.TrimSpace(aiHomeDir), "run", "egress-pool", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%s", p, os.Getpid(), strconv.FormatInt(time.Now().UnixNano(), 36))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

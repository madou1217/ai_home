package egress

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/egressengine"
	"github.com/madou1217/ai_home/core/providers"
	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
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
	Ready           bool       `json:"ready"`
	ProxyURL        string     `json:"proxyUrl"`
	NodeCount       int        `json:"nodeCount"`
	ActiveNodeIndex int        `json:"activeNodeIndex"`
	ActiveNode      string     `json:"activeNode"`
	WorkDir         string     `json:"workDir,omitempty"`
	LastError       string     `json:"lastError"`
	CoolingCount    int        `json:"coolingCount"`
	ProbeIntervalMS int64      `json:"probeIntervalMs"`
	ProbePort       int        `json:"probePort"`
	LaneSlots       int        `json:"laneSlots"`
	Lanes           []LaneView `json:"lanes"`
	LaneOverflow    []string   `json:"laneOverflow"`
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
	HasPage  bool
	Page     int
	PageSize int
	Filter   string
	Query    string
}

// PoolDescribeResult 是 GET /egress-pool 的完整领域结果。
type PoolDescribeResult struct {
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

	mu          sync.Mutex
	syncMu      sync.Mutex
	probeMu     sync.Mutex
	reconcileMu sync.Mutex
	health      *NodeHealthLedger
	entities    *EntityStore
	assignments *AssignmentService
	evidence    *EvidenceStore
	geoCache    *NetworkGeoCache
	supervisor  *PoolSupervisor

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
	kind := "network"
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
	// kind 决定冷却时长；任务级失败统一归为 network，让刚失败的出口短期内靠后。
	m.health.RecordFailure(name, "network", "", strings.TrimSpace(reason), 0)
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

func (m *Manager) syncHealthBindingsLocked() error {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	data, err := ReadProxyPoolData(m.aiHomeDir)
	if err != nil {
		return err
	}
	nodes := usablePoolNodes(data)
	source := indexSourceNodes(data.Nodes)
	entries := make([]RuntimeNodeEntry, 0, len(nodes))
	state, _ := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	if state == nil {
		// No live controller: expose source entries, never stale generated tags.
		for _, n := range nodes {
			entries = append(entries, runtimeEntryFromProxy(n.ID, n, true))
		}
	} else if cfg, ok := ReadPoolRuntimeConfig(m.aiHomeDir); ok && cfg != nil {
		ix := indexSourceNodes(nodes)
		for _, p := range cfg.Proxies {
			id := state.NodeIDs[p.Name]
			if len(state.NodeIDs) == 0 {
				id = source.resolve(BuildExitIdentity(p.Type, p.Server, p.Port))
			}
			i, ok := ix.byID[id]
			if !ok {
				continue
			}
			node := nodes[i]
			if NormalizeServer(node.Server) != NormalizeServer(p.Server) || node.Port != p.Port {
				continue
			}
			entry := runtimeEntryFromProxy(p.Name, node, true)
			entry.generation = state.StartedAt
			entries = append(entries, entry)
		}
	}
	m.health.bindSourceEntries(entries, source)
	return nil
}

type runtimeSnapshot struct {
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
	version     string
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

	if err := m.syncHealthBindingsLocked(); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	state, liveErr := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	if state == nil && m.supervisor != nil {
		if supErr := m.supervisor.LastError(); supErr != "" {
			liveErr = supErr
		}
	}
	cfg, _ := ReadPoolRuntimeConfig(m.aiHomeDir)
	policy := ReadNodePolicy(ctx, m.aiHomeDir)
	snapshots, events, refs := m.health.snapshotWithIndex(&policy)

	snap := &runtimeSnapshot{
		refs:      refs,
		available: state != nil || len(snapshots) > 0,
		ready:     false,
		lastError: liveErr,
		state:     state,
		cfg:       cfg,
		policy:    policy,
		snapshots: snapshots,
		events:    events,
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
	if cat, err := ReadEgressPoolCatalog(m.aiHomeDir); err == nil {
		snap.catalog = cat.Groups
	}
	snap.plannerNode = plannerNodes(snapshots, snap.catalog)
	snap.lanes, snap.overflow = m.buildLaneViewsLocked(ctx, snap)
	projectLaneAccounts(snap.snapshots, snap.lanes)
	return snap, nil
}

func (m *Manager) buildLaneViewsLocked(ctx context.Context, snap *runtimeSnapshot) ([]LaneView, []string) {
	if snap == nil {
		return []LaneView{}, []string{}
	}
	snap.accounts, _ = ListKnownAccounts(ctx, m.aiHomeDir)
	snap.bindings, _ = readBindingsForAccounts(ctx, m.aiHomeDir, snap.accounts)
	snap.assignments = m.assignments.listAssignments(ctx, snap.bindings)
	snap.overrides = ReadServerUpstreamOverrides(ctx, m.aiHomeDir)
	blocked := make(map[string]bool, len(snap.snapshots))
	for _, s := range snap.snapshots {
		if s.Blocked {
			blocked[s.Name] = true
		}
	}
	laneSlots := DefaultLaneSlots
	if snap.cfg != nil && len(snap.cfg.LanePorts) > 0 {
		laneSlots = len(snap.cfg.LanePorts)
	}
	snap.plannedAt = m.nowMS()
	snap.plan = ComputeEgressPlan(ctx, PlanInput{
		AIHomeDir:   m.aiHomeDir,
		Accounts:    snap.accounts,
		Overrides:   snap.overrides,
		Nodes:       snap.plannerNode,
		refs:        snap.refs,
		Catalog:     snap.catalog,
		Blocked:     blocked,
		LaneSlots:   laneSlots,
		Bindings:    snap.bindings,
		Assignments: snap.assignments,
		Evidence:    m.evidence,
		NowMS:       snap.plannedAt,
	})

	nodeIDByName := make(map[string]string, len(snap.snapshots))
	for _, s := range snap.snapshots {
		nodeIDByName[s.Name] = s.NodeID
	}

	views := make([]LaneView, 0, len(snap.plan.Plan))
	var overflow []string
	for idx, spec := range snap.plan.Plan {
		if idx >= laneSlots {
			overflow = append(overflow, spec.Key)
			continue
		}
		active := ""
		groupName := fmt.Sprintf("LANE-%d", idx)
		if snap.proxies != nil {
			if pInfo, ok := snap.proxies[groupName]; ok {
				active = strings.TrimSpace(pInfo.Now)
			}
		}
		proxyURL := ""
		if snap.ready && snap.state != nil && snap.cfg != nil && active != "" && slices.Contains(spec.Allowed, active) && idx < len(snap.cfg.LanePorts) && snap.cfg.LanePorts[idx] > 0 {
			expected := fmt.Sprintf("http://127.0.0.1:%d", snap.cfg.LanePorts[idx])
			for _, ref := range spec.Accounts {
				if (spec.SessionSlot < 0 && snap.state.Lanes[ref] == expected) || (spec.SessionSlot >= 0 && slices.Contains(snap.state.SessionLanes[ref], expected)) {
					proxyURL = expected
					break
				}
			}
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

// DescribePool 返回 WebUI 出口池面板数据（支持全量与筛选分页两种口径）。
func (m *Manager) DescribePool(ctx context.Context, query PoolQueryOptions) (*PoolDescribeResult, string, error) {
	snap, err := m.loadRuntimeSnapshot(ctx)
	if err != nil {
		return nil, "", err
	}
	nowMS := m.nowMS()
	boundAccounts := boundAccountSummaries(snap.bindings)
	if boundAccounts == nil {
		boundAccounts = []BoundAccountSummary{}
	}

	if !snap.available {
		return &PoolDescribeResult{
			Available:     false,
			Status:        nil,
			Nodes:         []NodeSnapshotView{},
			Events:        []HealthEvent{},
			NodePolicy:    nil,
			BoundAccounts: boundAccounts,
			ServerTime:    nowMS,
			Version:       "",
		}, "", nil
	}

	activeIndex := -1
	coolingCount := 0
	for idx, n := range snap.snapshots {
		if n.Name == snap.activeNode {
			activeIndex = idx
		}
		if n.Cooling {
			coolingCount++
		}
	}
	proxyURL := ""
	probePort := 0
	if snap.ready && snap.state != nil {
		proxyURL = snap.state.ProxyURL
	}
	laneSlots := DefaultLaneSlots
	if snap.cfg != nil {
		if snap.cfg.ProbePort > 0 {
			probePort = snap.cfg.ProbePort
		}
		if len(snap.cfg.LanePorts) > 0 {
			laneSlots = len(snap.cfg.LanePorts)
		}
		if proxyURL == "" && snap.ready && snap.cfg.MixedPort > 0 {
			proxyURL = fmt.Sprintf("http://127.0.0.1:%d", snap.cfg.MixedPort)
		}
	}

	policySummary := DescribeNodePolicy(snap.policy)
	status := &PoolStatusView{
		Ready:           snap.ready,
		ProxyURL:        proxyURL,
		NodeCount:       len(snap.snapshots),
		ActiveNodeIndex: activeIndex,
		ActiveNode:      snap.activeNode,
		WorkDir:         filepath.Join(m.aiHomeDir, "run", "egress-pool"),
		LastError:       snap.lastError,
		CoolingCount:    coolingCount,
		ProbeIntervalMS: DefaultProbeIntervalMS,
		ProbePort:       probePort,
		LaneSlots:       laneSlots,
		Lanes:           snap.lanes,
		LaneOverflow:    snap.overflow,
	}

	// A selection, lane move or policy update must invalidate a conditional GET
	// even when every probe counter is unchanged.
	payload, _ := json.Marshal([]any{NodesVersion(snap.snapshots), status, policySummary, boundAccounts, query.Page, query.PageSize, query.Filter, query.Query})
	hash := sha256.Sum256(payload)
	snap.version = fmt.Sprintf("%x", hash[:8])
	etag := fmt.Sprintf(`W/"%s"`, snap.version)
	if !query.HasPage {
		return &PoolDescribeResult{
			Available:     true,
			Status:        status,
			Nodes:         snap.snapshots,
			Events:        snap.events,
			NodePolicy:    &policySummary,
			BoundAccounts: boundAccounts,
			ServerTime:    nowMS,
			Version:       snap.version,
		}, etag, nil
	}

	counts := CountPoolNodes(snap.snapshots)
	filtered := FilterPoolNodes(snap.snapshots, query.Filter, query.Query)
	sorted := SortPoolNodes(filtered, snap.activeNode)
	paged, pagination := PaginatePoolNodes(sorted, query.Page, query.PageSize)

	return &PoolDescribeResult{
		Available:     true,
		Status:        status,
		Nodes:         paged,
		Events:        snap.events,
		NodePolicy:    &policySummary,
		NodeCounts:    &counts,
		Pagination:    &pagination,
		BoundAccounts: boundAccounts,
		ServerTime:    nowMS,
		Version:       snap.version,
	}, etag, nil
}

func matchesPoolFilter(node NodeSnapshotView, filter string) bool {
	switch filter {
	case "blocked":
		return node.Blocked
	case "cooling":
		return node.Cooling
	case "healthy":
		probeFailed := node.Probe != nil && !node.Probe.OK
		return !node.Blocked && !node.Cooling && !probeFailed
	case "used":
		return node.Uses > 0
	default:
		return true
	}
}

// FilterPoolNodes 按类别和关键字筛选节点。
func FilterPoolNodes(nodes []NodeSnapshotView, filter string, query string) []NodeSnapshotView {
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]NodeSnapshotView, 0, len(nodes))
	for _, node := range nodes {
		if !matchesPoolFilter(node, filter) {
			continue
		}
		if needle != "" {
			text := strings.ToLower(node.Name + " " + node.Label + " " + node.Server)
			if !strings.Contains(text, needle) {
				continue
			}
		}
		out = append(out, node)
	}
	return out
}

// SortPoolNodes 按与 Node/WebUI 完全一致的顺序排列：当前出口置顶 -> 冷却中 -> 冷却剩余最短 -> 最近使用。
func SortPoolNodes(nodes []NodeSnapshotView, activeNode string) []NodeSnapshotView {
	active := strings.TrimSpace(activeNode)
	out := make([]NodeSnapshotView, len(nodes))
	copy(out, nodes)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Name == active && b.Name != active {
			return true
		}
		if b.Name == active && a.Name != active {
			return false
		}
		if a.Cooling != b.Cooling {
			return a.Cooling
		}
		if a.Cooling && b.Cooling && a.CooldownRemainingMS != b.CooldownRemainingMS {
			return a.CooldownRemainingMS < b.CooldownRemainingMS
		}
		return b.LastUsedAt < a.LastUsedAt
	})
	return out
}

// CountPoolNodes 一次遍历计算各筛选分类总数。
func CountPoolNodes(nodes []NodeSnapshotView) PoolNodeCounts {
	counts := PoolNodeCounts{All: len(nodes)}
	for _, n := range nodes {
		if n.Blocked {
			counts.Blocked++
		}
		if n.Cooling {
			counts.Cooling++
		}
		if matchesPoolFilter(n, "healthy") {
			counts.Healthy++
		}
		if n.Uses > 0 {
			counts.Used++
		}
	}
	return counts
}

// PaginatePoolNodes 对节点切片执行边界保护的分页切片。
func PaginatePoolNodes(nodes []NodeSnapshotView, page int, pageSize int) ([]NodeSnapshotView, PoolPagination) {
	size := pageSize
	if size <= 0 {
		size = 50
	}
	if size > 500 {
		size = 500
	}
	total := len(nodes)
	pageCount := 1
	if total > 0 {
		pageCount = (total + size - 1) / size
	}
	safePage := page
	if safePage < 1 {
		safePage = 1
	}
	if safePage > pageCount {
		safePage = pageCount
	}
	start := (safePage - 1) * size
	if start > total {
		start = total
	}
	end := start + size
	if end > total {
		end = total
	}
	paged := make([]NodeSnapshotView, end-start)
	copy(paged, nodes[start:end])
	return paged, PoolPagination{
		Page:      safePage,
		PageSize:  size,
		Total:     total,
		PageCount: pageCount,
	}
}

// ProbePoolNodes 立即探测指定节点或全部节点。
func (m *Manager) ProbePoolNodes(ctx context.Context, nodeName string) PoolActionResult {
	target := strings.TrimSpace(nodeName)
	ctrl, _, err := m.resolveProbeEndpoint(ctx)
	if err != nil {
		return PoolActionResult{OK: false, Error: "egress_pool_not_ready"}
	}
	if err := m.syncHealthBindingsLocked(); err != nil {
		return PoolActionResult{OK: false, Error: "egress_pool_not_ready"}
	}
	if target != "" {
		info, ok := m.health.NodeInfo(target)
		if !ok {
			return PoolActionResult{OK: false, Error: "egress_pool_node_unknown"}
		}
		outcome := m.probeBoundNode(ctx, ctrl, info, EffectiveProbeTimeoutMS(ReadNodePolicy(ctx, m.aiHomeDir), m.probeTimeoutMS))
		_ = m.health.Save()
		if err := m.ReconcileLanes(ctx); err != nil {
			return PoolActionResult{OK: false, Error: err.Error()}
		}
		m.EmitChanged("probe")
		if !outcome.OK && outcome.Error != "probe_unreachable" {
			return PoolActionResult{OK: false, Error: outcome.Error}
		}
		return PoolActionResult{OK: true, Results: []NodeProbeOutcome{outcome}}
	}

	entries := m.health.Nodes()
	results := make([]NodeProbeOutcome, len(entries))
	if len(entries) == 0 {
		return PoolActionResult{OK: true, Results: results}
	}
	timeoutMS := EffectiveProbeTimeoutMS(ReadNodePolicy(ctx, m.aiHomeDir), m.probeTimeoutMS)
	workers := DefaultProbeConcurrency
	if len(entries) < workers {
		workers = len(entries)
	}
	jobs := make(chan int, len(entries))
	for i := range entries {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				results[idx] = m.probeBoundNode(ctx, ctrl, entries[idx], timeoutMS)
			}
		}()
	}
	wg.Wait()
	_ = m.health.Save()
	if err := m.ReconcileLanes(ctx); err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	m.EmitChanged("probe")
	return PoolActionResult{OK: true, Results: results}
}

// SelectPoolNode 切换 GLOBAL 组到指定节点。
func (m *Manager) SelectPoolNode(ctx context.Context, nodeName string) PoolActionResult {
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	target := strings.TrimSpace(nodeName)
	state, _ := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	ctrl, _, err := m.resolveProbeEndpoint(ctx)
	if err != nil {
		return PoolActionResult{OK: false, Error: "egress_pool_not_ready"}
	}
	if err := m.syncHealthBindingsLocked(); err != nil {
		return PoolActionResult{OK: false, Error: "egress_pool_not_ready"}
	}
	info, ok := m.health.NodeInfo(target)
	if !ok {
		return PoolActionResult{OK: false, Error: "egress_pool_node_unknown"}
	}
	target = info.Name
	policy, err := ReadNodePolicyStrict(ctx, m.aiHomeDir)
	if err != nil {
		return PoolActionResult{OK: false, Error: err.Error()}
	}
	if m.health.BlockedReason(target, &policy).Status == "blocked" || m.health.IsCooling(target, m.nowMS()) {
		return PoolActionResult{OK: false, Error: "egress_pool_node_blocked"}
	}
	proxies, err := ctrl.GetProxies(ctx)
	if err != nil {
		return PoolActionResult{OK: false, Error: "egress_pool_controller_unavailable"}
	}
	global := poolGlobalGroup(state)
	previous := strings.TrimSpace(proxies[global].Now)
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

// ListPoolGroupsTree 返回「节点池组 → 节点池 → 节点」三层只读视图。
func (m *Manager) ListPoolGroupsTree(ctx context.Context) []ResourceGroupView {
	snap, err := m.loadRuntimeSnapshot(ctx)
	if err != nil || snap == nil {
		return []ResourceGroupView{}
	}
	return resourceTree(ctx, m.entities, snap)
}

// ListPoolsView 返回全部代理池视图。
func (m *Manager) ListPoolsView(ctx context.Context) []ResourcePoolView {
	groups := m.ListPoolGroupsTree(ctx)
	var pools []ResourcePoolView
	seen := map[string]bool{}
	for _, g := range groups {
		for _, p := range g.Pools {
			if !seen[p.PoolID] {
				pools = append(pools, p)
				seen[p.PoolID] = true
			}
		}
	}
	if pools == nil {
		return []ResourcePoolView{}
	}
	return pools
}

// GetPoolView 返回单个代理池视图。
func (m *Manager) GetPoolView(ctx context.Context, poolID string) (*ResourcePoolView, bool) {
	id := strings.TrimSpace(poolID)
	for _, p := range m.ListPoolsView(ctx) {
		if p.PoolID == id {
			copyP := p
			return &copyP, true
		}
	}
	return nil, false
}

// GetNodeView 返回单个节点视图。
func (m *Manager) GetNodeView(ctx context.Context, nodeID string) (*ResourceNodeView, bool) {
	id := strings.TrimSpace(nodeID)
	for _, p := range m.ListPoolsView(ctx) {
		for _, n := range p.Nodes {
			if n.NodeID == id {
				copyN := n
				return &copyN, true
			}
		}
	}
	return nil, false
}

// BuildDiagnosticView 返回限定范围内的实测诊断视图。
func (m *Manager) BuildDiagnosticView(ctx context.Context, query AccountDiagnosticQuery) AccountDiagnosticView {
	return BuildAccountDiagnosticView(ctx, m.evidence, query)
}

// ReconcileLanes 根据最新绑定与策略重新计算车道；若本地 mihomo 控制面存活，则即时同步各车道选择与 state.json。
func (m *Manager) ReconcileLanes(ctx context.Context) (result error) {
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	state, _ := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	if state == nil {
		return nil
	}
	// A disconnected editor must not abort a committed policy update. Bound
	// the operation independently and only fail closed on the affected core.
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	defer func() {
		if result != nil && state.CorePID > 0 && m.supervisor != nil && m.supervisor.stopOwned(state.CorePID) {
			m.EmitChanged("pool-stopped")
		}
	}()
	cfg, ok := ReadPoolRuntimeConfig(m.aiHomeDir)
	if !ok || cfg == nil {
		return errors.New("egress_pool_config_unavailable")
	}
	ctrl := NewControllerClient(state.ControllerPort, state.Secret, m.httpClient)
	proxies, err := ctrl.GetProxies(ctx)
	if err != nil {
		return errors.New("egress_pool_controller_unavailable")
	}
	if err := m.syncHealthBindingsLocked(); err != nil {
		return err
	}
	policy, err := ReadNodePolicyStrict(ctx, m.aiHomeDir)
	if err != nil {
		return err
	}
	snapshots, _, refs := m.health.snapshotWithIndex(&policy)
	laneSlots := len(cfg.LanePorts)
	planResult := m.planSnapshot(ctx, snapshots, refs, laneSlots)
	// Unassigned and blocked ports must reject traffic even for existing clients.
	desired := make(map[string]string, len(cfg.LanePorts)+1)
	for i := range cfg.LanePorts {
		desired[LaneGroupName(i)] = ""
	}
	global := poolGlobalGroup(state)
	current := proxies[global].Now
	if _, found := m.health.NodeInfo(current); !found || m.health.BlockedReason(current, &policy).Status == "blocked" || m.health.IsCooling(current, m.nowMS()) {
		desired[global] = ""
		if best := m.health.PickBest(nil, &policy, m.nowMS()); best >= 0 && best < len(snapshots) {
			desired[global] = snapshots[best].Name
		}
	}
	nextLanes := make(map[string]string)
	nextSessionLanes := make(map[string][]string)
	selectedByAvoid := make(map[string]map[string]bool)
	atMS := m.nowMS()

	for idx, spec := range planResult.Plan {
		if idx >= laneSlots {
			for _, ref := range spec.Accounts {
				if _, ok := nextLanes[ref]; !ok {
					nextLanes[ref] = ""
				}
			}
			continue
		}
		port := cfg.LanePorts[idx]
		groupName := LaneGroupName(idx)
		currentActive := strings.TrimSpace(proxies[groupName].Now)
		avoid := selectedByAvoid[spec.AvoidGroup]
		allowed := make(map[string]bool, len(spec.Allowed))
		for _, name := range spec.Allowed {
			if !avoid[name] {
				allowed[name] = true
			}
		}
		chosen := ""
		if allowed[currentActive] && !m.health.IsCooling(currentActive, atMS) {
			chosen = currentActive
		} else {
			picked := m.health.PickBest(allowed, &policy, atMS)
			if picked < 0 && spec.SessionSlot < 0 && len(avoid) > 0 {
				for _, name := range spec.Allowed {
					allowed[name] = true
				}
				picked = m.health.PickBest(allowed, &policy, atMS)
			}
			if picked >= 0 && picked < len(snapshots) {
				chosen = snapshots[picked].Name
			}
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
				if laneURL != "" {
					nextSessionLanes[ref] = append(nextSessionLanes[ref], laneURL)
				}
			}
		} else {
			for _, ref := range spec.Accounts {
				nextLanes[ref] = laneURL
			}
		}
	}

	switched, err := applySelections(ctx, ctrl, proxies, desired)
	if err != nil {
		return err
	}
	lanesChanged := !equalLaneMaps(state.Lanes, nextLanes) || !equalSessionLaneMaps(state.SessionLanes, nextSessionLanes)
	state.Lanes = nextLanes
	state.SessionLanes = nextSessionLanes
	if lanesChanged {
		live, _ := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
		if live == nil || live.StartedAt != state.StartedAt || live.CorePID != state.CorePID {
			return errors.New("egress_pool_generation_changed")
		}
		data, err := json.MarshalIndent(state, "", "  ")
		if err != nil || writeStateFileAtomic(m.aiHomeDir, append(data, '\n')) != nil {
			return errors.New("egress_pool_state_write_failed")
		}
	}
	if switched || lanesChanged {
		m.EmitChanged("reconcile-lanes")
	}
	return nil
}

func equalLaneMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if other, ok := b[k]; !ok || other != v {
			return false
		}
	}
	return true
}

func equalSessionLaneMaps(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || len(va) != len(vb) {
			return false
		}
		for i := range va {
			if va[i] != vb[i] {
				return false
			}
		}
	}
	return true
}

func writeStateFileAtomic(aiHomeDir string, data []byte) error {
	p := filepath.Join(strings.TrimSpace(aiHomeDir), "run", "egress-pool", "state.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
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

package egress

import (
	"context"
	"errors"

	"github.com/madou1217/ai_home/internal/runtime/egresssource"
)

var errPoolGenerationChanged = errors.New("egress_pool_generation_changed")

// Read the registry once. Tags, endpoint aliases and the group exporter must
// all refer to these exact nodes. Never borrow config from a previous core.
func (m *Manager) bindRuntimeSource(snap *runtimeSnapshot) (ProxyPoolData, []ProxyNode, error) {
	snap.stamps = egresssource.Read(m.aiHomeDir)
	snap.state, snap.lastError = ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	data, err := ReadProxyPoolData(m.aiHomeDir)
	if err != nil {
		return data, nil, err
	}
	nodes := usablePoolNodes(data)
	source := indexSourceNodes(data.Nodes)
	entries := make([]RuntimeNodeEntry, 0, len(nodes))
	if state := snap.state; state == nil {
		for _, n := range nodes {
			entries = append(entries, runtimeEntryFromProxy(n.ID, n, true))
		}
	} else {
		if state.EngineFingerprint != "" && state.EngineFingerprint != engineFingerprint(nodes) {
			return data, nil, errPoolGenerationChanged
		}
		cfg, ok := runtimeConfigForState(m.aiHomeDir, state)
		if !ok {
			return data, nil, errors.New("egress_pool_config_unavailable")
		}
		snap.cfg = cfg
		usable := make(map[string]int, len(nodes))
		for i, node := range nodes {
			usable[NodeEntityID(node)] = i
		}
		for _, p := range cfg.Proxies {
			id := state.NodeIDs[p.Name]
			if len(state.NodeIDs) == 0 {
				id = source.resolve(BuildExitIdentity(p.Type, p.Server, p.Port))
			}
			i, ok := usable[id]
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
	return data, nodes, nil
}

func (m *Manager) syncHealthBindingsLocked() error {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	_, _, err := m.bindRuntimeSource(&runtimeSnapshot{})
	return err
}

// Capture the immutable health index and preference scores under the same
// binding lock. No controller I/O, account reads or planning under this lock.
func (m *Manager) captureRuntimeSource(ctx context.Context, snap *runtimeSnapshot, catalog bool) error {
	m.syncMu.Lock()
	data, usable, err := m.bindRuntimeSource(snap)
	if err == nil {
		snap.policy, err = ReadNodePolicyStrict(ctx, m.aiHomeDir)
	}
	if err == nil {
		snap.snapshots, snap.events, snap.refs = m.health.snapshotWithIndex(&snap.policy)
	}
	m.syncMu.Unlock()
	if err != nil {
		return err
	}
	if catalog {
		snap.catalog = readAggregatorCatalogGroups(m.aiHomeDir, data, usable)
		snap.plannerNode = plannerNodes(snap.snapshots, snap.catalog)
	}
	if snap.stamps != egresssource.Read(m.aiHomeDir) {
		return errPoolGenerationChanged
	}
	return nil
}

func poolLanesCurrent(home string, state *PoolStateFile) bool {
	if state == nil {
		return false
	}
	// 车道端口与运行中内核的节点映射只取决于引擎节点配置（EngineFingerprint），
	// 不取决于 proxy-pool.json 的文件 mtime。MeasureLatency（latencyMs/lastChecked）、
	// 订阅同步（lastSyncedAt/updatedAt）等纯元数据写入都会改变 SourceRevision(mtime:size)，
	// 若按 mtime 判失效，后台每次测速/同步都会让所有 pool 网关请求在 ReconcileLanes
	// 追上之前报 egress_pool_generation_changed → 503 account_egress_unavailable。
	if state.EngineFingerprint != "" {
		return state.EngineFingerprint == PoolFingerprint(home)
	}
	if state.SourceRevision != "" {
		return state.SourceRevision == egresssource.Read(home).String()
	}
	return true
}

func (m *Manager) checkSelectionSource(snap *runtimeSnapshot) error {
	if snap.state == nil || snap.stamps != egresssource.Read(m.aiHomeDir) {
		return errPoolGenerationChanged
	}
	return m.checkPoolGeneration(snap.state)
}

func (m *Manager) compilePlan(ctx context.Context, snap *runtimeSnapshot) error {
	var err error
	snap.accounts, err = ListKnownAccounts(ctx, m.aiHomeDir)
	if err != nil {
		return err
	}
	snap.bindings, err = readBindingsForAccounts(ctx, m.aiHomeDir, snap.accounts)
	if err != nil {
		return errors.New("egress_pool_bindings_read_failed")
	}
	pools, groups, err := m.entities.readPoolEntities(ctx)
	if err != nil {
		return err
	}
	snap.membership = newMembershipIndex(snap.plannerNode, snap.refs, snap.catalog, pools, groups)
	snap.assignments = m.assignments.listAssignments(ctx, snap.bindings)
	snap.overrides, err = readServerUpstreamOverrides(ctx, m.aiHomeDir)
	if err != nil {
		return errors.New("egress_pool_server_config_read_failed")
	}
	blocked := make(map[string]bool)
	slowBlocked := make(map[string]bool)
	for _, s := range snap.snapshots {
		if !s.routable() {
			blocked[s.Name] = true
			if s.slowOnlyBlocked() {
				slowBlocked[s.Name] = true
			}
		}
	}
	laneSlots := DefaultLaneSlots
	if snap.cfg != nil {
		laneSlots = len(snap.cfg.LanePorts)
	}
	snap.plannedAt = m.nowMS()
	snap.plan = ComputeEgressPlan(ctx, PlanInput{
		AIHomeDir: m.aiHomeDir, Accounts: snap.accounts, Overrides: snap.overrides,
		Nodes: snap.plannerNode, membership: &snap.membership,
		Blocked: blocked, SlowBlocked: slowBlocked, LaneSlots: laneSlots, Bindings: snap.bindings,
		Assignments: snap.assignments, Evidence: m.evidence, NowMS: snap.plannedAt,
	})
	return snap.assignLaneSlots(m.aiHomeDir)
}

func (m *Manager) computeCurrentPlan(ctx context.Context) PlannedEgressResult {
	snap := &runtimeSnapshot{}
	if m.captureRuntimeSource(ctx, snap, true) != nil || m.compilePlan(ctx, snap) != nil {
		return PlannedEgressResult{}
	}
	return snap.plan
}

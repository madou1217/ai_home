package egress

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/egresssource"
)

func (s *PoolSupervisor) rawPIDAlive(pid int) bool {
	if s != nil && s.processAlivePID != nil {
		return s.processAlivePID(pid)
	}
	return DefaultPIDAlive(pid)
}

// adoptRunningPoolCore 接管旧服务进程退出后仍然存活的兼容内核。
//
// `aih server restart` 期间旧服务优雅退出或被强制结束时，只要内核与车道
// 监听仍在，新服务就在启动装配完成后直接接管同一个 corePid（保留 secret、
// 端口、车道与已选节点），运行中的 CLI 会话全程不会看到车道端口 ECONNREFUSED。
// 任何不匹配（配置指纹、来源版本、控制端口、内核身份/能力）都放弃接管并
// 走原有的孤儿回收 + 重建路径。
func (s *PoolSupervisor) adoptRunningPoolCore(
	ctx context.Context,
	gen uint64,
	core *PoolCore,
	data ProxyPoolData,
	nodes []ProxyNode,
) (PoolStartResult, bool) {
	if s == nil || s.mgr == nil || core == nil || len(nodes) == 0 {
		return PoolStartResult{}, false
	}
	state, err := ReadPoolStateFile(s.aiHomeDir)
	if err != nil || state == nil || state.Version != stateFileVersion {
		return PoolStartResult{}, false
	}
	if state.CorePID <= 0 || state.OwnerPID == s.ownerPID {
		return PoolStartResult{}, false
	}
	alive := s.rawPIDAlive
	// 旧 owner 还活着说明同一时刻有两个服务实例：不抢它的内核。
	if alive(state.OwnerPID) || !alive(state.CorePID) {
		return PoolStartResult{}, false
	}
	skip := func(reason string) (PoolStartResult, bool) {
		if s.logger != nil {
			s.logger("egress-pool adoption skipped: " + reason)
		}
		return PoolStartResult{}, false
	}
	if state.CoreKind != string(core.Kind) {
		return skip("core_kind_mismatch")
	}
	if state.ControllerPort != s.controllerPort || state.Secret == "" ||
		state.ProxyURL != fmt.Sprintf("http://%s:%d", PoolBindHost, s.mixedPort) {
		return skip("listener_or_controller_mismatch")
	}
	if command := processCommand(ctx, state.CorePID); command != "" && !looksLikeAIHPoolCore(command) {
		return skip("core_identity_mismatch")
	}
	fingerprint := engineFingerprint(nodes)
	if state.EngineFingerprint == "" || state.EngineFingerprint != fingerprint {
		return skip("engine_fingerprint_mismatch")
	}
	// 节点源文件每次启动都会被重写（内容与指纹可能相同），因此不能用
	// SourceRevision 拒绝接管；节点指纹一致才是配置兼容的权威判据。接管后
	// 把 SourceRevision 对齐到当前值，让车道解析立刻认为 generation 有效。
	revision := egresssource.Read(s.aiHomeDir).String()
	names, entries, err := adoptedPoolEntries(s.aiHomeDir, state, nodes)
	if err != nil || len(names) == 0 {
		return skip("config_node_mapping_mismatch")
	}
	ctrl := NewControllerClient(state.ControllerPort, state.Secret, s.mgr.httpClient)
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	proxies, err := ctrl.GetProxies(reqCtx)
	cancel()
	if err != nil {
		return skip("controller_unavailable")
	}
	activeIndex := 0
	if group, ok := proxies[poolGlobalGroup(state)]; ok {
		for i, name := range names {
			if name == strings.TrimSpace(group.Now) {
				activeIndex = i
				break
			}
		}
	}

	adopted := clonePoolStateForOwner(state, s.ownerPID)
	adopted.SourceRevision = revision
	source := indexSourceNodes(data.Nodes)
	s.mgr.syncMu.Lock()
	s.mgr.health.bindSourceEntries(entries, source)
	s.mgr.syncMu.Unlock()

	s.mu.Lock()
	if s.generation != gen {
		s.mu.Unlock()
		return PoolStartResult{}, false
	}
	s.coreKind = core.Kind
	s.coreVersion = state.CoreVersion
	s.globalGroup = poolGlobalGroup(state)
	s.controllerSecret = state.Secret
	s.workDir = filepath.Join(s.aiHomeDir, "run", "egress-pool")
	s.proc = nil
	s.spawnedCorePID = state.CorePID
	s.childAlive = true
	s.lastError = ""
	s.mu.Unlock()

	if err := s.publishInitialPoolState(gen, &adopted, names, activeIndex); err != nil {
		s.mu.Lock()
		if s.generation == gen && s.spawnedCorePID == state.CorePID {
			s.started = false
			s.childAlive = false
			s.spawnedCorePID = 0
			s.publishedState = nil
			s.nodeNames = nil
			s.controllerSecret = ""
		}
		s.mu.Unlock()
		return PoolStartResult{}, false
	}
	s.mu.Lock()
	if s.generation != gen || !s.childAlive || s.spawnedCorePID != state.CorePID {
		s.mu.Unlock()
		return PoolStartResult{}, false
	}
	s.started = true
	s.activeNodeIndex = activeIndex
	s.mu.Unlock()
	s.mgr.cachePoolFingerprint(fingerprint)
	_ = ClearRestartHandoff(s.aiHomeDir)

	s.watchAdoptedPoolCore(gen, state.CorePID, &adopted)
	s.startProbeLoop(gen)
	s.mgr.triggerInitialMaintenance()
	s.mgr.EmitChanged("pool-ready")
	if s.logger != nil {
		s.logger(fmt.Sprintf("egress-pool adopted running core pid %d: %d nodes on %s", state.CorePID, len(names), adopted.ProxyURL))
	}
	return PoolStartResult{OK: true, ProxyURL: adopted.ProxyURL, NodeCount: len(names)}, true
}

// adoptedPoolEntries 按运行配置重建节点名与健康索引条目，并核对每个代理
// 条目都仍能解析到当前节点集合里的同一端点。
func adoptedPoolEntries(home string, state *PoolStateFile, nodes []ProxyNode) ([]string, []RuntimeNodeEntry, error) {
	if state == nil {
		return nil, nil, errors.New("egress_pool_state_missing")
	}
	cfg, ok := runtimeConfigForState(home, state)
	if !ok || len(cfg.Proxies) == 0 {
		return nil, nil, errors.New("egress_pool_config_unavailable")
	}
	usable := make(map[string]int, len(nodes))
	for i, node := range nodes {
		usable[NodeEntityID(node)] = i
	}
	names := make([]string, 0, len(cfg.Proxies))
	entries := make([]RuntimeNodeEntry, 0, len(cfg.Proxies))
	for _, proxy := range cfg.Proxies {
		id := state.NodeIDs[proxy.Name]
		index, found := usable[id]
		if !found {
			return nil, nil, errors.New("egress_pool_adopted_node_unresolved")
		}
		node := nodes[index]
		if NormalizeServer(node.Server) != NormalizeServer(proxy.Server) || node.Port != proxy.Port {
			return nil, nil, errors.New("egress_pool_adopted_node_mismatch")
		}
		entry := runtimeEntryFromProxy(proxy.Name, node, true)
		entry.generation = state.StartedAt
		names = append(names, proxy.Name)
		entries = append(entries, entry)
	}
	return names, entries, nil
}

func clonePoolStateForOwner(state *PoolStateFile, ownerPID int) PoolStateFile {
	cloned := *state
	cloned.OwnerPID = ownerPID
	if state.NodeIDs != nil {
		cloned.NodeIDs = make(map[string]string, len(state.NodeIDs))
		for key, value := range state.NodeIDs {
			cloned.NodeIDs[key] = value
		}
	}
	if state.Lanes != nil {
		cloned.Lanes = make(map[string]string, len(state.Lanes))
		for key, value := range state.Lanes {
			cloned.Lanes[key] = value
		}
	}
	if state.SessionLanes != nil {
		cloned.SessionLanes = make(map[string][]string, len(state.SessionLanes))
		for key, value := range state.SessionLanes {
			cloned.SessionLanes[key] = append([]string(nil), value...)
		}
	}
	if state.LaneOverflow != nil {
		cloned.LaneOverflow = make(map[string]bool, len(state.LaneOverflow))
		for key, value := range state.LaneOverflow {
			cloned.LaneOverflow[key] = value
		}
	}
	return cloned
}

// watchAdoptedPoolCore 轮询接管内核的存活状态；没有子进程 Wait 句柄，
// 因此用原始进程存活判断而不是 isTrackedAlivePID 的自我跟踪。
func (s *PoolSupervisor) watchAdoptedPoolCore(gen uint64, corePID int, expected *PoolStateFile) {
	interval := s.startupPollInterval
	if interval <= 0 {
		interval = 200 * time.Millisecond
	}
	if interval > 500*time.Millisecond {
		interval = 500 * time.Millisecond
	}
	alive := s.rawPIDAlive
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			s.mu.Lock()
			tracked := s.generation == gen && s.spawnedCorePID == corePID && s.childAlive
			s.mu.Unlock()
			if !tracked || alive(corePID) {
				if !tracked {
					return
				}
				continue
			}
			s.mu.Lock()
			if s.generation == gen && s.spawnedCorePID == corePID && s.childAlive {
				s.childAlive = false
				s.started = false
				s.publishedState = nil
				s.spawnedCorePID = 0
				s.proc = nil
				s.nodeNames = nil
				s.mu.Unlock()
				s.mgr.removePoolGeneration(expected)
				s.mgr.EmitChanged("pool-stopped")
				return
			}
			s.mu.Unlock()
			return
		}
	}()
}

// releaseForHandoff 在服务重启时保留内核与状态文件，只停掉本进程的后台
// 探测/维护循环，供下一个服务实例接管。
func (s *PoolSupervisor) releaseForHandoff() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	if !s.started || !s.childAlive || s.startInFlight != nil {
		s.mu.Unlock()
		return false
	}
	s.releasing = true
	s.mu.Unlock()
	s.stopProbeLoop()
	if s.mgr != nil && s.mgr.health != nil {
		_ = s.mgr.health.Save()
	}
	return true
}

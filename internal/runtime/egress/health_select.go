package egress

import (
	"strings"
	"time"
)

func currentUnixMS() int64 {
	return time.Now().UnixMilli()
}

// Nodes 返回当前绑定的运行节点摘要列表副本。
func (l *NodeHealthLedger) Nodes() []RuntimeNodeEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]RuntimeNodeEntry, len(l.nodes))
	copy(out, l.nodes)
	return out
}

// IsCooling 判断指定节点在给定时刻是否处于有效冷却期（已废弃的 ip_blocked 除外）。
func (l *NodeHealthLedger) IsCooling(name string, atMS int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.isCoolingLocked(strings.TrimSpace(name), l.effectiveAtLocked(atMS))
}

func (l *NodeHealthLedger) effectiveAtLocked(atMS int64) int64 {
	if atMS > 0 {
		return atMS
	}
	return l.now()
}

func (l *NodeHealthLedger) isCoolingLocked(name string, at int64) bool {
	entry, found := l.entryByNameLocked(name)
	if !found {
		return false
	}
	stats := l.byIdentity[entry.healthKey()]
	if stats == nil {
		return false
	}
	return stats.CooldownKind != legacyIPBlockedKind && stats.CooldownUntil > at
}

// CoolingUntilByIdentity 返回指定出口身份的冷却截止时间；未冷却返回 0,false。
func (l *NodeHealthLedger) CoolingUntilByIdentity(identity string, atMS int64) (int64, bool) {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return 0, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, found := l.entryByIdentityLocked(identity)
	if !found {
		return 0, false
	}
	stats := l.byIdentity[entry.healthKey()]
	if stats == nil {
		return 0, false
	}
	at := l.effectiveAtLocked(atMS)
	var until int64
	if stats.CooldownKind != legacyIPBlockedKind && stats.CooldownUntil > at {
		until = stats.CooldownUntil
	}
	if stats.TaskCooldownUntil > at && stats.TaskCooldownUntil > until {
		until = stats.TaskCooldownUntil
	}
	if until <= at {
		return 0, false
	}
	return until, true
}

// CoolingCount 统计当前处于冷却状态的节点数。
func (l *NodeHealthLedger) CoolingCount(atMS int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	at := l.effectiveAtLocked(atMS)
	count := 0
	for _, entry := range l.nodes {
		if l.isCoolingLocked(entry.Name, at) {
			count++
		}
	}
	return count
}

// BlockedReason 基于节点策略与最近一次探测（较新的实测优先，同时间优先核心探测）返回拦截结论。
func (l *NodeHealthLedger) BlockedReason(name string, policy *NodePolicy) NodeDecision {
	if policy == nil {
		return NodeDecision{Status: "allow"}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.blockedReasonLocked(strings.TrimSpace(name), policy)
}

func (l *NodeHealthLedger) blockedReasonLocked(name string, policy *NodePolicy) NodeDecision {
	if policy == nil {
		return NodeDecision{Status: "allow"}
	}
	entry, found := l.entryByNameLocked(name)
	if !found {
		return NodeDecision{Status: "allow"}
	}
	stats := l.byIdentity[entry.healthKey()]
	return decideRuntimeNode(*policy, entry, entry.latestProbe(stats))
}

func (entry RuntimeNodeEntry) latestProbe(stats *NodeHealthStats) *ProbeFact {
	if stats != nil && stats.Probe != nil && (entry.LibraryProbe == nil || stats.Probe.At >= entry.LibraryProbe.At) {
		return stats.Probe
	}
	return entry.LibraryProbe
}

// PickNext 从 fromIndex 之后按顺序寻找下一个未被冷却也未被拦截的节点索引；
// allowed 非 nil 时仅从中挑选（空集合返回 -1）；avoid 为尽量避开集合，无可避开时放宽。
// 冷却中或策略拒绝的节点绝不能作为兜底。
func (l *NodeHealthLedger) PickNext(fromIndex int, allowed map[string]bool, avoid map[string]bool, policy *NodePolicy, atMS int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	count := len(l.nodes)
	at := l.effectiveAtLocked(atMS)
	fallback := -1
	for step := 1; step <= count; step++ {
		idx := ((fromIndex+step)%count + count) % count
		entry := l.nodes[idx]
		if !entry.Enabled || (allowed != nil && !allowed[entry.Name]) || l.isCoolingLocked(entry.Name, at) || l.blockedReasonLocked(entry.Name, policy).Status == "blocked" {
			continue
		}
		if !avoid[entry.Name] {
			return idx
		}
		if fallback < 0 {
			fallback = idx
		}
	}
	return fallback
}

// DueForProbe 返回待探测节点名（网络类冷却中 + 被策略拦截 + 从未核心探测）。
func (l *NodeHealthLedger) DueForProbe(limit int, policy *NodePolicy, atMS int64) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if limit <= 0 {
		limit = 8
	}
	at := l.effectiveAtLocked(atMS)
	var out []string
	// A permanently failing first page must not starve the rest of the pool.
	for scanned := 0; scanned < len(l.nodes); scanned++ {
		i := l.probeCursor % len(l.nodes)
		l.probeCursor = i + 1
		entry := l.nodes[i]
		stats := l.byIdentity[entry.healthKey()]
		if stats == nil {
			continue
		}
		decision := l.blockedReasonLocked(entry.Name, policy)
		if decision.Reason == BlockReasonManual {
			continue
		}
		due := (stats.CooldownUntil > at && stats.CooldownKind == "network") ||
			decision.Status == "blocked" || stats.Probe == nil || at-stats.Probe.At >= ProbeFreshMS
		if due {
			out = append(out, entry.Name)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

// ProbeFreshMS 是“节点最近一次核心探测仍可信”的时间窗。
const ProbeFreshMS = 15 * 60 * 1000

// 偏好分档常量。对外暴露「从未探测」这一档，供没有账本事实的候选
// （例如 SSH 出口）按同一口径计分，避免调用方各自写一个魔数。
const (
	// ScoreNeverProbed 是「账本里没有该出口的事实」的分数。
	ScoreNeverProbed = 500
	// ScoreStaleSuccess 是探测成功但已超出新鲜窗的分数。
	ScoreStaleSuccess = 400
	// ScoreStaleFailure 是探测失败且已超出新鲜窗的分数。
	ScoreStaleFailure = 300
	// ScoreFreshFailure 是刚探测失败的分数（最低，不首选）。
	ScoreFreshFailure = 0
)

// PickBest 从允许集合中按“新鲜成功 > 未知 > 陈旧成功 > 新鲜失败”评分选节点。
//
// 与 PickNext 的“按顺序轮换”不同，PickBest 用于初始车道与失效车道的重新选择：
// 不把陈旧的成功探测当成可靠事实，也不在新鲜失败后继续首选该节点。
// 没有可用候选（全被拦截/冷却）时返回 -1。
func (l *NodeHealthLedger) PickBest(allowed map[string]bool, policy *NodePolicy, atMS int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.nodes) == 0 || (allowed != nil && len(allowed) == 0) {
		return -1
	}
	at := l.effectiveAtLocked(atMS)
	best := -1
	bestScore := -1
	for idx, entry := range l.nodes {
		if !entry.Enabled || (allowed != nil && !allowed[entry.Name]) {
			continue
		}
		if l.isCoolingLocked(entry.Name, at) || l.blockedReasonLocked(entry.Name, policy).Status == "blocked" {
			continue
		}
		score := l.preferenceScoreLocked(entry, at)
		if score > bestScore {
			bestScore = score
			best = idx
		}
	}
	return best
}

// PreferenceScore 返回单个出口名当前的偏好分（越大越优先）。
//
// 别名排序与 PickBest 共用同一份评分：这里是「哪个出口更值得先用」的唯一推导，
// 候选列表与自动轮换都从它取序，而不是各自另写一套规则。
// 未知出口名返回 0（排在有事实的出口之后）。
func (l *NodeHealthLedger) PreferenceScore(name string, atMS int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, found := l.entryByNameLocked(strings.TrimSpace(name))
	if !found {
		return 0
	}
	return l.preferenceScoreLocked(entry, l.effectiveAtLocked(atMS))
}

// PreferenceScoreByIdentity 按稳定出口身份（如 anytls|IP|port）查偏好分。
//
// 租约候选来自订阅快照，名字是订阅里的显示名；健康账本按池配置名字与出口身份
// 绑定。两者常常不同名（实测候选叫「🇨🇳 Taiwan丨03」、账本叫 node-xx），
// 因此候选排序必须按身份查，否则所有分数都是 0、排序退化成 ID 序。
func (l *NodeHealthLedger) PreferenceScoreByIdentity(identity string, atMS int64) int {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	at := l.effectiveAtLocked(atMS)
	if entry, ok := l.entryByIdentityLocked(identity); ok {
		return l.preferenceScoreLocked(entry, at)
	}
	return 0
}

// preferenceScoreLocked 是出口偏好分的唯一实现。
//
// 分档与 PickBest 文档承诺的顺序一致：
// 新鲜成功(600–1000) > 未知(500) > 陈旧成功(400) > 陈旧失败/仅节点库探测(300) > 新鲜失败(0)。
//
// 关键一条：陈旧失败必须低于陈旧成功。旧实现给陈旧失败 400、陈旧成功 200，
// 于是「很久以前失败过一次」会排在「很久以前成功过」前面，而且当全部探测都
// 过期时（实测 572 个事实全部超过 15 分钟新鲜窗），整个排序会变成按失败次数
// 优先，与文档和直觉都相反。
func (l *NodeHealthLedger) preferenceScoreLocked(entry RuntimeNodeEntry, at int64) int {
	stats := l.byIdentity[entry.healthKey()]
	switch {
	case stats != nil && stats.Probe != nil && stats.Probe.At > 0:
		fresh := at-stats.Probe.At <= ProbeFreshMS
		switch {
		case stats.Probe.OK && fresh:
			score := 1000 - int(stats.Probe.LatencyMS/10)
			if score < 600 {
				score = 600
			}
			return score
		case stats.Probe.OK:
			return ScoreStaleSuccess
		case fresh:
			return ScoreFreshFailure
		default:
			return ScoreStaleFailure
		}
	case entry.LibraryProbe != nil && entry.LibraryProbe.OK:
		return ScoreStaleFailure
	}
	return ScoreNeverProbed
}

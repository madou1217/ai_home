package sessioninventory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
	"github.com/madou1217/ai_home/internal/runtime/sessionproject"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// 原生 Go 启动不创建 tmux pane：claude/codebuddy 等会话只在
// run/provider-session-state 或 Provider 自己的会话库里留有事实。aih ss 只读
// tmux 与 Codex 锁文件时会把它们全部漏掉，看起来就是「没有任何数据」。
//
// 这里把「仍然存活的 Provider CLI 进程」投影成只读的 NativeOnly 行：
//   - 进程身份与 cwd 从宿主进程表读取，沿父链确认由 aih 启动；
//   - 会话身份优先用 hook 状态（精确 session id），否则用该目录下最新的原生会话；
//   - 进入动作仍走 aih <provider> resume <id>，不复制 Provider 行为。
const nativeSessionActiveWindow = 10 * time.Minute

type nativeStateSession struct {
	Provider       string
	ID             string
	CWD            string
	LastEventAt    int64
	TurnState      string
	TurnBoundaryAt int64
}

type nativeSelectedSession struct {
	Provider    string
	ID          string
	CWD         string
	Title       string
	TurnState   string
	LastEventAt int64
	ParentID    string
	Subagent    bool
	AgentName   string
	Model       string
	Effort      string
}

// bindTmuxNativeStates 用唯一写锁绑定 Codex。包装在 tmux 里的 provider 进程
// 父链是 tmux server，不会出现在原生进程探测里；不绑定的话 hook/最近会话
// 投影会再补一行同项目同 provider 的记录。
//
// 其他 provider 不再按「同项目最新 hook」猜测：同一目录常有多个 pane，
// 按时间配对会把会话 id、标题和状态互相错配。它们改用注册表里的启动令牌
// 回写（hook 带着 pane 自己的令牌）或 harness 自己记录的 tmux 地址。
func bindTmuxNativeStates(onBind func(persistent.SessionRow), rows []persistent.SessionRow, paneLocks codexPaneSnapshot) {
	if len(rows) == 0 {
		return
	}
	changed := make(map[int]bool)
	owner := make(map[string]int, len(paneLocks.bound))
	for pane, id := range paneLocks.bound {
		owner[id] = pane
	}
	// Codex tmux 行的 thread 归属以 pane 实际持有的写锁为准。注册表里的
	// native_id 可能是首次绑定时的猜测，TUI 里 /resume 或 /new 换了 thread
	// 后不会自动更新；继续沿用会把活会话显示成已结束，恢复时撞上写锁。
	for index := range rows {
		row := &rows[index]
		if !strings.EqualFold(strings.TrimSpace(row.Provider), "codex") ||
			strings.TrimSpace(row.Socket) == "" || row.PanePID <= 0 {
			continue
		}
		previous := strings.TrimSpace(row.NativeID)
		other := owner[previous]
		// A thread this pane's own provider process reported through its launch
		// token is the last turn that process ran. Several open writer locks
		// (after /resume or /new) do not make that report wrong, so such an id
		// is kept while the ambiguity is only among this pane's own threads.
		// Ids owned by another pane or by a shared chat backend are rejected.
		ownThread := row.NativeIDHook && paneLocks.held[row.PanePID][previous]
		ambiguousLock := paneLocks.ambiguous[row.PanePID] && !ownThread
		if ambiguousLock || (paneLocks.unassigned[previous] && !ownThread) || (other != 0 && other != row.PanePID) {
			// A pre-pooling registry/cache entry can point to the other TUI.
			// Keep this pane's name and screen, not another session's transcript.
			row.NativeID, row.Label = "", ""
		}
		if id := paneLocks.bound[row.PanePID]; id != "" && strings.TrimSpace(row.NativeID) != id {
			row.NativeID, row.Label = id, ""
			changed[index] = true
		}
	}
	if onBind != nil {
		for index, row := range rows {
			if changed[index] {
				onBind(row)
			}
		}
	}
}

// applyBoundNativeTitles 用 Provider 会话库给已绑定原生 id 的 tmux 行补真实
// 标题；tmux pane title 往往只是 hostname，不能当作会话名。
func (inv *nativeInventory) applyBoundNativeTitles(ctx context.Context, rows []persistent.SessionRow) {
	byProvider := make(map[string]bool)
	for _, row := range rows {
		if strings.TrimSpace(row.Socket) != "" && strings.TrimSpace(row.NativeID) != "" {
			byProvider[strings.ToLower(strings.TrimSpace(row.Provider))] = true
		}
	}
	for providerID := range byProvider {
		index := inv.candidatesFor(ctx, providerID)
		for rowIndex := range rows {
			row := &rows[rowIndex]
			if !strings.EqualFold(strings.TrimSpace(row.Provider), providerID) || strings.TrimSpace(row.Socket) == "" || strings.TrimSpace(row.NativeID) == "" {
				continue
			}
			for _, candidates := range index {
				for _, candidate := range candidates {
					if strings.TrimSpace(candidate.ID) != strings.TrimSpace(row.NativeID) {
						continue
					}
					if title := UsableTitle(candidate.Title); title != "" {
						row.Label = title
					}
					if model := strings.TrimSpace(candidate.Model); model != "" {
						row.Model = model
					}
					if effort := strings.TrimSpace(candidate.Effort); effort != "" {
						row.Effort = effort
					}
				}
			}
		}
	}
}

// appendNativeProviderRows 把存活的 Provider 原生会话补进 ss 行集。只在
// 已有行没有同一 NativeID 时追加，避免和 Codex 锁投影或 tmux 行重复。
func (inv *nativeInventory) appendNativeProviderRows(ctx context.Context, snapshot nativeProcessSnapshot, rows *[]persistent.SessionRow) {
	if ctx.Err() != nil {
		return
	}
	states, processes := inv.states, snapshot.processes
	if len(processes) == 0 && (snapshot.available || len(states) == 0) {
		return
	}
	now := time.Now()
	known := nativeRowIndex(*rows)
	stateGroups := groupNativeStates(states)
	processGroups := groupNativeProcesses(processes)
	appended := make([]persistent.SessionRow, 0, len(processGroups))
	for key, group := range processGroups {
		providerID, cwd := splitNativeGroupKey(key)
		candidates := inv.candidatesFor(ctx, providerID)[cwd]
		statesForGroup := stateGroups[key]
		if codebuddyfamilystorage.IsFamilyProvider(providerID) {
			statesForGroup = mergeCodeBuddyFamilyStates(providerID, cwd, stateGroups)
		}
		selected := selectNativeSessions(providerID, cwd, len(group), statesForGroup, candidates, known, inv.accountSlots(providerID, group))
		if len(selected) == 0 {
			continue
		}
		accountRef, accountID := sharedNativeAccount(group)
		for _, session := range selected {
			row := nativeSessionRow(session)
			row.AccountRef = accountRef
			row.AccountID = accountID
			appended = append(appended, row)
			known[sessionDedupKey(row.Provider, row.NativeID)] = true
		}
	}

	// 进程表不可用（Windows / 受限环境）时退回 hook 运行态：只收最近 10 分钟
	// 仍在 working/waiting 的会话，避免把崩溃残留的旧 working 状态当活跃。
	if !snapshot.available {
		for _, state := range states {
			if !isNativeTurnActive(state.TurnState) || state.LastEventAt <= 0 {
				continue
			}
			if now.UnixMilli()-state.LastEventAt > nativeSessionActiveWindow.Milliseconds() {
				continue
			}
			if known[sessionDedupKey(state.Provider, state.ID)] {
				continue
			}
			candidates := inv.candidatesFor(ctx, state.Provider)[state.CWD]
			selected := selectNativeSessions(state.Provider, state.CWD, 1, []nativeStateSession{state}, candidates, known, nil)
			if len(selected) == 0 {
				continue
			}
			resolvedProv := inv.resolveRecentProvider(state.Provider, selected[0].ID)
			row := nativeSessionRow(selected[0])
			row.Provider = resolvedProv
			row.Name = nativeSessionName(resolvedProv, row.NativeID)
			appended = append(appended, row)
			known[sessionDedupKey(row.Provider, row.NativeID)] = true
		}
	}

	if len(appended) == 0 {
		return
	}
	*rows = append(*rows, appended...)
}

func nativeSessionRow(session nativeSelectedSession) persistent.SessionRow {
	activity := session.LastEventAt
	fallback := ""
	if strings.TrimSpace(session.CWD) != "" {
		fallback = filepath.Base(session.CWD)
	}
	title := UsableTitle(session.Title)
	if title != "" {
		title = CleanTitle(title, fallback)
	}
	if title == "" {
		title = fallback
	}
	return persistent.SessionRow{
		Provider:         session.Provider,
		Origin:           persistent.SessionOriginAIHNative,
		RuntimeScope:     "native",
		Name:             nativeSessionName(session.Provider, session.ID),
		Path:             session.CWD,
		StartPath:        session.CWD,
		Label:            title,
		NativeID:         session.ID,
		Model:            strings.TrimSpace(session.Model),
		Effort:           strings.TrimSpace(session.Effort),
		ParentID:         session.ParentID,
		Subagent:         session.Subagent,
		AgentName:        session.AgentName,
		TurnState:        session.TurnState,
		Live:             true,
		NativeOnly:       true,
		CreatedAtMS:      activity,
		LastActivityAtMS: activity,
		LastActiveAtMS:   activity,
	}
}

// sharedNativeAccount 只在整组进程账号一致时返回账号身份。混合账号时
// 不能把第一个进程的账号安到所有会话上，宁可留空等详情页展示。
func sharedNativeAccount(processes []nativeCLIProcess) (string, string) {
	if len(processes) == 0 {
		return "", ""
	}
	ref, id := processes[0].AccountRef, processes[0].AccountID
	for _, process := range processes[1:] {
		if process.AccountRef != ref || process.AccountID != id {
			return "", ""
		}
	}
	return ref, id
}

// A recent hook may belong to a process that just exited. Account owners are
// stronger evidence than recency or a shared cwd. Each confirmed process can
// account for at most one session from its owner, including in mixed groups.
func (inv *nativeInventory) accountSlots(provider string, group []nativeCLIProcess) func(string) bool {
	if len(inv.owners) == 0 {
		return nil
	}
	if !codebuddyfamilystorage.IsFamilyProvider(provider) && len(inv.owners[provider]) == 0 {
		return nil
	}
	slots := make(map[string]int)
	for _, proc := range group {
		if proc.AccountRef == "" && proc.AccountID != "" {
			// A numeric alias without its resolved ref isn't an anonymous
			// account. A hook owned by another ref cannot claim this slot.
			continue
		}
		slots[proc.AccountRef]++
	}
	return func(id string) bool {
		ref := inv.ownerForRow(provider, id)
		if ref == "" {
			return true // No ownership evidence; the overall process limit still applies.
		}
		if slots[ref] == 0 {
			ref = "" // An unlabelled process is possible, never a conflicting one.
		}
		if slots[ref] == 0 {
			return false
		}
		slots[ref]--
		return true
	}
}

func nativeSessionName(providerID, sessionID string) string {
	short := strings.TrimSpace(sessionID)
	if len(short) > 8 {
		short = short[:8]
	}
	if short == "" {
		return providerID
	}
	return providerID + "-" + short
}

func nativeRowKey(providerID, sessionID string) string {
	return strings.ToLower(strings.TrimSpace(providerID)) + "\x00" + strings.TrimSpace(sessionID)
}

func sessionDedupKey(providerID, sessionID string) string {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return "\x00"
	}
	if codebuddyfamilystorage.IsFamilyProvider(providerID) {
		return "codebuddy-family\x00" + id
	}
	return nativeRowKey(providerID, id)
}

func codeBuddyFamilyPriority(providerID string) int {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "codebuddycn":
		return 0
	case "workbuddycn":
		return 1
	case "workbuddy":
		return 2
	case "codebuddy":
		return 3
	default:
		return 4
	}
}

func betterCodeBuddyOwner(candidateProv string, candidate sessionownership.Record, bestProv string, best sessionownership.Record) bool {
	if best.AccountRef == "" {
		return candidate.AccountRef != ""
	}
	candPrio := codeBuddyFamilyPriority(candidateProv)
	bestPrio := codeBuddyFamilyPriority(bestProv)
	if candidate.AccountRef == best.AccountRef {
		if candPrio != bestPrio {
			return candPrio < bestPrio
		}
		return candidate.UpdatedAt > best.UpdatedAt
	}
	if candidate.UpdatedAt != best.UpdatedAt {
		return candidate.UpdatedAt > best.UpdatedAt
	}
	return candPrio < bestPrio
}

func (inv *nativeInventory) bestCodeBuddyOwner(sessionID string) (string, string, bool) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return "", "", false
	}
	family := []string{"codebuddycn", "workbuddycn", "workbuddy", "codebuddy"}
	if len(inv.ownerRecords) > 0 {
		var bestProv string
		var best sessionownership.Record
		for _, candidateProv := range family {
			record, ok := inv.ownerRecords[candidateProv][id]
			if !ok || record.AccountRef == "" {
				continue
			}
			if betterCodeBuddyOwner(candidateProv, record, bestProv, best) {
				bestProv, best = candidateProv, record
			}
		}
		if best.AccountRef != "" {
			return bestProv, best.AccountRef, true
		}
		return "", "", false
	}
	for _, candidateProv := range family {
		if ref := inv.owners[candidateProv][id]; ref != "" {
			return candidateProv, ref, true
		}
	}
	return "", "", false
}

func (inv *nativeInventory) resolveRecentProvider(providerID, sessionID string) string {
	provider := strings.ToLower(strings.TrimSpace(providerID))
	id := strings.TrimSpace(sessionID)
	if id == "" || !codebuddyfamilystorage.IsFamilyProvider(provider) {
		return provider
	}
	if ownerProv, _, ok := inv.bestCodeBuddyOwner(id); ok {
		return ownerProv
	}
	for _, entry := range inv.cache {
		if entry.Origin == "" || strings.EqualFold(entry.Origin, persistent.SessionOriginExternalCodex) {
			continue
		}
		if strings.TrimSpace(entry.AgentSessionID) != id {
			continue
		}
		cachedProv := strings.ToLower(strings.TrimSpace(entry.Provider))
		if cachedProv == "codebuddycn" || cachedProv == "workbuddycn" || cachedProv == "workbuddy" {
			return cachedProv
		}
	}
	return provider
}

func (inv *nativeInventory) ownerForRow(providerID, sessionID string) string {
	provider := strings.ToLower(strings.TrimSpace(providerID))
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return ""
	}
	if !codebuddyfamilystorage.IsFamilyProvider(provider) {
		return inv.owners[provider][id]
	}
	if _, ref, ok := inv.bestCodeBuddyOwner(id); ok {
		return ref
	}
	return ""
}

func mergeCodeBuddyFamilyStates(providerID, cwd string, stateGroups map[string][]nativeStateSession) []nativeStateSession {
	bestByID := make(map[string]nativeStateSession)
	for _, fam := range []string{"codebuddycn", "workbuddycn", "workbuddy", "codebuddy"} {
		for _, state := range stateGroups[fam+"\x00"+cwd] {
			id := strings.TrimSpace(state.ID)
			if id == "" {
				continue
			}
			prev, found := bestByID[id]
			if !found || state.LastEventAt > prev.LastEventAt ||
				(state.LastEventAt == prev.LastEventAt && strings.EqualFold(state.Provider, providerID)) {
				bestByID[id] = state
			}
		}
	}
	merged := make([]nativeStateSession, 0, len(bestByID))
	for _, state := range bestByID {
		merged = append(merged, state)
	}
	sort.SliceStable(merged, func(left, right int) bool {
		return merged[left].LastEventAt > merged[right].LastEventAt
	})
	return merged
}

func nativeRowIndex(rows []persistent.SessionRow) map[string]bool {
	known := make(map[string]bool, len(rows))
	for _, row := range rows {
		if id := strings.TrimSpace(row.NativeID); id != "" {
			known[sessionDedupKey(row.Provider, id)] = true
		}
	}
	return known
}

func groupNativeProcesses(processes []nativeCLIProcess) map[string][]nativeCLIProcess {
	groups := make(map[string][]nativeCLIProcess, len(processes))
	seen := make(map[int]bool, len(processes))
	for _, process := range processes {
		if process.PID <= 0 || seen[process.PID] {
			continue
		}
		cwd := NormalizeProjectPath(process.CWD)
		providerID := strings.ToLower(strings.TrimSpace(process.Provider))
		if cwd == "" || providerID == "" {
			continue
		}
		seen[process.PID] = true
		process.CWD = cwd
		process.Provider = providerID
		key := providerID + "\x00" + cwd
		groups[key] = append(groups[key], process)
	}
	for key := range groups {
		sort.SliceStable(groups[key], func(left, right int) bool {
			return groups[key][left].PID < groups[key][right].PID
		})
	}
	return groups
}

func splitNativeGroupKey(key string) (string, string) {
	providerID, cwd, _ := strings.Cut(key, "\x00")
	return providerID, cwd
}

func groupNativeStates(states []nativeStateSession) map[string][]nativeStateSession {
	groups := make(map[string][]nativeStateSession, len(states))
	for _, state := range states {
		cwd := NormalizeProjectPath(state.CWD)
		providerID := strings.ToLower(strings.TrimSpace(state.Provider))
		if cwd == "" || providerID == "" || strings.TrimSpace(state.ID) == "" {
			continue
		}
		state.CWD = cwd
		state.Provider = providerID
		key := providerID + "\x00" + cwd
		groups[key] = append(groups[key], state)
	}
	for key := range groups {
		sort.SliceStable(groups[key], func(left, right int) bool {
			return groups[key][left].LastEventAt > groups[key][right].LastEventAt
		})
	}
	return groups
}

// selectNativeSessions 按活跃度取前 limit 个会话：hook 状态优先（精确 id），
// 不够时用该目录最新原生会话补齐。已知 NativeID 不重复追加。
func selectNativeSessions(
	providerID, cwd string,
	limit int,
	states []nativeStateSession,
	candidates []resolvedCandidate,
	known map[string]bool,
	claim func(string) bool,
) []nativeSelectedSession {
	if limit <= 0 {
		return nil
	}
	byID := make(map[string]resolvedCandidate, len(candidates))
	for _, candidate := range candidates {
		if id := strings.TrimSpace(candidate.ID); id != "" {
			byID[id] = candidate
		}
	}
	selected := make([]nativeSelectedSession, 0, limit)
	used := make(map[string]bool, limit)
	// 已有 tmux/Codex 锁行也算占用了该目录的活跃会话槽位：不能因为
	// 最新会话已经展示过，就退回补一个更旧的历史会话。
	represented := 0
	for _, state := range states {
		if len(selected)+represented >= limit {
			break
		}
		id := strings.TrimSpace(state.ID)
		if id == "" || used[id] || (claim != nil && !claim(id)) {
			continue
		}
		if known[sessionDedupKey(providerID, id)] {
			represented++
			used[id] = true
			continue
		}
		candidate, hasCandidate := byID[id]
		title := ""
		activity := state.LastEventAt
		if hasCandidate {
			title = candidate.Title
			if candidate.UpdatedAtMS > activity {
				activity = candidate.UpdatedAtMS
			}
		}
		selected = append(selected, nativeSelectedSession{
			Provider: providerID, ID: id, CWD: cwd, Title: title, TurnState: state.TurnState, LastEventAt: activity,
			ParentID: candidate.ParentID, Subagent: candidate.Subagent, AgentName: candidate.AgentName,
			Model: candidate.Model, Effort: candidate.Effort,
		})
		used[id] = true
	}
	for _, candidate := range candidates {
		if len(selected)+represented >= limit {
			break
		}
		id := strings.TrimSpace(candidate.ID)
		if id == "" || used[id] || known[sessionDedupKey(providerID, id)] || (claim != nil && !claim(id)) {
			continue
		}
		selected = append(selected, nativeSelectedSession{
			Provider: providerID, ID: id, CWD: cwd, Title: candidate.Title, LastEventAt: candidate.UpdatedAtMS,
			ParentID: candidate.ParentID, Subagent: candidate.Subagent, AgentName: candidate.AgentName,
			Model: candidate.Model, Effort: candidate.Effort,
		})
		used[id] = true
	}
	return selected
}

func readNativeStateSessions(ctx context.Context, aiHomeDir string) []nativeStateSession {
	dir := filepath.Join(filepath.Clean(aiHomeDir), "run", "provider-session-state")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	// Each file is independent, but the directory order breaks ties between
	// hook records with identical timestamps. Compact only after joining.
	sessions := make([]nativeStateSession, len(entries))
	forRows(ctx, len(entries), func(index int) {
		entry := entries[index]
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			return
		}
		raw, readErr := regularnativefile.ReadLimited(filepath.Join(dir, entry.Name()), 1<<20)
		if readErr != nil {
			return
		}
		// Do not decode unrelated question, route and statusline payloads.
		var state struct {
			Version       int                          `json:"version"`
			Session       sessionevents.StateSession   `json:"session"`
			LastEventAt   int64                        `json:"lastEventAt"`
			TurnState     string                       `json:"turnState"`
			TurnStartedAt int64                        `json:"turnStartedAt"`
			LastEvent     *sessionevents.LastEventInfo `json:"lastEvent"`
		}
		if json.Unmarshal(raw, &state) != nil || state.Version != sessionevents.StateVersion {
			return
		}
		providerID := strings.ToLower(strings.TrimSpace(state.Session.Provider))
		sessionID := strings.TrimSpace(state.Session.SessionID)
		if providerID == "" || sessionID == "" || strings.EqualFold(state.TurnState, "closed") {
			return
		}
		turnState := state.TurnState
		if sessionevents.IsNonTurnIdleSnapshot(turnState, state.LastEvent) {
			// Keep the record for managedIDs ownership checks, but do not let a
			// compact/session-updated snapshot overwrite an active working turn.
			turnState = ""
		}
		boundary := sessionevents.SessionState{
			LastEventAt:   state.LastEventAt,
			TurnStartedAt: state.TurnStartedAt,
			LastEvent:     state.LastEvent,
		}.TurnBoundaryAt()
		sessions[index] = nativeStateSession{
			Provider:       providerID,
			ID:             sessionID,
			CWD:            strings.TrimSpace(state.Session.ProjectPath),
			LastEventAt:    state.LastEventAt,
			TurnState:      turnState,
			TurnBoundaryAt: boundary,
		}
	})
	if ctx.Err() != nil {
		return nil
	}
	return slices.DeleteFunc(sessions, func(s nativeStateSession) bool { return s.ID == "" })
}

// applyNativeTurnStates 用 Provider hook 的最新状态覆盖 rows 的轮次状态。
// tmux 行和 Codex 写锁行本身没有轮次信息，统一在这里补，避免每个投影
// 各自维护一份状态映射。
func (inv *nativeInventory) applyNativeTurnStates(rows []persistent.SessionRow) {
	states := inv.states
	if len(states) == 0 && len(inv.owners) == 0 {
		return
	}
	// 同一会话会留下多条历史状态文件（completed 旧文件 + working 新文件）。
	// 只认 LastEventAt 最新的一条，不能按目录遍历顺序覆盖。
	latestByKey := make(map[string]nativeStateSession, len(states))
	latestByFamily := make(map[string]nativeStateSession)
	for _, state := range states {
		key := nativeRowKey(state.Provider, state.ID)
		if key == "\x00" || strings.TrimSpace(state.TurnState) == "" {
			continue
		}
		if previous, found := latestByKey[key]; !found || state.LastEventAt >= previous.LastEventAt {
			latestByKey[key] = state
		}
		if codebuddyfamilystorage.IsFamilyProvider(state.Provider) {
			famKey := sessionDedupKey(state.Provider, state.ID)
			if previous, found := latestByFamily[famKey]; !found || state.LastEventAt >= previous.LastEventAt {
				latestByFamily[famKey] = state
			}
		}
	}
	for index := range rows {
		id := strings.TrimSpace(rows[index].NativeID)
		if id == "" {
			continue
		}
		prov := strings.ToLower(strings.TrimSpace(rows[index].Provider))
		state, found := latestByKey[nativeRowKey(prov, id)]
		if codebuddyfamilystorage.IsFamilyProvider(prov) {
			if famState, famFound := latestByFamily[sessionDedupKey(prov, id)]; famFound && (!found || famState.LastEventAt > state.LastEventAt) {
				state, found = famState, true
			}
		}
		if found && !(rows[index].Origin == persistent.SessionOriginAIHEnded && isNativeTurnActive(state.TurnState)) {
			if strings.EqualFold(state.TurnState, "working") && strings.EqualFold(prov, "codex") {
				readCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
				activity := sessionread.ReadActivity(readCtx, sessionread.Options{
					AIHomeDir:   inv.home,
					HostHomeDir: inv.hostHome,
					AccountRef:  rows[index].AccountRef,
				}, prov, id, "")
				cancel()
				next, _ := sessionread.TerminalTurnState(state.TurnState, state.TurnBoundaryAt, activity)
				if next == state.TurnState {
					lastEventAt := state.LastEventAt
					next = sessionread.ReconcileStaleWorking(state.TurnState, lastEventAt, activity, time.Now())
				}
				if next != state.TurnState {
					state.TurnState = next
				}
			}
			rows[index].TurnState = state.TurnState
		}
		if !rows[index].Gateway && strings.TrimSpace(rows[index].AccountRef) == "" {
			if ref := inv.ownerForRow(prov, id); ref != "" {
				rows[index].AccountRef = ref
			}
		}
	}
}

const (
	recentNativeSessionTTL  = 24 * time.Hour
	maxRecentNativeIdleRows = 12
)

func IsManagedRecentNativeSession(providerID, id string, managed map[string]bool) bool {
	providerID = strings.ToLower(strings.TrimSpace(providerID))
	id = strings.TrimSpace(id)
	return providerID != "" && id != "" && managed[providerID+"\x00"+id]
}

// ManagedNativeIDs is the standalone ownership lookup outside a full inventory.
func ManagedNativeIDs(aiHomeDir string, rows []persistent.SessionRow) map[string]bool {
	inv := nativeInventory{
		states: readNativeStateSessions(context.Background(), aiHomeDir),
		owners: sessionownership.LoadAll(aiHomeDir),
		cache:  persistent.ReadSessionCache(aiHomeDir, time.Now()),
	}
	return inv.managedIDs(rows)
}

func (inv *nativeInventory) managedIDs(rows []persistent.SessionRow) map[string]bool {
	managed := make(map[string]bool)
	for _, state := range inv.states {
		managed[strings.ToLower(strings.TrimSpace(state.Provider))+"\x00"+strings.TrimSpace(state.ID)] = true
	}
	for _, row := range rows {
		providerID := strings.ToLower(strings.TrimSpace(row.Provider))
		if id := strings.TrimSpace(row.NativeID); providerID != "" && id != "" {
			managed[providerID+"\x00"+id] = true
		}
	}
	for _, entry := range inv.cache {
		if entry.Origin == "" || strings.EqualFold(entry.Origin, persistent.SessionOriginExternalCodex) {
			continue
		}
		providerID := strings.ToLower(strings.TrimSpace(entry.Provider))
		if id := strings.TrimSpace(entry.AgentSessionID); providerID != "" && id != "" {
			managed[providerID+"\x00"+id] = true
		}
	}
	for providerID, owners := range inv.owners {
		for id := range owners {
			managed[strings.ToLower(strings.TrimSpace(providerID))+"\x00"+strings.TrimSpace(id)] = true
		}
	}
	return managed
}

// appendRecentNativeSessionRows 把最近 24 小时出现过、但当前没有进程的
// Provider 原生会话补成空闲行。旧 tmux 会话在进程结束后会一直留在列表里
// 直到回收；原生启动没有 pane，如果不补这一层，关掉终端后会话就从 ss 消失。
//
// 只补有 hook 运行记录（或已有活跃行）的 Provider，避免为了列历史去扫描
// 所有 Provider 的会话库；结果再按最近活动截断，防止把几百条历史灌进选择器。
func (inv *nativeInventory) appendRecentNativeSessionRows(ctx context.Context, rows *[]persistent.SessionRow, allProjects bool) {
	states := inv.states
	cutoff := time.Now().Add(-recentNativeSessionTTL).UnixMilli()
	providers := make(map[string]bool)
	for _, row := range *rows {
		if providerID := strings.ToLower(strings.TrimSpace(row.Provider)); providerID != "" {
			providers[providerID] = true
		}
	}
	for _, state := range states {
		if state.LastEventAt >= cutoff {
			providers[strings.ToLower(strings.TrimSpace(state.Provider))] = true
		}
	}
	if len(providers) == 0 {
		return
	}
	providerList := make([]string, 0, len(providers))
	for providerID := range providers {
		if providerID != "" {
			providerList = append(providerList, providerID)
		}
	}
	sort.Slice(providerList, func(left, right int) bool {
		lp, rp := codeBuddyFamilyPriority(providerList[left]), codeBuddyFamilyPriority(providerList[right])
		if lp != rp {
			return lp < rp
		}
		return providerList[left] < providerList[right]
	})
	cwd, _ := os.Getwd()
	known := nativeRowIndex(*rows)
	managed := inv.managedIDs(*rows)
	candidates := make([]persistent.SessionRow, 0, maxRecentNativeIdleRows)
	for _, providerID := range providerList {
		index := inv.candidatesFor(ctx, providerID)
		for projectPath, sessions := range index {
			if !allProjects && !sessionproject.MatchesCwd(projectPath, cwd) {
				continue
			}
			if isTransientProjectPath(projectPath) {
				continue
			}
			for _, session := range sessions {
				id := strings.TrimSpace(session.ID)
				if id == "" || session.UpdatedAtMS < cutoff || known[sessionDedupKey(providerID, id)] {
					continue
				}
				if !IsManagedRecentNativeSession(providerID, id, managed) {
					// 没有任何 AIH hook/cache/registry/ownership 记录的是外部会话；
					// 对 Claude/CodeBuddy 等无硬锁 provider 尤其不能补进 ss。
					continue
				}
				resolvedProvider := inv.resolveRecentProvider(providerID, id)
				known[sessionDedupKey(resolvedProvider, id)] = true
				candidates = append(candidates, persistent.SessionRow{
					Provider:         resolvedProvider,
					Origin:           persistent.SessionOriginAIHEnded,
					RuntimeScope:     "native",
					Name:             nativeSessionName(resolvedProvider, id),
					Path:             projectPath,
					StartPath:        projectPath,
					Label:            compactSessionTitle(session.Title),
					NativeID:         id,
					Model:            strings.TrimSpace(session.Model),
					Effort:           strings.TrimSpace(session.Effort),
					ParentID:         session.ParentID,
					Subagent:         session.Subagent,
					AgentName:        session.AgentName,
					TurnState:        "idle",
					Live:             false,
					NativeOnly:       true,
					CreatedAtMS:      session.UpdatedAtMS,
					LastActivityAtMS: session.UpdatedAtMS,
					LastActiveAtMS:   session.UpdatedAtMS,
				})
			}
		}
	}
	if len(candidates) == 0 {
		return
	}
	sort.SliceStable(candidates, func(left, right int) bool {
		return candidates[left].LastActivityAtMS > candidates[right].LastActivityAtMS
	})
	if len(candidates) > maxRecentNativeIdleRows {
		candidates = candidates[:maxRecentNativeIdleRows]
	}
	*rows = append(*rows, candidates...)
}

// isTransientProjectPath 排除临时目录/测试产物里的会话：这些是验证
// 脚本留下的，不属于用户工作现场，不能因为"更全"就灌进选择器。
func isTransientProjectPath(path string) bool {
	text := strings.ToLower(filepath.ToSlash(filepath.Clean(strings.TrimSpace(path))))
	for _, prefix := range []string{
		"/tmp/", "/private/tmp/", "/var/folders/", "/private/var/folders/",
	} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return strings.Contains(text, "/.test-artifacts/")
}

func isNativeTurnActive(turnState string) bool {
	switch strings.ToLower(strings.TrimSpace(turnState)) {
	case "working", "waiting":
		return true
	default:
		return false
	}
}

// candidatesFor indexes a provider's metadata once for titles, running rows
// and recent history. Codex uses the same state DB rows as the lock projection.
func (inv *nativeInventory) candidatesFor(ctx context.Context, providerID string) map[string][]resolvedCandidate {
	if cached, ok := inv.candidates[providerID]; ok {
		return cached
	}
	byPath := make(map[string][]resolvedCandidate)
	if strings.EqualFold(providerID, "codex") {
		for _, session := range inv.codex {
			if session.Exec || inv.unassigned[strings.TrimSpace(session.ID)] {
				continue
			}
			key := NormalizeProjectPath(session.CWD)
			if key == "" {
				continue
			}
			byPath[key] = append(byPath[key], resolvedCandidate{
				ID: session.ID, Title: session.Title, UpdatedAtMS: session.UpdatedAtMS,
				ParentID: session.ParentID, Subagent: session.Subagent, AgentName: session.AgentName,
				Model: session.Model, Effort: session.ReasoningEffort,
			})
		}
	} else {
		byPath = sessionCandidates(ctx, providerID, inv.home, inv.hostHome)
	}
	for key := range byPath {
		sort.SliceStable(byPath[key], func(left, right int) bool {
			return byPath[key][left].UpdatedAtMS > byPath[key][right].UpdatedAtMS
		})
	}
	inv.candidates[providerID] = byPath
	return byPath
}

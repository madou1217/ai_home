package main

import (
	"context"
	"fmt"
	"github.com/rivo/uniseg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// pickerAction 是选择器按键解析后的动作。
type pickerAction int

const (
	pickerNone pickerAction = iota
	pickerQuit
	pickerAttach
	pickerCopyID
	pickerCopyCommand
	pickerClose
	pickerCloseIdle
	pickerToggleExpand
)

// pickerState 是选择器的纯状态：选中项、详情开关与提示行。
// 交互循环只负责读键、恢复终端与执行动作，渲染/移动都可以单测。
type pickerState struct {
	scrollOffset int
	manualScroll bool
	hits         []ssHit
	navHits      []ofNavDockHit
	finder       *ofFinderModel
	jumpReq      *ofNavRequest
	bodyRows     map[int]int
	pageSize     int
	rows         []persistent.SessionRow
	selected     int
	detail       bool
	toast        string
	// animationFrame 驱动运行中 Braille 转圈。
	animationFrame int
	activeProject  string
	// dismissed 记录本次 picker 里 x/X 移除的已结束会话，防止并发刷新
	// 在关闭动作之后又把同一行带回来。
	dismissed map[string]bool
	// loading 表示首帧来自空缓存、完整采集仍在后台跑。
	loading bool
	// expanded 记录主会话是否展开 subagent 子行；默认全部折叠。
	expanded map[string]bool
	// confirm 记录已武装、等待二次按键确认的 x/X 关闭动作；提示固定在顶部操作行。
	confirm *pickerConfirm
	// filtering 表示即时过滤输入框激活中；filterQuery 非空时列表只显示匹配行。
	filtering   bool
	filterQuery string
	// help 表示 ? 键打开的键位速查面板（模态展示，Esc/? 关闭）。
	help   bool
	labels map[string]string
	// usageFacts 缓存本地已有的账号额度余量快照（仅主循环读写，无数据则不渲染）。
	usageFacts map[string]pickerUsageFact
	// tabCandidates 非 nil 且 tabIndex >= 0 表示正处于连续 Tab 循环中，其它按键即重置。
	tabCandidates []string
	tabIndex      int
}

func newPickerState(rows []persistent.SessionRow) *pickerState {
	state := &pickerState{rows: rows, loading: len(rows) == 0, expanded: make(map[string]bool)}
	state.syncActiveProject()
	return state
}

func (state *pickerState) syncActiveProject() {
	row := state.current()
	if row == nil {
		state.activeProject = ""
		return
	}
	state.activeProject = sessionProjectPath(*row)
}

func (state *pickerState) move(delta int) {
	visible := state.visibleRows()
	if len(visible) == 0 {
		state.selected = 0
		return
	}
	next := state.selected + delta
	if next < 0 {
		next = 0
	}
	if next >= len(visible) {
		next = len(visible) - 1
	}
	state.selected = next
	state.syncActiveProject()
}

// jumpToProject 跳到当前可见列表中第 n 个不同项目分组的首行（1..9，按屏幕视觉顺序计数）。
func (state *pickerState) jumpToProject(n int) bool {
	if n < 1 || n > 9 {
		return false
	}
	visible := state.visibleRows()
	seen := make(map[string]bool)
	firstIndices := make([]int, 0, 9)
	for i, row := range visible {
		proj := sessionProjectPath(row)
		if !seen[proj] {
			seen[proj] = true
			firstIndices = append(firstIndices, i)
		}
	}
	if n > len(firstIndices) {
		return false
	}
	state.selected = firstIndices[n-1]
	state.syncActiveProject()
	return true
}

func (state *pickerState) current() *persistent.SessionRow {
	visible := state.visibleRows()
	if state.selected < 0 || state.selected >= len(visible) {
		return nil
	}
	return &visible[state.selected]
}

// visibleRows 返回当前过滤条件下的可见行（无过滤时等同完整主/子行集合）。
// 每个空格分词支持大小写不敏感的子序列模糊匹配（连续子串天然是其子集），
// 但要求每个词都能在「同一字段」里匹配到，避免跨字段首尾拼出假命中。
func (state *pickerState) visibleRows() []persistent.SessionRow {
	base := orderRowsByAttention(state.baseVisibleRows())
	words := strings.Fields(strings.ToLower(state.filterQuery))
	if len(words) == 0 {
		return base
	}
	filtered := make([]persistent.SessionRow, 0, len(base))
	for _, row := range base {
		substrFields, fuzzyFields := pickerSearchFields(row, state.labels)
		matched := true
		for _, word := range words {
			wordHit := false
			// 连续子串允许命中所有字段（完整路径、会话 ID、最新消息等长文本）；
			// 非连续子序列模糊匹配只限短标识字段，避免随机目录哈希/UUID 被字母乱撞误命中。
			for _, field := range substrFields {
				if field != "" && strings.Contains(field, word) {
					wordHit = true
					break
				}
			}
			if !wordHit {
				for _, field := range fuzzyFields {
					if field == "" {
						continue
					}
					if _, ok := fuzzySubsequencePositions(field, word); ok {
						wordHit = true
						break
					}
				}
			}
			if !wordHit {
				matched = false
				break
			}
		}
		if matched {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func pickerSearchFields(row persistent.SessionRow, labels map[string]string) (substrFields []string, fuzzyFields []string) {
	project := sessionProjectPath(row)
	projectBase := ""
	if strings.TrimSpace(project) != "" && project != "." {
		projectBase = filepath.Base(project)
	}
	lower := func(s string) string { return strings.ToLower(s) }
	substrFields = []string{
		lower(project),
		lower(pickerLatestMessage(row)),
		lower(row.NativeID),
		lower(sessionOriginLabel(row)),
	}
	fuzzyFields = []string{
		lower(globalSessionTitle(row)),
		lower(row.Name),
		lower(row.Label),
		lower(row.Provider),
		lower(globalSessionAccount(row, labels)),
		lower(projectBase),
	}
	return substrFields, fuzzyFields
}

// fuzzySubsequencePositions 在 text（需已小写）里按顺序找出 word（已小写）所有 rune 的位置。
// 贪心从左到右匹配；相邻命中优先自然由最短指针推进保证，返回位置相对于 text 的 rune 下标。
func fuzzySubsequencePositions(text, word string) ([]int, bool) {
	if word == "" {
		return nil, true
	}
	if byteIdx := strings.Index(text, word); byteIdx >= 0 {
		// 快路径：连续子串直接命中；起始位置换算成 rune 下标（中文等多字节字符不会按字节错位）。
		startRune := utf8.RuneCountInString(text[:byteIdx])
		count := utf8.RuneCountInString(word)
		pos := make([]int, count)
		for i := 0; i < count; i++ {
			pos[i] = startRune + i
		}
		return pos, true
	}
	textRunes := []rune(text)
	wordRunes := []rune(word)
	positions := make([]int, 0, len(wordRunes))
	wi := 0
	for ti, r := range textRunes {
		if wi < len(wordRunes) && r == wordRunes[wi] {
			positions = append(positions, ti)
			wi++
			if wi == len(wordRunes) {
				return positions, true
			}
		}
	}
	return nil, false
}

// titleHighlightPositions 计算过滤词在当前可见标题（已截断纯文本）中的高亮 rune 集合。
func titleHighlightPositions(plainTitle, filterQuery string) map[int]bool {
	words := strings.Fields(strings.ToLower(filterQuery))
	if len(words) == 0 || plainTitle == "" {
		return nil
	}
	lowerTitle := strings.ToLower(plainTitle)
	var hits map[int]bool
	for _, word := range words {
		if positions, ok := fuzzySubsequencePositions(lowerTitle, word); ok {
			if hits == nil {
				hits = make(map[int]bool, len(positions))
			}
			for _, pos := range positions {
				hits[pos] = true
			}
		}
	}
	return hits
}

// highlightPickerTitle 在已截断、补齐列宽的纯文本标题上包裹 ANSI 颜色（绝不影响列宽）。
func highlightPickerTitle(plain string, hits map[int]bool, selected bool) string {
	if len(hits) == 0 {
		if selected {
			return "\x1b[1m" + plain + "\x1b[0m"
		}
		return plain
	}
	runes := []rune(plain)
	var b strings.Builder
	for i := 0; i < len(runes); {
		isHit := hits[i]
		j := i + 1
		for j < len(runes) && hits[j] == isHit {
			j++
		}
		if isHit {
			b.WriteString("\x1b[1;36m")
		} else if selected {
			// 0;1m 先复位前景色再加粗，避免非命中字符继承前一个命中段的青色。
			b.WriteString("\x1b[0;1m")
		} else {
			b.WriteString("\x1b[0m")
		}
		b.WriteString(string(runes[i:j]))
		i = j
	}
	b.WriteString("\x1b[0m")
	return b.String()
}

// filterEdit 更新过滤词并在新结果里按会话 key 保持原选中项，找不到才回落到首行。
func (state *pickerState) filterEdit(next string) {
	prevKey := ""
	if current := state.current(); current != nil {
		prevKey = sessionRowKey(*current)
	}
	state.filterQuery = next
	if prevKey != "" {
		for index, row := range state.visibleRows() {
			if sessionRowKey(row) == prevKey {
				state.selected = index
				state.syncActiveProject()
				return
			}
		}
	}
	state.selected = 0
	state.move(0)
}

func (state *pickerState) resetTabCycle() {
	state.tabCandidates = nil
	state.tabIndex = 0
}

// filterCompletionVocab 汇总当前会话里可用于 Tab 补全的词元（项目目录名/完整路径/账号/Provider），
// 过滤掉含空白字符的项；按出现频次降序、长度升序排序，常用项目优先补全。
func (state *pickerState) filterCompletionVocab() []string {
	counts := make(map[string]int)
	for _, row := range state.baseVisibleRows() {
		entries := []string{row.Provider, globalSessionAccount(row, state.labels)}
		project := strings.TrimSpace(sessionProjectPath(row))
		if project != "" && project != "/" && project != "." {
			entries = append(entries, project, filepath.Base(project))
		}
		for _, token := range entries {
			token = strings.TrimSpace(token)
			if token == "" || strings.ContainsAny(token, " \t\n\r") {
				continue
			}
			counts[token]++
		}
	}
	out := make([]string, 0, len(counts))
	for token := range counts {
		out = append(out, token)
	}
	sort.Slice(out, func(i, j int) bool {
		if counts[out[i]] != counts[out[j]] {
			return counts[out[i]] > counts[out[j]]
		}
		ri, rj := utf8.RuneCountInString(out[i]), utf8.RuneCountInString(out[j])
		if ri != rj {
			return ri < rj
		}
		return out[i] < out[j]
	})
	return out
}

// filterTokenSplit 拆出当前正在输入的最后一个词元与前缀（含末尾空格）。
func filterTokenSplit(query string) (prefix, token string) {
	idx := strings.LastIndex(query, " ")
	if idx < 0 {
		return "", query
	}
	return query[:idx+1], query[idx+1:]
}

// tabCompletions 返回以当前词元为前缀（大小写不敏感）的候选列表（排除与词元本身完全相等的项）。
func (state *pickerState) tabCompletions(token string) []string {
	lower := strings.ToLower(token)
	cands := make([]string, 0, 8)
	for _, cand := range state.filterCompletionVocab() {
		lc := strings.ToLower(cand)
		if strings.HasPrefix(lc, lower) && lc != lower {
			cands = append(cands, cand)
		}
	}
	return cands
}

// filterGhostSuffix 返回当前末尾词元的行内幽灵补全后缀（fish/zsh 风格暗色提示）。
func (state *pickerState) filterGhostSuffix() string {
	if !state.filtering {
		return ""
	}
	_, token := filterTokenSplit(state.filterQuery)
	if token == "" {
		return ""
	}
	lower := strings.ToLower(token)
	for _, cand := range state.filterCompletionVocab() {
		lc := strings.ToLower(cand)
		if strings.HasPrefix(lc, lower) && lc != lower {
			// 从原候选串里按 rune 截出后缀，保留候选自身大小写。
			n := utf8.RuneCountInString(token)
			runes := []rune(cand)
			if n <= len(runes) {
				return string(runes[n:])
			}
			return ""
		}
	}
	return ""
}

// completeFilterToken 处理 Tab（正向）/ Shift-Tab（反向）循环补全，连续按同一方向键在候选间轮转。
func (state *pickerState) completeFilterToken(backwards bool) {
	prefix, token := filterTokenSplit(strings.TrimSuffix(state.filterQuery, " "))
	// 连续 Tab 判定：上一轮补全循环尚未被其它按键打断，且当前末尾词元仍是上轮选中的候选。
	continuing := false
	if state.tabCandidates != nil && state.tabIndex >= 0 && state.tabIndex < len(state.tabCandidates) {
		continuing = strings.EqualFold(token, state.tabCandidates[state.tabIndex])
	}
	if !continuing {
		state.tabCandidates = state.tabCompletions(token)
		state.tabIndex = -1
	}
	cands := state.tabCandidates
	if len(cands) == 0 {
		state.resetTabCycle()
		return
	}
	if backwards {
		state.tabIndex = (state.tabIndex - 1 + len(cands)) % len(cands)
	} else {
		state.tabIndex = (state.tabIndex + 1) % len(cands)
	}
	chosen := cands[state.tabIndex]
	state.filterEdit(prefix + chosen + " ")
}

// dispatchFilterKey 处理过滤输入态下的按键，绝不把搜索字符泄漏给会话快捷键。
func (state *pickerState) dispatchFilterKey(key string) pickerAction {
	if key != "tab" && key != "shift-tab" {
		state.resetTabCycle()
	}
	switch key {
	case "esc":
		// Esc 清除过滤并回到完整列表，同时尽量把光标留在刚才看着的那一行，不退出选择器。
		prevKey := ""
		if current := state.current(); current != nil {
			prevKey = sessionRowKey(*current)
		}
		state.filtering = false
		state.filterQuery = ""
		state.toast = ""
		if prevKey != "" {
			state.selectByKey(prevKey)
		} else {
			state.selected = 0
			state.move(0)
		}
		state.syncActiveProject()
		return pickerNone
	case "enter":
		if state.current() != nil {
			return pickerAttach
		}
		state.toast = "没有匹配的会话，按 Esc 退出过滤"
		return pickerNone
	case "up":
		state.move(-1)
		return pickerNone
	case "down":
		state.move(1)
		return pickerNone
	case "backspace":
		runes := []rune(state.filterQuery)
		if len(runes) > 0 {
			state.filterEdit(string(runes[:len(runes)-1]))
		}
		return pickerNone
	case "ctrl-u":
		state.filterEdit("")
		return pickerNone
	case "tab":
		state.completeFilterToken(false)
		return pickerNone
	case "shift-tab":
		state.completeFilterToken(true)
		return pickerNone
	}
	if utf8.RuneCountInString(key) == 1 {
		r, _ := utf8.DecodeRuneInString(key)
		if unicode.IsPrint(r) {
			state.filterEdit(state.filterQuery + key)
		}
	}
	return pickerNone
}

// truncateInputTail 输入框过长时保留尾部（光标端），与常规终端输入滚动方向一致。
func truncateInputTail(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if displayWidth(text) <= width {
		return text
	}
	runes := []rune(text)
	used := 0
	start := len(runes)
	for i := len(runes) - 1; i >= 0; i-- {
		w := displayRuneWidth(runes[i])
		if used+w > width-1 {
			break
		}
		used += w
		start = i
	}
	return "…" + string(runes[start:])
}

// baseVisibleRows 返回主行 + 已展开 main 的 subagent 子行；子行没有父行时
// 作为孤儿主行显示，避免数据缺失时会话彻底消失。
// pickerAttentionRank 注意力分区顺序：待你处理最前，其次运行中、空闲、已结束。
// 与 OpenBot「Needs you」及 OpenFactory「Needs you / At work / quiet」优先级一致（纯排序展示，不改业务状态）。
func pickerAttentionRank(kind string) int {
	switch kind {
	case "waiting":
		return 0
	case "running":
		return 1
	case "idle":
		return 2
	default:
		return 3
	}
}

type pickerRowBlock struct {
	rows []persistent.SessionRow
	rank int
}

// orderRowsByAttention 按主会话的注意力档位对「主会话块」做稳定排序；
// 已展开的 subagent 子行紧跟父会话移动，保证选中索引移动方向与屏幕视觉顺序完全一致。
func orderRowsByAttention(base []persistent.SessionRow) []persistent.SessionRow {
	if len(base) <= 1 {
		return base
	}
	blocks := make([]pickerRowBlock, 0, len(base))
	for _, row := range base {
		if !row.Subagent || len(blocks) == 0 {
			blocks = append(blocks, pickerRowBlock{
				rows: []persistent.SessionRow{row},
				rank: pickerAttentionRank(globalSessionState(row).Kind),
			})
			continue
		}
		last := &blocks[len(blocks)-1]
		last.rows = append(last.rows, row)
	}
	sort.SliceStable(blocks, func(i, j int) bool { return blocks[i].rank < blocks[j].rank })
	ordered := make([]persistent.SessionRow, 0, len(base))
	for _, block := range blocks {
		ordered = append(ordered, block.rows...)
	}
	return ordered
}

func (state *pickerState) baseVisibleRows() []persistent.SessionRow {
	if len(state.rows) == 0 {
		return nil
	}
	ids := make(map[string]bool, len(state.rows))
	byID := make(map[string]persistent.SessionRow, len(state.rows))
	for _, row := range state.rows {
		if id := strings.TrimSpace(row.NativeID); id != "" {
			ids[id] = true
			byID[id] = row
		}
	}
	// 多层 subagent 统一挂到最上层主会话，避免中间层被折叠后孙会话消失。
	rootParent := func(parent string) string {
		for depth := 0; depth < 8; depth++ {
			row, found := byID[parent]
			if !found || !row.Subagent {
				return parent
			}
			next := strings.TrimSpace(row.ParentID)
			if next == "" || next == parent {
				return parent
			}
			parent = next
		}
		return parent
	}
	children := make(map[string][]persistent.SessionRow)
	main := make([]persistent.SessionRow, 0, len(state.rows))
	for _, row := range state.rows {
		if row.Origin == persistent.SessionOriginExternalCodex {
			continue
		}
		if row.Subagent {
			parent := rootParent(strings.TrimSpace(row.ParentID))
			if parent != "" && ids[parent] {
				children[parent] = append(children[parent], row)
			}
			// 父会话不在本次列表时不能把 subagent 顶成主行；
			// 宁可暂时不显示，也不让用户误以为是独立会话。
			continue
		}
		main = append(main, row)
	}
	visible := make([]persistent.SessionRow, 0, len(state.rows))
	for _, row := range main {
		visible = append(visible, row)
		if state.expanded[strings.TrimSpace(row.NativeID)] {
			visible = append(visible, children[strings.TrimSpace(row.NativeID)]...)
		}
	}
	return visible
}

func (state *pickerState) childCount(parentID string) int {
	count := 0
	for _, row := range state.rows {
		if row.Subagent && strings.TrimSpace(row.ParentID) == strings.TrimSpace(parentID) {
			count++
		}
	}
	return count
}

// handleKey 把一次按键映射成动作；未知按键返回 pickerNone。
func (state *pickerState) handleKey(key string) pickerAction {
	switch key {
	case "up", "k":
		state.move(-1)
		return pickerNone
	case "down", "j":
		state.move(1)
		return pickerNone
	case "enter":
		if state.current() != nil {
			return pickerAttach
		}
		return pickerNone
	case " ":
		if row := state.current(); row != nil && state.childCount(row.NativeID) > 0 {
			state.expanded[strings.TrimSpace(row.NativeID)] = !state.expanded[strings.TrimSpace(row.NativeID)]
		}
		return pickerNone
	case "tab":
		state.cycleProject(1)
		return pickerNone
	case "shift-tab":
		state.cycleProject(-1)
		return pickerNone
	case "pgup", "left":
		state.move(-maxInt(1, state.pageSize))
		return pickerNone
	case "pgdown", "right":
		state.move(maxInt(1, state.pageSize))
		return pickerNone
	case "home":
		state.selected = 0
		state.syncActiveProject()
		return pickerNone
	case "end":
		state.selected = maxInt(0, len(state.visibleRows())-1)
		state.syncActiveProject()
		return pickerNone
	case "d":
		state.detail = !state.detail
		return pickerNone
	case "c":
		return pickerCopyID
	case "y":
		return pickerCopyCommand
	case "x":
		if state.current() != nil {
			return pickerClose
		}
		return pickerNone
	case "X":
		return pickerCloseIdle
	case "q", "esc", "ctrl-c":
		return pickerQuit
	default:
		return pickerNone
	}
}

// pickerCopyText 返回 c/y 要复制的文本：优先原生会话 id，其次 tmux 名。
func pickerCopyText(row persistent.SessionRow) string {
	if native := strings.TrimSpace(row.NativeID); native != "" {
		return native
	}
	return strings.TrimSpace(row.Name)
}

// pickerResumeCommand 返回 y 复制的续接命令。
func pickerResumeCommand(row persistent.SessionRow) string {
	identity := pickerCopyText(row)
	if identity == "" {
		return ""
	}
	return "aih " + strings.Join(nativeResumeArguments(row, identity), " ")
}

// pickerResumeCommandEnriched 在复制前补齐账号/模型；缓存行可能没有这些
// 字段，直接用 pickerResumeCommand 会复制出会丢失身份的续接命令。
func pickerResumeCommandEnriched(ctx context.Context, runtime commandRuntime, row persistent.SessionRow) string {
	return pickerResumeCommand(enrichNativeResumeRow(ctx, runtime, row))
}

// truncateDisplay 按终端显示宽度截断（中文按两列），末尾补 …。
func truncateDisplay(text string, width int) string {
	return terminalClip(strings.Join(strings.Fields(text), " "), width, "")
}

func truncateDisplayPreservingANSI(text string, width int) string {
	return terminalClip(text, width, "\x1b[0m")
}

func padDisplay(text string, width int) string {
	padding := width - displayWidth(text)
	if padding <= 0 {
		return text
	}
	return text + strings.Repeat(" ", padding)
}

func displayWidth(text string) int { return uniseg.StringWidth(stripANSI(text)) }

func displayRuneWidth(char rune) int { return uniseg.StringWidth(string(char)) }

func stripANSI(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); {
		if text[i] == 0x1b {
			i = ansiSequenceEnd(text, i)
			continue
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}

// pickerSessions 是选择器需要的存储端口（便于单测注入）。
type pickerSessions interface {
	Rows(ctx context.Context) ([]persistent.SessionRow, error)
	Close(ctx context.Context, row persistent.SessionRow) error
	Dismiss(ctx context.Context, row persistent.SessionRow) error
}

// runSessionPicker 进入原始模式并在原地重绘；Enter 会先停掉读键流并恢复终端再 attach。
func runSessionPicker(
	ctx context.Context,
	runtime commandRuntime,
	sessions pickerSessions,
	rows []persistent.SessionRow,
	labels map[string]string,
) error {
	file, ok := runtime.stdin.(*os.File)
	if !ok || !terminalInteractive(runtime.stdin, runtime.stdout) {
		return fmt.Errorf("%w: 交互选择需要真实终端", errInvalidCommand)
	}
	ofStopTransitionDrain()
	runtime.activity.handoff()
	state := newPickerState(rows)
	state.labels = labels
	releaseRaw, err := ofTerminalRawAcquire(file)
	if err != nil {
		return err
	}
	restore := releaseRaw

	// 先探测终端真实底色（OSC 11，带短超时与 COLORFGBG 兜底），同进程内已探测则直接复用避免切屏延迟。
	var earlyKeys []byte
	if detectPickerDepth() != depthNone && !pickerBackgroundResolved() {
		bgRGB, bgOK, keys := queryTerminalBackground(file, runtime.stdout)
		setPickerTerminalBackground(bgRGB, bgOK)
		earlyKeys = keys
	}

	screen := openTerminalScreen(runtime.stdout)
	inputCh, stopInput := startPickerInputOptions(file, earlyKeys, pickerInputOptions{includePaste: true, commandKeys: true})
	var cleanupOnce sync.Once
	cleanupTerminal := func() {
		cleanupOnce.Do(func() {
			// 先停掉读键协程并等它退出，再把 termios 还给外层 shell/子会话，
			// 杜绝旧实现中后台 file.Read 滞留阻塞、偷走 attach 子会话按键的问题。
			stopInput()
			screen.Close()
			restore()
		})
	}
	defer cleanupTerminal()

	width, height := terminalSize(runtime.stdout)
	draw := func() {
		_ = screen.Draw(buildSessionScreen(state, labels, width, height), width, height)
	}

	animationTicker := time.NewTicker(120 * time.Millisecond)
	defer animationTicker.Stop()
	refreshTicker := time.NewTicker(2 * time.Second)
	defer refreshTicker.Stop()
	refreshCh := make(chan []persistent.SessionRow, 1)
	refreshInFlight := false
	requestRefresh := func() {
		if refreshInFlight {
			return
		}
		refreshInFlight = true
		go func() {
			refreshed, refreshErr := sessions.Rows(ctx)
			if refreshErr != nil {
				refreshed = nil
			}
			select {
			case refreshCh <- refreshed:
			default:
			}
		}()
	}

	aiHomeDir, _ := resolveAIHomeDir(runtime)
	usageCh := make(chan map[string]pickerUsageFact, 1)
	usageInFlight := false
	requestUsageRefresh := func() {
		if usageInFlight || strings.TrimSpace(aiHomeDir) == "" {
			return
		}
		usageInFlight = true
		rowsSnapshot := append([]persistent.SessionRow(nil), state.rows...)
		go func() {
			uCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			facts := loadPickerUsageFacts(uCtx, aiHomeDir, rowsSnapshot)
			select {
			case usageCh <- facts:
			default:
			}
		}()
	}

	requestRefresh()
	requestUsageRefresh()
	usageTicker := time.NewTicker(15 * time.Second)
	defer usageTicker.Stop()
	draw()
	for {
		select {
		case ev, open := <-inputCh:
			if !open || ev.err != nil {
				return nil
			}
			if ev.pasted {
				if state.finder != nil && state.finder.open {
					state.finder.appendPaste(ev.text)
				} else {
					state.onPasteIgnored()
				}
				draw()
				continue
			}
			if ev.mouse != nil {
				state.handleMouse(*ev.mouse)
				if state.jumpReq != nil {
					req := *state.jumpReq
					state.jumpReq = nil
					ofPrepareNavTransition(runtime.stdout, req)
					cleanupTerminal()
					return runOFNavLoop(ctx, runtime, req)
				}
				draw()
				continue
			}
			if ev.key == "" {
				continue
			}
			if ev.key == "ctrl-c" {
				cleanupTerminal()
				return lsExitCode(130)
			}
			if state.finder != nil && state.finder.open {
				if chosen, closed := state.finder.handleKey(ev.key); closed && chosen != nil {
					if chosen.Req.View != ofViewSessions {
						req := chosen.Req
						ofPrepareNavTransition(runtime.stdout, req)
						cleanupTerminal()
						return runOFNavLoop(ctx, runtime, req)
					}
				}
				draw()
				continue
			}
			if ev.key == "ctrl-k" && !state.filtering && state.activeConfirm(time.Now()) == nil {
				state.clearConfirm()
				state.help = false
				state.toast = ""
				state.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
				draw()
				continue
			}
			if !state.filtering && !state.help && !state.detail && state.activeConfirm(time.Now()) == nil {
				var quickNav *ofNavRequest
				switch ev.key {
				case "h":
					quickNav = &ofNavRequest{View: ofViewHome}
				case "a":
					quickNav = &ofNavRequest{View: ofViewAccounts}
				case "s":
					quickNav = &ofNavRequest{View: ofViewUsage}
				case "m":
					quickNav = &ofNavRequest{View: ofViewModels}
				case "p":
					quickNav = &ofNavRequest{View: ofViewApps}
				case "v":
					quickNav = &ofNavRequest{View: ofViewServers}
				case "g":
					quickNav = &ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}
				case "D":
					quickNav = &ofNavRequest{View: ofViewDoctor}
				}
				if quickNav != nil {
					req := *quickNav
					ofPrepareNavTransition(runtime.stdout, req)
					cleanupTerminal()
					return runOFNavLoop(ctx, runtime, req)
				}
			}
			if (state.help || state.detail) && !state.filtering && state.scrollOverlay(ev.key) {
				draw()
				continue
			}
			state.manualScroll = false
			selectedKey := ""
			if current := state.current(); current != nil {
				selectedKey = sessionRowKey(*current)
			}
			action := state.dispatchKey(ev.key, time.Now())
			switch action {
			case pickerQuit:
				return nil
			case pickerAttach:
				row := state.current()
				if row == nil {
					continue
				}
				cleanupTerminal()
				ofReleaseTerminalLeaseForExec(runtime.stdout)
				if row.NativeOnly {
					return launchNativeSession(ctx, *row, runtime)
				}
				return attachPersistentSession(ctx, *row, runtime)
			case pickerCopyID:
				row := state.current()
				if row != nil {
					state.toast = copyToClipboard(pickerCopyText(*row))
				}
			case pickerCopyCommand:
				row := state.current()
				if row != nil {
					state.toast = copyToClipboard(pickerResumeCommandEnriched(ctx, runtime, *row))
				}
			case pickerClose:
				row := state.current()
				if row == nil {
					continue
				}
				if row.NativeOnly && !row.Live {
					if dismissErr := sessions.Dismiss(ctx, *row); dismissErr != nil {
						state.toast = "移除失败: " + dismissErr.Error()
					} else {
						state.toast = "已从列表移除（sessions --history 仍可找回）"
						state.markDismissed(*row)
						state.removeKeys(map[string]bool{selectedKey: true})
					}
				} else if closeErr := sessions.Close(ctx, *row); closeErr != nil {
					state.toast = "关闭失败: " + closeErr.Error()
				} else {
					state.toast = "已关闭 " + row.Name
					state.removeKeys(map[string]bool{selectedKey: true})
				}
				requestRefresh()
			case pickerCloseIdle:
				closed := 0
				dismissed := 0
				removed := make(map[string]bool)
				toClose, toDismiss := idleCleanupTargets(append([]persistent.SessionRow(nil), state.rows...))
				for _, row := range toDismiss {
					if dismissErr := sessions.Dismiss(ctx, row); dismissErr == nil {
						dismissed++
						state.markDismissed(row)
						removed[sessionRowKey(row)] = true
					}
				}
				for _, row := range toClose {
					if closeErr := sessions.Close(ctx, row); closeErr == nil {
						closed++
						removed[sessionRowKey(row)] = true
					}
				}
				state.toast = fmt.Sprintf("已关闭 %d 个空闲，移除 %d 个已结束", closed, dismissed)
				state.removeKeys(removed)
				requestRefresh()
			}
			draw()
		case <-animationTicker.C:
			newWidth, newHeight := terminalSize(runtime.stdout)
			if newWidth != width || newHeight != height {
				width, height = newWidth, newHeight
				draw()
				continue
			}
			confirmExpired := state.expireConfirm(time.Now())
			if terminalMotionEnabled() && (hasAnimatedSessionRows(state.rows) || state.loading) {
				state.animationFrame++
			}
			if confirmExpired || terminalMotionEnabled() && (hasAnimatedSessionRows(state.rows) || state.loading) {
				draw()
			}
		case <-refreshTicker.C:
			requestRefresh()
		case <-usageTicker.C:
			requestUsageRefresh()
		case facts := <-usageCh:
			usageInFlight = false
			state.usageFacts = facts
			draw()
		case refreshed := <-refreshCh:
			refreshInFlight = false
			state.loading = false
			if refreshed == nil {
				state.toast = "刷新失败，稍后重试"
				draw()
				continue
			}
			selectedKey := ""
			if current := state.current(); current != nil {
				selectedKey = sessionRowKey(*current)
			}
			state.rows = state.filterDismissedRows(refreshed)
			state.selectByKey(selectedKey)
			state.syncActiveProject()
			requestUsageRefresh()
			if state.confirm != nil && state.confirm.action == pickerClose {
				if current := state.current(); current == nil || sessionRowKey(*current) != state.confirm.rowKey {
					state.clearConfirm()
				}
			}
			draw()
		}
	}
}

func (state *pickerState) markDismissed(row persistent.SessionRow) {
	if state.dismissed == nil {
		state.dismissed = make(map[string]bool)
	}
	state.dismissed[sessionRowKey(row)] = true
}

func (state *pickerState) filterDismissedRows(rows []persistent.SessionRow) []persistent.SessionRow {
	if len(rows) == 0 || len(state.dismissed) == 0 {
		return rows
	}
	selected := make([]persistent.SessionRow, 0, len(rows))
	for _, row := range rows {
		if !row.Live && state.dismissed[sessionRowKey(row)] {
			continue
		}
		selected = append(selected, row)
	}
	return selected
}

func (state *pickerState) removeKeys(keys map[string]bool) {
	if len(keys) == 0 {
		return
	}
	selectedKey := ""
	if current := state.current(); current != nil {
		selectedKey = sessionRowKey(*current)
	}
	filtered := make([]persistent.SessionRow, 0, len(state.rows))
	for _, row := range state.rows {
		if keys[sessionRowKey(row)] {
			continue
		}
		filtered = append(filtered, row)
	}
	state.rows = filtered
	state.selectByKey(selectedKey)
	state.syncActiveProject()
}

func terminalSize(writer io.Writer) (int, int) {
	if fdHolder, ok := writer.(interface{ Fd() uintptr }); ok {
		if columns, rows, err := term.GetSize(int(fdHolder.Fd())); err == nil && columns > 0 && rows > 0 {
			return columns, rows
		}
	}
	for _, fallback := range []*os.File{os.Stdout, os.Stderr, os.Stdin} {
		if fallback == nil {
			continue
		}
		if columns, rows, err := term.GetSize(int(fallback.Fd())); err == nil && columns > 0 && rows > 0 {
			return columns, rows
		}
	}
	return 100, 40
}

func sessionRowKey(row persistent.SessionRow) string {
	return strings.ToLower(strings.TrimSpace(row.Provider)) + "\x00" + strings.TrimSpace(row.NativeID) + "\x00" + strings.TrimSpace(row.Name)
}

func (state *pickerState) selectByKey(key string) {
	if key != "" {
		visible := state.visibleRows()
		for index := range visible {
			if sessionRowKey(visible[index]) == key {
				state.selected = index
				return
			}
		}
	}
	state.move(0)
}

// copyToClipboard 按平台选择剪贴板命令；不可用时返回提示而不是失败退出。
func copyToClipboard(value string) string {
	if strings.TrimSpace(value) == "" {
		return "没有可复制的内容"
	}
	candidates := [][]string{
		{"pbcopy"},
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"clip.exe"},
	}
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate[0])
		if err != nil {
			continue
		}
		command := exec.Command(path, candidate[1:]...)
		command.Stdin = strings.NewReader(value)
		if err := command.Run(); err == nil {
			return "已复制: " + value
		}
	}
	return "剪贴板命令不可用"
}

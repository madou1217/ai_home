package main

import (
	"context"
	"fmt"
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
	rows     []persistent.SessionRow
	selected int
	detail   bool
	toast    string
	// animationFrame 驱动运行中转圈；headerFrame 驱动切项目时的目录动效。
	animationFrame int
	activeProject  string
	headerFrame    int
	// dismissed 记录本次 picker 里 x/X 移除的已结束会话，防止并发刷新
	// 在关闭动作之后又把同一行带回来。
	dismissed map[string]bool
	// loading 表示首帧来自空缓存、完整采集仍在后台跑。
	loading bool
	// expanded 记录主会话是否展开 subagent 子行；默认全部折叠。
	expanded map[string]bool
	// confirm 记录已武装、等待二次按键确认的 x/X 关闭动作；提示固定在顶部第 2 行。
	confirm *pickerConfirm
	// filtering 表示即时过滤输入框激活中；filterQuery 非空时列表只显示匹配行。
	filtering   bool
	filterQuery string
	labels      map[string]string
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
	project := sessionProjectPath(*row)
	if project != state.activeProject {
		state.activeProject = project
		state.headerFrame = 0
	}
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
	base := state.baseVisibleRows()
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

// renderPicker 输出整屏（兼容既有调用方与测试）。
func renderPicker(
	output io.Writer,
	state *pickerState,
	labels map[string]string,
) {
	for _, line := range buildPickerLines(state, labels, 100) {
		_, _ = fmt.Fprintf(output, "%s\r\n", line)
	}
}

// pickerColumnLayout 是选择器的固定列宽；标题列吃掉剩余宽度。
type pickerColumnLayout struct {
	status   int
	provider int
	account  int
	title    int
	latest   int
	id       int
	updated  int
}

func resolvePickerLayout(width int) pickerColumnLayout {
	if width <= 0 {
		width = 100
	}
	if width > 240 {
		width = 240
	}
	layout := pickerColumnLayout{status: 4, provider: 11, account: 12, id: 8, updated: 5}
	if width >= 84 {
		layout.latest = 24
	}
	if width >= 96 {
		layout.latest = 28
	}
	if width >= 118 {
		layout.latest = 34
	}
	// 先保标题；窗口越窄越先丢辅助列。最新消息比 ID/更新时间更重要，
	// 所以 80~95 列优先保留最新消息，先牺牲 ID 和更新时间。
	for {
		fixed := 2 + layout.status + layout.provider + layout.account + layout.latest + layout.id + layout.updated + 6*2
		layout.title = width - fixed
		if layout.title >= 18 {
			break
		}
		if layout.updated > 0 {
			layout.updated = 0
			continue
		}
		if layout.id > 0 {
			layout.id = 0
			continue
		}
		if layout.latest > 0 {
			layout.latest = 0
			continue
		}
		if layout.account > 0 {
			layout.account = 0
			continue
		}
		if layout.provider > 0 {
			layout.provider = 0
			continue
		}
		layout.title = maxInt(1, width-2-layout.status)
		break
	}
	return layout
}

var runningSpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
var waitingSpinnerFrames = []string{"◐", "◓", "◑", "◒"}
var projectRainbowColors = []int{196, 202, 226, 46, 51, 33, 129}

// buildPickerLines 生成一帧的纯文本行（颜色只包在单元格内部，宽度按
// 可见字符计算，避免中文/ANSI 导致列错位）。
func buildPickerLines(state *pickerState, labels map[string]string, width int) []string {
	lines, _ := buildPickerFrame(state, labels, width)
	return lines
}

// buildPickerFrame 额外返回选中行在整帧里的行号，供终端变矮时滚动窗口。
func buildPickerFrame(state *pickerState, labels map[string]string, width int) ([]string, int) {
	layout := resolvePickerLayout(width)
	visible := state.visibleRows()
	lines := make([]string, 0, len(visible)+8)
	selectedLine := 0
	header := fmt.Sprintf("[aih] 活跃持久会话（%d）", len(visible))
	if state.filtering || strings.TrimSpace(state.filterQuery) != "" {
		header = fmt.Sprintf("[aih] 过滤会话（%d/%d）", len(visible), len(state.baseVisibleRows()))
	}
	legend := "  \x1b[32m⠿\x1b[0m 运行中  \x1b[33m◐\x1b[0m 等待输入  \x1b[90m○\x1b[0m 空闲  \x1b[90m✕\x1b[0m 已结束"
	lines = append(lines, truncateDisplayPreservingANSI(header+legend, width))
	hintLine := "\x1b[90m↑/↓ 选择 · Space 展开 · Enter 进入 · / 过滤 · d 详情 · c 复制ID · y 复制命令 · x 关闭(再按确认) · X 清空闲(再按确认) · q 退出\x1b[0m"
	if displayWidth(stripANSI(hintLine)) > width {
		hintLine = "\x1b[90m↑/↓ · Space · Enter · / 过滤 · d · x(确认) · X(确认) · q\x1b[0m"
	}
	if state.confirm != nil {
		// 确认提示放在固定头部第 2 行：长列表滚动/裁剪时永远可见，不会随底部 toast 滚出屏幕。
		hintLine = "\x1b[1;33m! " + state.confirm.label + "\x1b[0m"
	}
	if state.filtering {
		inputWidth := maxInt(4, width-74)
		visibleQuery := truncateInputTail(state.filterQuery, inputWidth)
		inputPart := "\x1b[1;36m❯ " + visibleQuery + "▏\x1b[0m"
		ghost := state.filterGhostSuffix()
		if ghost != "" && displayWidth(visibleQuery)+displayWidth(ghost) <= inputWidth {
			inputPart += "\x1b[2;36m" + ghost + "\x1b[0m"
		}
		hintLine = inputPart + "\x1b[90m  Tab 补全 · Enter 进入 · Esc 清过滤 · Ctrl+U 清空 · ↑↓ 选择 · Ctrl-C 退出\x1b[0m"
	}
	lines = append(lines, truncateDisplayPreservingANSI(hintLine, width))
	if len(visible) == 0 {
		if state.loading {
			lines = append(lines, "正在加载会话…")
		} else if strings.TrimSpace(state.filterQuery) != "" {
			lines = append(lines, "没有匹配「"+truncateDisplay(state.filterQuery, 24)+"」的会话（按 Esc 清除过滤）")
		} else {
			lines = append(lines, "当前没有活跃的持久会话。")
		}
		return lines, selectedLine
	}
	lines = append(lines, formatPickerTableHeader(layout, width))

	projectCounts := make(map[string]int, len(visible))
	for _, row := range visible {
		projectCounts[sessionProjectPath(row)]++
	}
	currentProject := ""
	for index, row := range visible {
		project := sessionProjectPath(row)
		if project != currentProject {
			if currentProject != "" {
				lines = append(lines, "")
			}
			lines = append(lines, formatPickerProjectHeader(project, projectCounts[project], width, project == state.activeProject, state.headerFrame))
			currentProject = project
		}
		if index == state.selected {
			selectedLine = len(lines)
		}
		depth := 0
		if row.Subagent && state.childCount(row.ParentID) > 0 {
			depth = 1
		}
		accent := state.childCount(row.NativeID) > 0
		lines = append(lines, formatPickerRow(row, index == state.selected, labels, layout, width, state.animationFrame, depth, accent, state.expanded[strings.TrimSpace(row.NativeID)], state.filterQuery))
	}
	if state.detail {
		if row := state.current(); row != nil {
			lines = append(lines, "", "\x1b[1m详情\x1b[0m")
			lines = append(lines, "  provider: "+row.Provider)
			lines = append(lines, "  账号: "+globalSessionAccount(*row, labels))
			lines = append(lines, "  状态: "+globalSessionStatus(*row))
			lines = append(lines, "  来源: "+sessionOriginLabel(*row))
			lines = append(lines, "  最新消息: "+pickerLatestMessage(*row))
			lines = append(lines, "  路径: "+row.Path)
			lines = append(lines, fmt.Sprintf("  运行时: socket=%s pane=%s", row.Socket, globalSessionID(*row)))
			native := strings.TrimSpace(row.NativeID)
			if native == "" {
				native = "(未知)"
			}
			lines = append(lines, "  原生会话 id: "+native, "  再按 d 返回列表")
		}
	}
	if state.toast != "" {
		lines = append(lines, "", state.toast)
	}
	return lines, selectedLine
}

func formatPickerTableHeader(layout pickerColumnLayout, width int) string {
	line := "  " + padDisplay("状态", layout.status)
	if layout.provider > 0 {
		line += " " + padDisplay("provider", layout.provider)
	}
	if layout.account > 0 {
		line += " " + padDisplay("账号", layout.account)
	}
	line += " " + padDisplay("会话名称", layout.title)
	if layout.latest > 0 {
		line += "  " + padDisplay("最新消息", layout.latest)
	}
	if layout.id > 0 {
		line += "  " + padDisplay("会话ID", layout.id)
	}
	if layout.updated > 0 {
		line += "  " + padDisplay("更新", layout.updated)
	}
	return truncateDisplayPreservingANSI("\x1b[90m"+line+"\x1b[0m", width)
}

func formatPickerProjectHeader(project string, count int, width int, active bool, frame int) string {
	label := "▸ " + project
	if count > 0 {
		label += fmt.Sprintf("  (%d)", count)
	}
	label = truncateDisplay(label, width)
	if !active {
		return "\x1b[36m" + label + "\x1b[0m"
	}
	if frame >= 0 && frame < len(projectRainbowColors) {
		var builder strings.Builder
		for index, char := range label {
			color := projectRainbowColors[(index+frame)%len(projectRainbowColors)]
			builder.WriteString(fmt.Sprintf("\x1b[38;5;%dm%c", color, char))
		}
		builder.WriteString("\x1b[0m")
		return builder.String()
	}
	return "\x1b[1;36m" + label + "\x1b[0m"
}

func formatPickerRow(
	row persistent.SessionRow,
	selected bool,
	labels map[string]string,
	layout pickerColumnLayout,
	width int,
	frame int,
	depth int,
	hasChildren bool,
	expanded bool,
	filterQuery string,
) string {
	marker := "  "
	if selected {
		marker = "\x1b[36m> \x1b[0m"
	}
	status := globalSessionState(row)
	icon := statusIcon(status, frame)
	statusCell := icon + strings.Repeat(" ", maxInt(0, layout.status-displayWidth(status.Icon)))
	provider := padDisplay(truncateDisplay(row.Provider, layout.provider), layout.provider)
	account := ""
	if layout.account > 0 {
		account = padDisplay(truncateDisplay(globalSessionAccount(row, labels), layout.account), layout.account)
	}
	displayTitle := globalSessionTitle(row)
	if depth > 0 {
		prefix := "  ↳ "
		if name := strings.TrimSpace(row.AgentName); name != "" {
			prefix += name + " · "
		}
		displayTitle = prefix + displayTitle
	} else if hasChildren {
		if expanded {
			displayTitle = "▾ " + displayTitle
		} else {
			displayTitle = "▸ " + displayTitle
		}
	}
	plainTitle := truncateDisplay(displayTitle, layout.title)
	paddedTitle := plainTitle + strings.Repeat(" ", maxInt(0, layout.title-displayWidth(plainTitle)))
	title := highlightPickerTitle(paddedTitle, titleHighlightPositions(plainTitle, filterQuery), selected)
	line := marker + statusCell
	if layout.provider > 0 {
		line += " " + provider
	}
	if layout.account > 0 {
		line += " " + account
	}
	line += " " + title
	if layout.latest > 0 {
		line += "  " + padDisplay(truncateDisplay(pickerLatestMessage(row), layout.latest), layout.latest)
	}
	if layout.id > 0 {
		line += "  " + padDisplay(truncateDisplay(shortSessionID(row.NativeID), layout.id), layout.id)
	}
	if layout.updated > 0 {
		line += "  " + padDisplay(truncateDisplay(pickerActivityLabel(row), layout.updated), layout.updated)
	}
	return truncateDisplayPreservingANSI(line, width)
}

func pickerLatestMessage(row persistent.SessionRow) string {
	text := strings.TrimSpace(row.LastMessage)
	if text == "" {
		return "-"
	}
	role := strings.TrimSpace(row.LastMessageRole)
	if role != "" {
		return role + " · " + text
	}
	return text
}

func pickerActivityLabel(row persistent.SessionRow) string {
	millis := sessionActivityMillis(row)
	if millis <= 0 {
		return "-"
	}
	value := time.UnixMilli(millis)
	if time.Now().Format("2006-01-02") == value.Format("2006-01-02") {
		return value.Format("15:04")
	}
	return value.Format("01-02")
}

func statusIcon(status sessionStatus, frame int) string {
	color := "90"
	icon := status.Icon
	switch status.Kind {
	case "running":
		color = "32"
		icon = runningSpinnerFrames[frame%len(runningSpinnerFrames)]
	case "waiting":
		color = "33"
		icon = waitingSpinnerFrames[frame%len(waitingSpinnerFrames)]
	case "ended":
		icon = "✕"
	}
	return "\x1b[" + color + "m" + icon + "\x1b[0m"
}

// truncateDisplay 按终端显示宽度截断（中文按两列），末尾补 …。
func truncateDisplay(text string, width int) string {
	value := strings.Join(strings.Fields(text), " ")
	if width <= 0 || value == "" {
		return ""
	}
	if displayWidth(value) <= width {
		return value
	}
	if width == 1 {
		return "…"
	}
	var builder strings.Builder
	used := 0
	for _, char := range value {
		next := displayRuneWidth(char)
		if used+next > width-1 {
			break
		}
		builder.WriteRune(char)
		used += next
	}
	return builder.String() + "…"
}

// truncateDisplayPreservingANSI 只用于已经带颜色的整行：ANSI 转义序列
// 不占显示宽度，截断时原样保留。
func truncateDisplayPreservingANSI(text string, width int) string {
	if displayWidth(stripANSI(text)) <= width {
		return text
	}
	var builder strings.Builder
	used := 0
	for index := 0; index < len(text); {
		if text[index] == 0x1b && index+1 < len(text) && text[index+1] == '[' {
			end := index + 2
			for end < len(text) && !(text[end] >= 'A' && text[end] <= 'Z') && !(text[end] >= 'a' && text[end] <= 'z') {
				end++
			}
			if end < len(text) {
				end++
			}
			builder.WriteString(text[index:end])
			index = end
			continue
		}
		r, size := utf8.DecodeRuneInString(text[index:])
		next := displayRuneWidth(r)
		if used+next > width-1 {
			break
		}
		builder.WriteString(text[index : index+size])
		used += next
		index += size
	}
	builder.WriteString("…\x1b[0m")
	return builder.String()
}

func padDisplay(text string, width int) string {
	padding := width - displayWidth(text)
	if padding <= 0 {
		return text
	}
	return text + strings.Repeat(" ", padding)
}

func displayWidth(text string) int {
	width := 0
	for _, char := range stripANSI(text) {
		width += displayRuneWidth(char)
	}
	return width
}

func displayRuneWidth(char rune) int {
	switch {
	case char < 0x1100:
		return 1
	case char <= 0x115f:
		return 2
	case char == 0x2329 || char == 0x232a:
		return 2
	case char >= 0x2e80 && char <= 0xa4cf && char != 0x303f:
		return 2
	case char >= 0xac00 && char <= 0xd7a3:
		return 2
	case char >= 0xf900 && char <= 0xfaff:
		return 2
	case char >= 0xfe30 && char <= 0xfe6f:
		return 2
	case char >= 0xff00 && char <= 0xff60:
		return 2
	case char >= 0xffe0 && char <= 0xffe6:
		return 2
	default:
		return 1
	}
}

func stripANSI(text string) string {
	if !strings.Contains(text, "\x1b[") {
		return text
	}
	var builder strings.Builder
	for index := 0; index < len(text); {
		if text[index] == 0x1b && index+1 < len(text) && text[index+1] == '[' {
			index += 2
			for index < len(text) && !(text[index] >= 'A' && text[index] <= 'Z') && !(text[index] >= 'a' && text[index] <= 'z') {
				index++
			}
			if index < len(text) {
				index++
			}
			continue
		}
		builder.WriteByte(text[index])
		index++
	}
	return builder.String()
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
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return fmt.Errorf("%w: 交互选择需要真实终端", errInvalidCommand)
	}
	state := newPickerState(rows)
	state.labels = labels
	previous, err := term.MakeRaw(int(file.Fd()))
	if err != nil {
		return err
	}
	restore := func() { _ = term.Restore(int(file.Fd()), previous) }

	inputCh, stopInput := startPickerInput(file)
	var cleanupOnce sync.Once
	handingOver := false
	cleanupTerminal := func() {
		cleanupOnce.Do(func() {
			// 先停掉读键协程并等它退出，再把 termios 还给外层 shell/子会话，
			// 杜绝旧实现中后台 file.Read 滞留阻塞、偷走 attach 子会话按键的问题。
			stopInput()
			restore()
			_, _ = io.WriteString(runtime.stdout, "\x1b[0m\x1b[?2004l\x1b[?25h")
			if !handingOver {
				_, _ = io.WriteString(runtime.stdout, "\r\n")
			}
		})
	}
	defer cleanupTerminal()
	_, _ = io.WriteString(runtime.stdout, "\x1b[?2004h\x1b[?25l")

	width, height := terminalSize(runtime.stdout)
	previousLines := []string(nil)
	draw := func() {
		lines, selectedLine := buildPickerFrame(state, labels, width)
		lines, _ = fitPickerFrame(lines, selectedLine, height)
		if previousLines == nil {
			_, _ = io.WriteString(runtime.stdout, "\x1b[2J\x1b[H")
		}
		for index, line := range lines {
			if index < len(previousLines) && previousLines[index] == line {
				continue
			}
			_, _ = fmt.Fprintf(runtime.stdout, "\x1b[%d;1H%s\x1b[K", index+1, line)
		}
		if len(lines) < len(previousLines) {
			_, _ = fmt.Fprintf(runtime.stdout, "\x1b[%d;1H\x1b[J", len(lines)+1)
		}
		previousLines = append(previousLines[:0], lines...)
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

	requestRefresh()
	draw()
	for {
		select {
		case ev, open := <-inputCh:
			if !open || ev.err != nil {
				return nil
			}
			if ev.pasted {
				state.onPasteIgnored()
				draw()
				continue
			}
			if ev.key == "" {
				continue
			}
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
				handingOver = true
				cleanupTerminal()
				_, _ = io.WriteString(runtime.stdout, "\x1b[2J\x1b[H")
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
				previousLines = nil
				draw()
				continue
			}
			confirmExpired := state.expireConfirm(time.Now())
			state.animationFrame++
			headerAnimating := state.headerFrame < len(projectRainbowColors)
			if headerAnimating {
				state.headerFrame++
			}
			if confirmExpired || hasAnimatedSessionRows(state.rows) || headerAnimating {
				draw()
			}
		case <-refreshTicker.C:
			requestRefresh()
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
			if state.confirm != nil && state.confirm.action == pickerClose {
				if current := state.current(); current == nil || sessionRowKey(*current) != state.confirm.rowKey {
					state.clearConfirm()
				}
			}
			draw()
		}
	}
}

// fitPickerFrame 在终端变矮时只渲染一个窗口，保证选中行始终可见，
// 且总行数不超过终端高度，避免绝对定位写穿屏幕导致滚动错乱。
func fitPickerFrame(lines []string, selectedLine int, height int) ([]string, int) {
	if height <= 0 || len(lines) <= height {
		return lines, selectedLine
	}
	const fixedTop = 3
	if height <= fixedTop {
		limit := height
		if limit > len(lines) {
			limit = len(lines)
		}
		return lines[:limit], 0
	}
	available := height - fixedTop
	body := lines[fixedTop:]
	selectedBody := selectedLine - fixedTop
	if selectedBody < 0 {
		selectedBody = 0
	}
	start := selectedBody - available + 1
	if start < 0 {
		start = 0
	}
	if start > len(body)-available {
		start = len(body) - available
	}
	if start < 0 {
		start = 0
	}
	window := append([]string(nil), body[start:start+available]...)
	if start > 0 && len(window) > 0 {
		window[0] = "\x1b[90m  ↑ 上方还有会话\x1b[0m"
	}
	result := append(append([]string(nil), lines[:fixedTop]...), window...)
	return result, fixedTop + (selectedBody - start)
}

func hasAnimatedSessionRows(rows []persistent.SessionRow) bool {
	for _, row := range rows {
		kind := globalSessionState(row).Kind
		if kind == "running" || kind == "waiting" {
			return true
		}
	}
	return false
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
	if file, ok := writer.(*os.File); ok {
		if columns, rows, err := term.GetSize(int(file.Fd())); err == nil && columns > 0 && rows > 0 {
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

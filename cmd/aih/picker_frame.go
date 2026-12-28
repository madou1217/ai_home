package main

import (
	"fmt"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"io"
	"os"
	"strings"
	"time"
)

// 本文件集中承载 aih ss 选择器的第一屏视觉层：
// 参考 OpenFactory 的圆角面板、注意力胶囊、键帽快捷键与 256 色灰阶防偏蓝原则，
// 但严格遵守本仓库约束：不用左侧装饰竖条（只有对称窗口边框）、不做字符扫过/彩虹动画，
// 状态图标固定语义（运行中 Braille 逐帧转圈、等待 ◐、空闲 ○、结束 ✕）；
// 主体按「待你处理 / 运行中 / 空闲 / 已结束」注意力分区渲染为标题内嵌 fieldset 子框（OpenFactory 风格），
// 每个分区内保留项目分组子头与列对齐表头。

type pickerDepth int

const (
	depthNone pickerDepth = iota
	depthBasic
	depth256
	depthTruecolor
)

func detectPickerDepth() pickerDepth {
	if strings.TrimSpace(os.Getenv("NO_COLOR")) != "" {
		return depthNone
	}
	term := strings.ToLower(strings.TrimSpace(os.Getenv("TERM")))
	if term == "dumb" || term == "" {
		return depthNone
	}
	ct := strings.ToLower(os.Getenv("COLORTERM"))
	if ct == "truecolor" || ct == "24bit" {
		return depthTruecolor
	}
	if strings.Contains(term, "256color") {
		return depth256
	}
	return depthBasic
}

type pickerPalette struct {
	depth pickerDepth
}

func (p pickerPalette) fgPrefix(rgb [3]int, c256, c16 int) string {
	switch p.depth {
	case depthTruecolor:
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", rgb[0], rgb[1], rgb[2])
	case depth256:
		return fmt.Sprintf("\x1b[38;5;%dm", c256)
	case depthBasic:
		if c16 == 0 {
			return ""
		}
		return fmt.Sprintf("\x1b[%dm", c16)
	default:
		return ""
	}
}

// bgPrefix 背景色只使用灰阶参数（256 色下调用方只传 232–255 灰阶号），保证暗底色绝不偏蓝。
func (p pickerPalette) bgPrefix(c256 int, r, g, b int) string {
	switch p.depth {
	case depthTruecolor:
		return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
	case depth256:
		return fmt.Sprintf("\x1b[48;5;%dm", c256)
	default:
		return ""
	}
}

func (p pickerPalette) border() string {
	if p.depth == depthNone {
		return "│"
	}
	return p.fgPrefix([3]int{92, 104, 120}, 240, 90) + "│" + "\x1b[39m"
}

func (p pickerPalette) borderRunes(r rune, count int) string {
	if count <= 0 {
		return ""
	}
	s := strings.Repeat(string(r), count)
	if p.depth == depthNone {
		return s
	}
	return p.fgPrefix([3]int{92, 104, 120}, 240, 90) + s + "\x1b[39m"
}

// seg 输出前景色片段并以 39/22 复位前景与粗体（绝不使用 0m 复位，避免抹掉选中行底色）。
func (p pickerPalette) seg(text, fgSGR string, bold bool) string {
	if p.depth == depthNone {
		return text
	}
	prefix := fgSGR
	if bold {
		prefix = "\x1b[1m" + prefix
	}
	if prefix == "" {
		return text
	}
	return prefix + text + "\x1b[22;39m"
}

func (p pickerPalette) dim(text string) string {
	return p.seg(text, p.fgPrefix([3]int{130, 140, 152}, 244, 90), false)
}

// restoreLineBG 在片段结束后只复位粗体/前景/反显并恢复外层行底色，避免 0m 把行底色抹成断层。
func (p pickerPalette) restoreLineBG(bgSGR string) string {
	if p.depth == depthNone {
		return ""
	}
	if bgSGR != "" {
		return "\x1b[22;39;27m" + bgSGR
	}
	return "\x1b[22;39;49;27m"
}

func (p pickerPalette) keycap(key, bgSGR string) string {
	switch p.depth {
	case depthTruecolor, depth256:
		// 236 属灰阶深色底（232–255），在任何 256 色终端都不发蓝。
		bg := p.bgPrefix(236, 46, 52, 60)
		fg := p.fgPrefix([3]int{226, 234, 244}, 252, 97)
		return bg + fg + " " + key + " " + p.restoreLineBG(bgSGR)
	case depthBasic:
		return "\x1b[7m " + key + " \x1b[27m" + bgSGR
	default:
		return "[" + key + "]"
	}
}

func (p pickerPalette) pill(icon, label string, count int, iconSGR string, warnWhenNonZero bool, bgSGR string) string {
	if count <= 0 {
		// 数量为 0 时保持安静（OpenFactory 原则：无事发生不敲锣打鼓）。
		return p.dim(icon + " " + label + " 0")
	}
	text := icon + " " + label + " " + fmt.Sprint(count)
	if p.depth == depth256 || p.depth == depthTruecolor {
		bg := p.bgPrefix(236, 46, 52, 60)
		return bg + " " + iconSGR + text + p.restoreLineBG(bgSGR)
	}
	return p.seg(text, iconSGR, warnWhenNonZero)
}

func (p pickerPalette) providerColor(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "claude":
		return p.fgPrefix([3]int{222, 138, 98}, 215, 33)
	case "codex":
		return p.fgPrefix([3]int{74, 204, 158}, 79, 32)
	case "codebuddy", "codebuddycn":
		return p.fgPrefix([3]int{108, 152, 255}, 111, 34)
	case "gemini", "agy":
		return p.fgPrefix([3]int{96, 165, 250}, 75, 34)
	case "grok":
		return p.fgPrefix([3]int{186, 138, 255}, 141, 35)
	case "qoder", "qodercn":
		return p.fgPrefix([3]int{244, 182, 80}, 214, 33)
	case "opencode":
		return p.fgPrefix([3]int{96, 214, 210}, 80, 36)
	case "kimi":
		return p.fgPrefix([3]int{150, 170, 255}, 147, 34)
	default:
		return p.fgPrefix([3]int{170, 185, 205}, 250, 37)
	}
}

var runningSpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// pickerColumnLayout 是选择器的列宽布局；标题列与最新消息列共享剩余空间。
type pickerColumnLayout struct {
	status   int
	provider int
	account  int
	title    int
	latest   int
	id       int
	updated  int
}

// resolvePickerLayout 在面板内宽内分配列宽：宽屏给足「最新消息」，窄屏按优先级牺牲
// 更新时间 -> 会话ID -> 最新消息/账号，始终保住状态与标题列。
func resolvePickerLayout(width int) pickerColumnLayout {
	if width <= 0 {
		width = 100
	}
	if width > 240 {
		width = 240
	}
	layout := pickerColumnLayout{status: 4, provider: 12, account: 13, id: 8, updated: 5}
	switch {
	case width >= 150:
		layout.latest = 54
		layout.account = 16
	case width >= 125:
		layout.latest = 44
	case width >= 105:
		layout.latest = 36
	case width >= 92:
		layout.latest = 26
	case width >= 80:
		layout.latest = 20
	}

	for {
		if layoutFits(width, layout, 16) {
			break
		}
		switch {
		case layout.updated > 0:
			layout.updated = 0
		case layout.id > 0:
			layout.id = 0
		case layout.latest > 0 && width < 96:
			layout.latest = 0
		case layout.account > 0:
			layout.account = 0
		case layout.latest > 0:
			layout.latest = 0
		case layout.provider > 0:
			layout.provider = 0
		default:
			// 极端窄终端只保留状态 + 标题
			layout = pickerColumnLayout{status: layout.status, title: maxInt(4, width-layout.status-3)}
			return layout
		}
	}
	visibleExtra := 0
	for _, w := range []int{layout.provider, layout.account, layout.latest, layout.id, layout.updated} {
		if w > 0 {
			visibleExtra++
		}
	}
	// 首列 = marker(2) + status，非空单元格总数 = visibleExtra+2（含标题），分隔空格数 = visibleExtra+1。
	fixedCells := 2 + layout.status + layout.provider + layout.account + layout.latest + layout.id + layout.updated
	layout.title = width - fixedCells - (1 + visibleExtra)
	if layout.title < 4 {
		layout.title = 4
	}
	return layout
}

func layoutFits(width int, layout pickerColumnLayout, minTitle int) bool {
	visibleExtra := 0
	for _, w := range []int{layout.provider, layout.account, layout.latest, layout.id, layout.updated} {
		if w > 0 {
			visibleExtra++
		}
	}
	// 首列是 marker(2 列) + status 列，故固定宽要额外包含 marker 的 2 列。
	fixed := 2 + layout.status + layout.provider + layout.account + layout.latest + layout.id + layout.updated
	return fixed+(1+visibleExtra)+minTitle <= width
}

// renderPicker 输出整屏（供测试与非交互调用复用同一帧渲染）。
func renderPicker(output io.Writer, state *pickerState, labels map[string]string) {
	for _, line := range buildPickerLines(state, labels, 100) {
		_, _ = fmt.Fprintf(output, "%s\r\n", line)
	}
}

type pickerFrameGeometry struct {
	pal       pickerPalette
	bodyWidth int
}

func newPickerFrameGeometry(width int) pickerFrameGeometry {
	bodyWidth := width - 6 // 左 "│ " + body + 右 " │" = 4 列，再留 2 列右边距防止触边自动折行
	if bodyWidth < 12 {
		bodyWidth = 12
	}
	return pickerFrameGeometry{pal: pickerPalette{depth: detectPickerDepth()}, bodyWidth: bodyWidth}
}

// wrap 把内容精确铺满面板内宽并包上左右细边框（所有会话行、表头、提示行同一几何）。
func (g pickerFrameGeometry) wrap(content, bgSGR string) string {
	truncated := truncateDisplayPreservingANSI(content, g.bodyWidth)
	used := displayWidth(stripANSI(truncated))
	pad := strings.Repeat(" ", maxInt(0, g.bodyWidth-used))
	inner := truncated + pad
	if bgSGR != "" && g.pal.depth != depthNone {
		inner = bgSGR + inner + "\x1b[0m"
	}
	return g.pal.border() + " " + inner + " " + g.pal.border()
}

func (g pickerFrameGeometry) topBorder() string {
	innerW := g.bodyWidth + 2
	titleStyled := g.pal.borderRunes('─', 1) +
		g.pal.seg(" aih ss", g.pal.fgPrefix([3]int{110, 225, 255}, 51, 36), true) +
		g.pal.seg(" 会话雷达 ", g.pal.fgPrefix([3]int{150, 165, 185}, 247, 37), false)
	titlePlain := " aih ss 会话雷达 "
	fill := innerW - displayWidth(titlePlain) - 1 // 已含前导 "─"
	if fill < 0 {
		fill = 0
	}
	return g.pal.seg("╭", g.pal.fgPrefix([3]int{92, 104, 120}, 240, 90), false) +
		titleStyled + g.pal.borderRunes('─', fill) +
		g.pal.seg("╮", g.pal.fgPrefix([3]int{92, 104, 120}, 240, 90), false)
}

func (g pickerFrameGeometry) bottomBorder() string {
	return g.pal.seg("╰", g.pal.fgPrefix([3]int{92, 104, 120}, 240, 90), false) +
		g.pal.borderRunes('─', g.bodyWidth+2) +
		g.pal.seg("╯", g.pal.fgPrefix([3]int{92, 104, 120}, 240, 90), false)
}

func (g pickerFrameGeometry) sepBorder() string {
	return g.pal.seg("├", g.pal.fgPrefix([3]int{92, 104, 120}, 240, 90), false) +
		g.pal.borderRunes('─', g.bodyWidth+2) +
		g.pal.seg("┤", g.pal.fgPrefix([3]int{92, 104, 120}, 240, 90), false)
}

// attentionLine 顶部注意力汇总行：活跃持久会话（N）+ 各状态胶囊 + 右侧统计/过滤提示。
func (g pickerFrameGeometry) attentionLine(state *pickerState) string {
	var running, waiting, idle, ended int
	base := state.baseVisibleRows()
	for _, row := range base {
		switch globalSessionState(row).Kind {
		case "running":
			running++
		case "waiting":
			waiting++
		case "ended":
			ended++
		default:
			idle++
		}
	}
	p := g.pal
	leftPlain := "活跃持久会话（" + fmt.Sprint(len(base)) + "）"
	if state.filtering || strings.TrimSpace(state.filterQuery) != "" {
		leftPlain = "过滤会话（" + fmt.Sprint(len(state.visibleRows())) + "/" + fmt.Sprint(len(base)) + "）"
	}
	bg := p.bgPrefix(234, 20, 25, 32)
	left := p.seg(leftPlain, p.fgPrefix([3]int{236, 242, 250}, 255, 97), true) +
		"  " +
		p.pill("●", "运行中", running, p.fgPrefix([3]int{74, 222, 128}, 78, 32), true, bg) + " " +
		p.pill("◐", "待你处理", waiting, p.fgPrefix([3]int{251, 191, 36}, 214, 33), true, bg) + " " +
		p.pill("○", "空闲", idle, p.fgPrefix([3]int{148, 205, 255}, 117, 36), false, bg)
	if ended > 0 {
		left += " " + p.pill("✕", "已结束", ended, p.fgPrefix([3]int{180, 130, 140}, 95, 90), false, bg)
	}

	right := ""
	if len(state.visibleRows()) < len(base) {
		right = "显示 " + fmt.Sprint(len(state.visibleRows())) + " / " + fmt.Sprint(len(base)) + " 个会话"
	} else {
		right = "注意力分区 · 2s 后台同步"
	}
	rightStyled := p.dim(right)
	leftW := displayWidth(stripANSI(left))
	rightW := displayWidth(stripANSI(rightStyled))
	gap := g.bodyWidth - leftW - rightW
	if gap < 1 {
		rightStyled = ""
		gap = maxInt(1, g.bodyWidth-leftW)
	}
	content := left + strings.Repeat(" ", gap) + rightStyled
	return g.wrap(content, bg)
}

// actionLine 固定第 3 行：确认态（最高优先）> 过滤输入态 > 键帽快捷键栏。
func (g pickerFrameGeometry) actionLine(state *pickerState) string {
	p := g.pal
	if state.confirm != nil {
		return g.wrap(p.seg("! "+state.confirm.label, p.fgPrefix([3]int{253, 211, 77}, 220, 93), true), p.bgPrefix(235, 42, 36, 18))
	}
	if state.filtering {
		inputWidth := maxInt(4, g.bodyWidth-54)
		visibleQuery := truncateInputTail(state.filterQuery, inputWidth)
		inputPart := p.seg("❯ "+visibleQuery, p.fgPrefix([3]int{110, 235, 255}, 51, 96), true) +
			p.seg("▏", p.fgPrefix([3]int{110, 235, 255}, 51, 96), false)
		ghost := state.filterGhostSuffix()
		if ghost != "" && displayWidth(visibleQuery)+displayWidth(ghost) <= inputWidth {
			inputPart += p.seg(ghost, p.fgPrefix([3]int{105, 150, 170}, 109, 90), false)
		}
		hint := p.dim("  Tab 补全 · Enter 进入 · Esc 清过滤 · Ctrl+U 清空 · ↑↓ 选择")
		return g.wrap(inputPart+hint, p.bgPrefix(235, 24, 32, 40))
	}

	type kv struct{ key, label string }
	full := []kv{{"↑↓", "选择"}, {"Enter", "进入"}, {"/", "过滤"}, {"Space", "展开"}, {"d", "详情"}, {"x", "关闭*"}, {"q", "退出"}}
	short := []kv{{"↑↓", "选择"}, {"Enter", "进入"}, {"/", "过滤"}, {"x", "关闭"}, {"q", "退出"}}
	list := full
	if g.bodyWidth < 100 {
		list = short
	}
	parts := make([]string, 0, len(list))
	for _, item := range list {
		parts = append(parts, p.keycap(item.key, "")+" "+p.seg(item.label, p.fgPrefix([3]int{198, 208, 222}, 250, 37), false))
	}
	content := strings.Join(parts, "  ")
	rightNote := p.dim("* 二次确认防误触")
	if g.bodyWidth >= 110 {
		used := displayWidth(stripANSI(content)) + displayWidth(stripANSI(rightNote))
		if g.bodyWidth-used >= 2 {
			content += strings.Repeat(" ", g.bodyWidth-used) + rightNote
		}
	}
	return g.wrap(content, "")
}

func buildPickerLines(state *pickerState, labels map[string]string, width int) []string {
	lines, _ := buildPickerFrame(state, labels, width)
	return lines
}

func buildPickerFrame(state *pickerState, labels map[string]string, width int) ([]string, int) {
	geo := newPickerFrameGeometry(width)
	visible := state.visibleRows()
	p := geo.pal

	lines := make([]string, 0, len(visible)+24)
	selectedLine := 3
	lines = append(lines, geo.topBorder())
	lines = append(lines, geo.attentionLine(state))
	lines = append(lines, geo.actionLine(state))

	if len(visible) == 0 {
		var emptyText string
		if state.loading {
			emptyText = "正在加载会话…"
		} else if strings.TrimSpace(state.filterQuery) != "" {
			emptyText = "没有匹配「" + truncateDisplay(state.filterQuery, 24) + "」的会话（按 Esc 清除过滤）"
		} else {
			emptyText = "当前没有活跃的持久会话。"
		}
		lines = append(lines, geo.wrap("  "+p.dim(emptyText), ""))
	} else {
		// 内部 fieldset 框：外框内缩进 1 列留白，子框左右各 1px 对称边框，内部表头/行与列严格同宽对齐。
		subBody := geo.bodyWidth - 6
		if subBody < 12 {
			subBody = 12
		}
		subGeo := pickerFrameGeometry{pal: p, bodyWidth: subBody}
		subLayout := resolvePickerLayout(subBody)
		boxLine := func(boxFull string) string { return geo.wrap(" "+boxFull+" ", "") }

		type bucketRun struct {
			start, end int
			rank       int
		}
		var runs []bucketRun
		for i, row := range visible {
			rank := pickerAttentionRank(globalSessionState(row).Kind)
			if len(runs) == 0 || runs[len(runs)-1].rank != rank {
				runs = append(runs, bucketRun{start: i, end: i + 1, rank: rank})
			} else {
				runs[len(runs)-1].end = i + 1
			}
		}

		for _, run := range runs {
			meta := pickerBucketMetaForRank(run.rank, p)
			boxCount := run.end - run.start
			lines = append(lines, boxLine(pickerFieldsetTopBorder(meta, boxCount, subBody+4, p)))
			lines = append(lines, boxLine(formatPickerTableHeader(subLayout, subBody, p)))

			projectCounts := make(map[string]int)
			projectWorking := make(map[string]int)
			for _, row := range visible[run.start:run.end] {
				proj := sessionProjectPath(row)
				projectCounts[proj]++
				if globalSessionState(row).Kind == "running" {
					projectWorking[proj]++
				}
			}

			currentProject := "\x00"
			for vi := run.start; vi < run.end; vi++ {
				row := visible[vi]
				proj := sessionProjectPath(row)
				if proj != currentProject {
					lines = append(lines, boxLine(formatPickerProjectHeader(proj, projectCounts[proj], projectWorking[proj], proj == state.activeProject, subBody, p)))
					currentProject = proj
				}
				if vi == state.selected {
					selectedLine = len(lines)
				}
				depth := 0
				if row.Subagent && state.childCount(row.ParentID) > 0 {
					depth = 1
				}
				hasChildren := state.childCount(row.NativeID) > 0
				lines = append(lines, boxLine(formatPickerRow(row, vi == state.selected, labels, subLayout, subBody, state.animationFrame, depth, hasChildren, state.expanded[strings.TrimSpace(row.NativeID)], state.filterQuery, p)))
			}
			lines = append(lines, boxLine(subGeo.bottomBorder()))
		}
	}

	if state.detail {
		if row := state.current(); row != nil {
			lines = append(lines, geo.wrap(p.seg("详情", p.fgPrefix([3]int{110, 225, 255}, 51, 36), true), p.bgPrefix(234, 20, 25, 32)))
			detailLines := []string{
				"  provider: " + row.Provider,
				"  账号: " + globalSessionAccount(*row, labels),
				"  状态: " + globalSessionStatus(*row),
				"  来源: " + sessionOriginLabel(*row),
				"  最新消息: " + pickerLatestMessage(*row),
				"  路径: " + row.Path,
				fmt.Sprintf("  运行时: socket=%s pane=%s", row.Socket, globalSessionID(*row)),
				"  原生会话 id: " + nonEmptyNativeID(*row),
				"  再按 d 返回列表",
			}
			for _, dl := range detailLines {
				lines = append(lines, geo.wrap(p.seg(dl, p.fgPrefix([3]int{215, 224, 236}, 252, 37), false), ""))
			}
		}
	}
	if state.toast != "" {
		lines = append(lines, geo.wrap(p.seg("● "+state.toast, p.fgPrefix([3]int{120, 230, 220}, 81, 36), false), p.bgPrefix(234, 20, 25, 32)))
	}
	lines = append(lines, geo.bottomBorder())
	return lines, selectedLine
}

type pickerBucketMeta struct {
	icon     string
	title    string
	colorSGR string
}

func pickerBucketMetaForRank(rank int, p pickerPalette) pickerBucketMeta {
	switch rank {
	case 0:
		return pickerBucketMeta{icon: "◐", title: "待你处理", colorSGR: p.fgPrefix([3]int{251, 191, 36}, 214, 33)}
	case 1:
		return pickerBucketMeta{icon: "●", title: "运行中", colorSGR: p.fgPrefix([3]int{74, 222, 128}, 78, 32)}
	case 2:
		return pickerBucketMeta{icon: "○", title: "空闲", colorSGR: p.fgPrefix([3]int{150, 195, 225}, 110, 36)}
	default:
		return pickerBucketMeta{icon: "✕", title: "已结束", colorSGR: p.fgPrefix([3]int{150, 158, 170}, 244, 90)}
	}
}

// pickerFieldsetTopBorder 生成 OpenFactory 式标题内嵌的 fieldset 上边框（宽度精确为 width）：
// ╭─ ◐ 待你处理 ─────────── 2 个 ─╮
func pickerFieldsetTopBorder(meta pickerBucketMeta, count, width int, p pickerPalette) string {
	if width < 12 {
		width = 12
	}
	borderSGR := p.fgPrefix([3]int{92, 104, 120}, 240, 90)
	countText := fmt.Sprint(count) + " 个"
	plainLeft := meta.icon + " " + meta.title
	// 结构：╭ + ─ + " " + plainLeft + " " + 填充 + " " + countText + " " + ─ + ╮
	fixed := 1 + 1 + 1 + displayWidth(plainLeft) + 1 + 1 + displayWidth(countText) + 1 + 1 + 1
	fill := width - fixed
	if fill < 1 {
		fill = 1
	}
	return p.seg("╭", borderSGR, false) +
		p.borderRunes('─', 1) + " " +
		p.seg(meta.icon, meta.colorSGR, true) + " " + p.seg(meta.title, meta.colorSGR, true) + " " +
		p.borderRunes('─', fill) + " " +
		p.dim(countText) + " " +
		p.borderRunes('─', 1) +
		p.seg("╮", borderSGR, false)
}

func nonEmptyNativeID(row persistent.SessionRow) string {
	native := strings.TrimSpace(row.NativeID)
	if native == "" {
		return "(未知)"
	}
	return native
}

func joinCells(cells []string) string {
	parts := make([]string, 0, len(cells))
	for _, c := range cells {
		if c != "" {
			parts = append(parts, c)
		}
	}
	return strings.Join(parts, " ")
}

func formatPickerTableHeader(layout pickerColumnLayout, bodyWidth int, p pickerPalette) string {
	geo := pickerFrameGeometry{pal: p, bodyWidth: bodyWidth}
	hdrStyle := func(s string) string {
		return p.seg(s, p.fgPrefix([3]int{156, 170, 190}, 246, 90), true)
	}
	// marker 列 "  "（选中行 "> "）占位
	cells := []string{hdrStyle("  " + padDisplay("状态", layout.status))}
	if layout.provider > 0 {
		cells = append(cells, hdrStyle(padDisplay("provider", layout.provider)))
	}
	if layout.account > 0 {
		cells = append(cells, hdrStyle(padDisplay("账号", layout.account)))
	}
	cells = append(cells, hdrStyle(padDisplay("会话名称", layout.title)))
	if layout.latest > 0 {
		cells = append(cells, hdrStyle(padDisplay("最新消息", layout.latest)))
	}
	if layout.id > 0 {
		cells = append(cells, hdrStyle(padDisplay("会话ID", layout.id)))
	}
	if layout.updated > 0 {
		cells = append(cells, hdrStyle(padDisplay("更新", layout.updated)))
	}
	return geo.wrap(joinCells(cells), p.bgPrefix(235, 28, 34, 42))
}

func formatPickerProjectHeader(project string, count int, working int, active bool, bodyWidth int, p pickerPalette) string {
	geo := pickerFrameGeometry{pal: p, bodyWidth: bodyWidth}
	dotSGR := p.fgPrefix([3]int{120, 200, 255}, 111, 36)
	if active {
		dotSGR = p.fgPrefix([3]int{110, 235, 255}, 51, 96)
	}
	projectText := truncateDisplay(project, maxInt(8, bodyWidth-20))
	left := p.seg("▸", dotSGR, true) + " " + p.seg(projectText, p.fgPrefix([3]int{160, 225, 255}, 117, 36), active) +
		p.dim("  ("+fmt.Sprint(count)+")")
	right := ""
	if working > 0 {
		right = p.seg("● "+fmt.Sprint(working)+" 运行中", p.fgPrefix([3]int{74, 222, 128}, 78, 32), false)
	}
	leftW := displayWidth(stripANSI(left))
	if right != "" {
		rw := displayWidth(stripANSI(right))
		gap := bodyWidth - leftW - rw
		if gap >= 2 {
			return geo.wrap(left+strings.Repeat(" ", gap)+right, p.bgPrefix(234, 20, 25, 32))
		}
	}
	return geo.wrap(left, p.bgPrefix(234, 20, 25, 32))
}

func formatPickerRow(
	row persistent.SessionRow,
	selected bool,
	labels map[string]string,
	layout pickerColumnLayout,
	bodyWidth int,
	frame int,
	depth int,
	hasChildren bool,
	expanded bool,
	filterQuery string,
	p pickerPalette,
) string {
	geo := pickerFrameGeometry{pal: p, bodyWidth: bodyWidth}
	marker := "  "
	if selected {
		marker = p.seg("> ", p.fgPrefix([3]int{110, 240, 255}, 51, 96), true)
	}
	status := globalSessionState(row)
	icon := statusIcon(status, frame, p)
	statusCell := icon + strings.Repeat(" ", maxInt(0, layout.status-displayWidth(icon)))

	cells := []string{marker + statusCell}
	if layout.provider > 0 {
		cells = append(cells, p.seg(padDisplay(truncateDisplay(row.Provider, layout.provider), layout.provider), p.providerColor(row.Provider), selected))
	}
	if layout.account > 0 {
		acc := padDisplay(truncateDisplay(globalSessionAccount(row, labels), layout.account), layout.account)
		cells = append(cells, p.seg(acc, p.fgPrefix([3]int{170, 185, 205}, 247, 37), false))
	}

	displayTitle := globalSessionTitle(row)
	if depth > 0 {
		prefix := "↳ "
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
	var title string
	if filterQuery != "" || strings.TrimSpace(filterQuery) != "" {
		title = highlightPickerTitleWithPalette(paddedTitle, titleHighlightPositions(plainTitle, filterQuery), selected, p)
	} else {
		fg := p.fgPrefix([3]int{232, 238, 248}, 255, 37)
		title = p.seg(paddedTitle, fg, selected)
	}
	cells = append(cells, title)

	if layout.latest > 0 {
		latestRaw := truncateDisplay(pickerLatestMessage(row), layout.latest)
		latestPadded := padDisplay(latestRaw, layout.latest)
		// 角色前缀着色（我 / AI 一眼区分），正文柔和亮色
		latestStyled := formatLatestMessageCell(latestPadded, p)
		cells = append(cells, latestStyled)
	}
	if layout.id > 0 {
		cells = append(cells, p.seg(padDisplay(truncateDisplay(shortSessionID(row.NativeID), layout.id), layout.id), p.fgPrefix([3]int{130, 145, 165}, 244, 90), false))
	}
	if layout.updated > 0 {
		cells = append(cells, p.seg(padDisplay(truncateDisplay(pickerActivityLabel(row), layout.updated), layout.updated), p.fgPrefix([3]int{150, 165, 185}, 247, 37), false))
	}

	bg := ""
	if selected {
		bg = p.bgPrefix(236, 40, 48, 60) // 236 灰阶底：256 色终端里绝不偏蓝
	}
	return geo.wrap(joinCells(cells), bg)
}

func formatLatestMessageCell(padded string, p pickerPalette) string {
	plain := strings.TrimRight(padded, " ")
	rest := strings.TrimSuffix(padded, plain)
	for _, prefix := range []string{"AI", "我"} {
		if strings.HasPrefix(plain, prefix+" · ") || plain == prefix {
			roleSGR := p.fgPrefix([3]int{110, 225, 255}, 51, 36)
			if prefix == "AI" {
				roleSGR = p.fgPrefix([3]int{120, 220, 160}, 78, 32)
			}
			return p.seg(prefix, roleSGR, false) + p.seg(plain[len(prefix):], p.fgPrefix([3]int{196, 206, 220}, 250, 37), false) + rest
		}
	}
	return p.seg(padded, p.fgPrefix([3]int{180, 192, 210}, 248, 37), false)
}

func highlightPickerTitleWithPalette(plain string, hits map[int]bool, selected bool, p pickerPalette) string {
	if p.depth == depthNone {
		if selected {
			return "\x1b[1m" + plain + "\x1b[0m"
		}
		return plain
	}
	baseSGR := p.fgPrefix([3]int{232, 238, 248}, 255, 37)
	hitSGR := p.fgPrefix([3]int{110, 245, 255}, 51, 96)
	runes := []rune(plain)
	var b strings.Builder
	for i := 0; i < len(runes); {
		isHit := hits[i]
		j := i + 1
		for j < len(runes) && hits[j] == isHit {
			j++
		}
		seg := string(runes[i:j])
		if isHit {
			b.WriteString(p.seg(seg, hitSGR, true))
		} else {
			b.WriteString(p.seg(seg, baseSGR, selected))
		}
		i = j
	}
	return b.String()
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

func statusIcon(status sessionStatus, frame int, p pickerPalette) string {
	switch status.Kind {
	case "running":
		// 仅运行中逐帧 Braille 转圈（120ms 帧率只更新这一格，行 diff 保证其它行零写入）
		icon := runningSpinnerFrames[frame%len(runningSpinnerFrames)]
		return p.seg(icon, p.fgPrefix([3]int{74, 222, 128}, 78, 32), true)
	case "waiting":
		// 等待输入固定 ◐ 琥珀色，不做 ◐◓◑◒ 旋转噪声
		return p.seg("◐", p.fgPrefix([3]int{251, 191, 36}, 214, 33), true)
	case "ended":
		return p.seg("✕", p.fgPrefix([3]int{130, 138, 150}, 95, 90), false)
	default:
		return p.seg("○", p.fgPrefix([3]int{150, 195, 225}, 110, 37), false)
	}
}

func renderPickerPlainOutput(lines []string) string {
	return strings.Join(lines, "\n")
}

// fitPickerFrame 在终端变矮时只渲染一个窗口（固定头部 3 行 + 底部边框钉住），
// 保证选中行始终可见且总行数不超过终端高度。
func fitPickerFrame(lines []string, selectedLine int, height int) ([]string, int) {
	if height <= 0 || len(lines) <= height {
		return lines, selectedLine
	}
	const fixedTop = 3
	if height <= fixedTop+2 || len(lines) <= fixedTop+1 {
		limit := height
		if limit > len(lines) {
			limit = len(lines)
		}
		return lines[:limit], 0
	}

	top := append([]string(nil), lines[:fixedTop]...)
	bottom := lines[len(lines)-1]
	body := lines[fixedTop : len(lines)-1]
	available := height - fixedTop - 1
	if available <= 0 {
		return append(top, bottom), 0
	}
	selectedBody := selectedLine - fixedTop
	if selectedBody < 0 {
		selectedBody = 0
	}
	if selectedBody >= len(body) {
		selectedBody = len(body) - 1
	}
	if selectedBody < 0 {
		selectedBody = 0
	}
	start := selectedBody - available + 1
	if start < 0 {
		start = 0
	}
	maxStart := len(body) - available
	if maxStart < 0 {
		maxStart = 0
	}
	if start > maxStart {
		start = maxStart
	}
	window := append([]string(nil), body[start:start+available]...)

	result := append(top, window...)
	result = append(result, bottom)
	return result, fixedTop + (selectedBody - start)
}

func hasAnimatedSessionRows(rows []persistent.SessionRow) bool {
	// 仅运行中 Braille 转圈需要周期重绘；等待/空闲/结束全部静止，屏幕零写入。
	for _, row := range rows {
		if globalSessionState(row).Kind == "running" {
			return true
		}
	}
	return false
}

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
	layout := pickerColumnLayout{status: 4, provider: 12, account: 13, id: 8, updated: 6}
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
		right = "注意力分区 · 1-9 跳组"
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

// actionLine 固定第 3 行（上下文状态条）：确认态（最高优先）> 过滤输入态 > 速查态 > 当前焦点上下文。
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
	barBG := p.bgPrefix(234, 20, 25, 32)
	if state.help {
		items := []struct{ k, label string }{{"Esc", "返回列表"}, {"?", "关闭速查"}, {"q", "退出"}}
		parts := make([]string, 0, len(items))
		for _, it := range items {
			parts = append(parts, p.keycap(it.k, barBG)+" "+p.seg(it.label, p.fgPrefix([3]int{198, 208, 222}, 250, 37), false))
		}
		left := strings.Join(parts, "  ")
		right := p.dim("过滤态下所有按键仅输入搜索词")
		return g.wrap(joinLeftRight(left, right, g.bodyWidth), barBG)
	}
	left := p.dim("焦点  ") + p.seg("❯ ", p.fgPrefix([3]int{110, 235, 255}, 51, 96), true)
	if row := state.current(); row != nil {
		left += p.seg(truncateDisplay(globalSessionTitle(*row), maxInt(8, g.bodyWidth/2)), p.fgPrefix([3]int{232, 238, 248}, 255, 37), true)
	} else {
		left += p.dim("无选中会话")
	}
	right := p.dim("1-9 跳项目分组 · ? 查看全部键位")
	if row := state.current(); row != nil {
		if fact, ok := state.usageFacts[strings.TrimSpace(row.AccountRef)]; ok {
			right = formatPickerUsageSummary(fact, p)
			if g.bodyWidth >= 120 {
				right += "  " + p.dim("· ? 键位")
			}
		}
	}
	return g.wrap(joinLeftRight(left, right, g.bodyWidth), barBG)
}

func joinLeftRight(left, right string, width int) string {
	leftW := displayWidth(stripANSI(left))
	rightW := displayWidth(stripANSI(right))
	gap := width - leftW - rightW
	if right != "" && gap >= 2 {
		return left + strings.Repeat(" ", gap) + right
	}
	return left
}

type pickerKeyLabel struct{ key, label string }

// actionBarLines 钉在面板底部的键帽动作列（sep 分隔线 + 两行按列宽对齐的键帽网格）。
// 固定返回 3 行，与 bottomBorder 一起构成固定底部 4 行，行 diff 与窗口裁剪数学保持不变。
func (g pickerFrameGeometry) actionBarLines(state *pickerState) []string {
	p := g.pal
	barBG := p.bgPrefix(235, 24, 29, 36)
	rows := [2][]pickerKeyLabel{}
	switch {
	case g.bodyWidth >= 108:
		rows[0] = []pickerKeyLabel{{"↑↓", "移动选择"}, {"Enter", "进入会话"}, {"Space", "展开子项"}, {"d", "详情面板"}, {"/", "过滤搜索"}, {"?", "键位速查"}}
		rows[1] = []pickerKeyLabel{{"c", "复制 ID"}, {"y", "复制命令"}, {"x", "关闭会话*"}, {"X", "清理空闲*"}, {"Esc", "取消/退出"}, {"q", "退出雷达"}}
	case g.bodyWidth >= 64:
		rows[0] = []pickerKeyLabel{{"↑↓", "选择"}, {"Enter", "进入"}, {"/", "过滤"}, {"d", "详情"}}
		rows[1] = []pickerKeyLabel{{"?", "速查"}, {"Space", "展开"}, {"x", "关闭*"}, {"q", "退出"}}
	default:
		rows[0] = []pickerKeyLabel{{"↑↓", "选择"}, {"Enter", "进入"}, {"/", "过滤"}}
		rows[1] = []pickerKeyLabel{{"?", "速查"}, {"x", "关*"}, {"q", "退出"}}
	}

	out := []string{g.sepBorder()}
	labelSGR := p.fgPrefix([3]int{206, 216, 230}, 252, 37)
	for r := 0; r < 2; r++ {
		items := rows[r]
		cols := len(items)
		// colW = (bodyWidth - 列间 gutter) / cols，保证每行总宽恰好铺满 bodyWidth。
		gutter := 2
		colW := (g.bodyWidth - gutter*(cols-1)) / cols
		if colW < 6 {
			colW = 6
		}
		cells := make([]string, 0, cols)
		for _, it := range items {
			kw := displayWidth(it.key) + 2 // keycap 渲染为 " key "（含左右空格）
			budget := colW - kw - 1
			if budget < 0 {
				budget = 0
			}
			label := truncateDisplay(it.label, budget)
			labelStyled := p.seg(label, labelSGR, false)
			cell := p.keycap(it.key, barBG) + " " + labelStyled
			used := kw + 1 + displayWidth(label)
			if used < colW {
				cell += strings.Repeat(" ", colW-used)
			}
			cells = append(cells, cell)
		}
		content := strings.Join(cells, strings.Repeat(" ", gutter))
		out = append(out, g.wrap(content, barBG))
	}
	return out
}

type pickerHelpGroup struct {
	title string
	items []pickerKeyLabel
}

// helpLines ? 键打开的速查主体（放入与列表一致的 fieldset 圆角子框，键帽列与说明列严格对齐）。
func (g pickerFrameGeometry) helpLines() []string {
	p := g.pal
	subBody := g.bodyWidth - 6
	if subBody < 12 {
		subBody = 12
	}
	subGeo := pickerFrameGeometry{pal: p, bodyWidth: subBody}
	boxLine := func(boxFull string) string { return g.wrap(" "+boxFull+" ", "") }

	groups := []pickerHelpGroup{
		{title: "移动与查看", items: []pickerKeyLabel{
			{"↑ / k", "上移选中行"}, {"↓ / j", "下移选中行"},
			{"Enter", "进入并附着到该会话"}, {"Space", "展开 / 收起子代理"},
			{"d", "展开 / 收起详情信息"}, {"1-9", "跳到第 1-9 个项目分组"},
		}},
		{title: "过滤与补全", items: []pickerKeyLabel{
			{"/", "开启即时过滤（Ctrl+K 同效）"}, {"Tab", "循环补全下一个候选"},
			{"Shift+Tab", "循环补全上一个候选"}, {"Esc", "过滤态清空条件并退出过滤"},
			{"Ctrl+U", "清空当前搜索词"}, {"Enter", "过滤态下直接进入选中项"},
		}},
		{title: "复制与防误触关闭", items: []pickerKeyLabel{
			{"c", "复制原生会话 ID（无则 tmux 名）"}, {"y", "复制 aih resume 恢复命令"},
			{"x", "关闭选中会话（再按一次确认）"}, {"X", "批量清理空闲/结束（再按确认）"},
			{"Esc", "确认态取消关闭，不改任何数据"}, {"q", "普通 / 确认态立即退出"},
		}},
		{title: "界面与帮助", items: []pickerKeyLabel{
			{"?", "打开 / 关闭本速查面板"}, {"Esc", "关闭本速查面板返回列表"},
			{"Ctrl+C", "任意状态立即退出选择器"},
		}},
	}

	meta := pickerBucketMeta{icon: "?", title: "快捷键速查", colorSGR: p.fgPrefix([3]int{110, 225, 255}, 51, 36)}
	total := 0
	for _, gr := range groups {
		total += len(gr.items)
	}
	lines := []string{boxLine(pickerFieldsetTopBorder(meta, total, "", subBody+4, p))}
	keyColW := 12
	if subBody < 56 {
		keyColW = 11
	}
	if subBody >= 88 {
		colW := (subBody - 2) / 2
		rightColW := subBody - colW - 2
		leftRows := buildHelpColumn(groups[0:2], colW, keyColW, p)
		rightRows := buildHelpColumn(groups[2:4], rightColW, keyColW, p)
		maxRows := maxInt(len(leftRows), len(rightRows))
		for i := 0; i < maxRows; i++ {
			l, r := "", ""
			if i < len(leftRows) {
				l = leftRows[i]
			}
			if i < len(rightRows) {
				r = rightRows[i]
			}
			combined := padStyledCells(l, colW) + "  " + padStyledCells(r, rightColW)
			lines = append(lines, boxLine(subGeo.wrap(combined, "")))
		}
	} else {
		for gi, gr := range groups {
			lines = append(lines, boxLine(subGeo.wrap("  "+p.seg(gr.title, p.fgPrefix([3]int{160, 225, 255}, 117, 36), true), p.bgPrefix(234, 20, 25, 32))))
			for _, it := range gr.items {
				lines = append(lines, boxLine(subGeo.wrap("  "+formatHelpItem(it, subBody-2, keyColW, p), "")))
			}
			if gi < len(groups)-1 {
				lines = append(lines, boxLine(subGeo.wrap("", "")))
			}
		}
	}
	lines = append(lines, boxLine(subGeo.bottomBorder()))
	return lines
}

func formatHelpItem(it pickerKeyLabel, colW, keyColW int, p pickerPalette) string {
	keyText := truncateDisplay(it.key, keyColW-2)
	keycapStr := p.keycap(keyText, "")
	kw := displayWidth(keyText) + 2
	padAfterKey := keyColW - kw
	if padAfterKey < 1 {
		padAfterKey = 1
	}
	descBudget := colW - keyColW - 2
	if descBudget < 2 {
		descBudget = 2
	}
	return keycapStr + strings.Repeat(" ", padAfterKey) + p.seg(truncateDisplay(it.label, descBudget), p.fgPrefix([3]int{214, 224, 238}, 252, 37), false)
}

func buildHelpColumn(groups []pickerHelpGroup, colW, keyColW int, p pickerPalette) []string {
	out := make([]string, 0, 16)
	for gi, gr := range groups {
		out = append(out, "  "+p.seg(gr.title, p.fgPrefix([3]int{160, 225, 255}, 117, 36), true))
		for _, it := range gr.items {
			out = append(out, "  "+formatHelpItem(it, colW-2, keyColW, p))
		}
		if gi < len(groups)-1 {
			out = append(out, "")
		}
	}
	return out
}

func padStyledCells(s string, w int) string {
	if w <= 0 {
		return ""
	}
	trunc := truncateDisplayPreservingANSI(s, w)
	used := displayWidth(stripANSI(trunc))
	if used < w {
		return trunc + strings.Repeat(" ", w-used)
	}
	return trunc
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

	if state.help {
		lines = append(lines, geo.helpLines()...)
		for _, line := range geo.actionBarLines(state) {
			lines = append(lines, line)
		}
		lines = append(lines, geo.bottomBorder())
		return lines, selectedLine
	}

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

		ordByProj := make(map[string]int)
		for _, row := range visible {
			proj := sessionProjectPath(row)
			if _, ok := ordByProj[proj]; !ok {
				ordByProj[proj] = len(ordByProj) + 1
			}
		}

		for _, run := range runs {
			meta := pickerBucketMetaForRank(run.rank, p)
			boxCount := run.end - run.start
			quietNote := ""
			if run.rank == 2 {
				quietCount := 0
				for _, row := range visible[run.start:run.end] {
					if _, ok := pickerQuietDuration(row); ok {
						quietCount++
					}
				}
				if quietCount > 0 {
					quietNote = fmt.Sprint(quietCount) + " 安静"
				}
			}
			lines = append(lines, boxLine(pickerFieldsetTopBorder(meta, boxCount, quietNote, subBody+4, p)))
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
					lines = append(lines, boxLine(formatPickerProjectHeader(proj, projectCounts[proj], projectWorking[proj], proj == state.activeProject, subBody, p, ordByProj[proj])))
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
			lines = append(lines, geo.wrap("  "+p.dim("最近动态"), p.bgPrefix(234, 20, 25, 32)))
			for _, ev := range pickerDetailEvents(*row) {
				lines = append(lines, geo.wrap(formatPickerEventLine(ev, geo.bodyWidth, p), ""))
			}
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
			if fact, ok := state.usageFacts[strings.TrimSpace(row.AccountRef)]; ok {
				qLine := "  额度余量: " + fact.label + " 余 " + fmt.Sprintf("%.0f", fact.remainPct) + "%"
				lines = append(lines, geo.wrap(p.seg(qLine, p.fgPrefix([3]int{176, 210, 200}, 114, 36), false), ""))
			}
		}
	}
	if state.toast != "" {
		lines = append(lines, geo.wrap(p.seg("● "+state.toast, p.fgPrefix([3]int{120, 230, 220}, 81, 36), false), p.bgPrefix(234, 20, 25, 32)))
	}
	for _, line := range geo.actionBarLines(state) {
		lines = append(lines, line)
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
const pickerQuietAfter = 15 * time.Minute

// pickerQuietDuration 返回空闲会话的未活动时长；仅 Kind=idle 且有有效时间戳时返回 true。
func pickerQuietDuration(row persistent.SessionRow) (time.Duration, bool) {
	if globalSessionState(row).Kind != "idle" {
		return 0, false
	}
	millis := sessionActivityMillis(row)
	if millis <= 0 {
		return 0, false
	}
	since := time.Since(time.UnixMilli(millis))
	if since < pickerQuietAfter {
		return 0, false
	}
	return since, true
}

func quietDurationLabel(since time.Duration) string {
	mins := int(since.Minutes())
	if mins < 60 {
		return fmt.Sprint(mins) + "分"
	}
	hours := int(since.Hours())
	if hours < 24 {
		return fmt.Sprint(hours) + "时"
	}
	return fmt.Sprint(hours/24) + "天"
}

// pickerFieldsetTopBorder 生成 OpenFactory 式标题内嵌的 fieldset 上边框（宽度精确为 width）。
func pickerFieldsetTopBorder(meta pickerBucketMeta, count int, extraNote string, width int, p pickerPalette) string {
	if width < 12 {
		width = 12
	}
	borderSGR := p.fgPrefix([3]int{92, 104, 120}, 240, 90)
	countText := fmt.Sprint(count) + " 个"
	if extraNote != "" {
		countText += " · " + extraNote
	}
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

type pickerDetailEvent struct {
	icon     string
	iconSGR  string
	label    string
	labelSGR string
	summary  string
	when     string
}

// relativeTimeLabel 仅用于展示层相对时间文案。
func relativeTimeLabel(ms int64, now time.Time) string {
	if ms <= 0 {
		return "-"
	}
	if ms < 1_000_000_000_000 {
		ms *= 1000 // 兼容秒级时间戳输入
	}
	d := now.Sub(time.UnixMilli(ms))
	if d < time.Minute {
		return "刚刚"
	}
	if d < time.Hour {
		return fmt.Sprint(int(d.Minutes())) + " 分钟前"
	}
	if d < 24*time.Hour {
		return fmt.Sprint(int(d.Hours())) + " 小时前"
	}
	if d < 48*time.Hour {
		return "昨天"
	}
	return time.UnixMilli(ms).Format("01-02")
}

// pickerDetailEvents 只用行内现有真实字段组装「最近动态」行（不虚构历史事件）。
func pickerDetailEvents(row persistent.SessionRow) []pickerDetailEvent {
	now := time.Now()
	p := pickerPalette{depth: detectPickerDepth()}
	events := make([]pickerDetailEvent, 0, 3)

	if msg := strings.TrimSpace(row.LastMessage); msg != "" {
		summary := strings.Join(strings.Fields(msg), " ")
		icon, label, iconSGR, labelSGR := "✓", "最新消息", p.fgPrefix([3]int{74, 222, 128}, 78, 32), p.fgPrefix([3]int{120, 225, 165}, 78, 32)
		role := strings.TrimSpace(row.LastMessageRole)
		switch {
		case role == "我":
			icon, label = "▸", "用户输入"
			iconSGR = p.fgPrefix([3]int{110, 225, 255}, 51, 36)
			labelSGR = p.fgPrefix([3]int{110, 225, 255}, 51, 36)
		case role == "AI":
			icon, label = "✓", "AI 回复"
			if globalSessionState(row).Kind == "running" {
				icon = "●"
			}
		case role != "":
			icon, label = "·", truncateDisplay(role, 5)+"消息"
			iconSGR = p.fgPrefix([3]int{160, 185, 215}, 111, 36)
			labelSGR = p.fgPrefix([3]int{180, 200, 225}, 111, 36)
		}
		ms := row.LastMessageAtMS
		if ms <= 0 {
			ms = sessionActivityMillis(row)
		}
		events = append(events, pickerDetailEvent{icon: icon, iconSGR: iconSGR, label: label, labelSGR: labelSGR, summary: summary, when: relativeTimeLabel(ms, now)})
	}

	st := globalSessionState(row)
	icon, iconSGR := "○", p.fgPrefix([3]int{150, 195, 225}, 110, 36)
	switch st.Kind {
	case "running":
		icon, iconSGR = "●", p.fgPrefix([3]int{74, 222, 128}, 78, 32)
	case "waiting":
		icon, iconSGR = "◐", p.fgPrefix([3]int{251, 191, 36}, 214, 33)
	case "ended":
		icon, iconSGR = "✕", p.fgPrefix([3]int{150, 158, 170}, 244, 90)
	}
	win := strings.TrimSpace(row.WindowName)
	if win == "" {
		win = strings.TrimSpace(row.Name)
	}
	srcSummary := sessionOriginLabel(row)
	if win != "" {
		srcSummary += " · 窗口 " + win
	}
	events = append(events, pickerDetailEvent{
		icon: icon, iconSGR: iconSGR, label: st.Label,
		labelSGR: p.fgPrefix([3]int{210, 222, 236}, 252, 37),
		summary:  srcSummary, when: relativeTimeLabel(sessionActivityMillis(row), now),
	})

	if createdMs := persistent.CreatedAtMillis(row); createdMs > 0 {
		events = append(events, pickerDetailEvent{
			icon: "○", iconSGR: p.fgPrefix([3]int{140, 152, 168}, 244, 90), label: "会话创建",
			labelSGR: p.fgPrefix([3]int{175, 188, 205}, 247, 37),
			summary:  "启动于 " + time.UnixMilli(createdMs).Format("01-02 15:04"),
			when:     relativeTimeLabel(createdMs, now),
		})
	}
	return events
}

func formatPickerEventLine(ev pickerDetailEvent, bodyWidth int, p pickerPalette) string {
	const labelW = 10
	whenW := displayWidth(ev.when)
	budgetLeft := bodyWidth - whenW - 2
	if budgetLeft < 6 {
		budgetLeft = 6
	}
	left := p.seg(ev.icon, ev.iconSGR, true) + "  " +
		p.seg(padDisplay(ev.label, labelW), ev.labelSGR, true) + "  " +
		p.seg(ev.summary, p.fgPrefix([3]int{196, 206, 220}, 250, 37), false)
	left = truncateDisplayPreservingANSI(left, budgetLeft)
	leftW := displayWidth(stripANSI(left))
	spaces := bodyWidth - 2 - leftW - whenW
	if spaces < 1 {
		spaces = 1
	}
	return "  " + left + strings.Repeat(" ", spaces) + p.dim(ev.when)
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

func formatPickerProjectHeader(project string, count int, working int, active bool, bodyWidth int, p pickerPalette, ordinal int) string {
	geo := pickerFrameGeometry{pal: p, bodyWidth: bodyWidth}
	dotSGR := p.fgPrefix([3]int{120, 200, 255}, 111, 36)
	if active {
		dotSGR = p.fgPrefix([3]int{110, 235, 255}, 51, 96)
	}
	ordPrefix := ""
	ordExtra := 0
	if ordinal >= 1 && ordinal <= 9 {
		bgHdr := p.bgPrefix(234, 20, 25, 32)
		ordPrefix = p.keycap(fmt.Sprint(ordinal), bgHdr) + " "
		ordExtra = displayWidth(fmt.Sprint(ordinal)) + 4
	}
	projectText := truncateDisplay(project, maxInt(8, bodyWidth-20-ordExtra))
	left := ordPrefix + p.seg("▸", dotSGR, true) + " " + p.seg(projectText, p.fgPrefix([3]int{160, 225, 255}, 117, 36), active) +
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
	quietSince, isQuiet := pickerQuietDuration(row)
	icon := statusIcon(status, frame, p)
	if isQuiet && !selected {
		icon = p.seg("○", p.fgPrefix([3]int{122, 136, 152}, 242, 90), false)
	}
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
		if isQuiet && !selected {
			fg = p.fgPrefix([3]int{152, 162, 176}, 246, 90)
		}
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
		if isQuiet {
			qLabel := quietDurationLabel(quietSince)
			qSGR := p.fgPrefix([3]int{178, 158, 122}, 180, 90)
			if selected {
				qSGR = p.fgPrefix([3]int{251, 191, 36}, 214, 33)
			}
			cells = append(cells, p.seg(padDisplay(truncateDisplay(qLabel, layout.updated), layout.updated), qSGR, selected))
		} else {
			cells = append(cells, p.seg(padDisplay(truncateDisplay(pickerActivityLabel(row), layout.updated), layout.updated), p.fgPrefix([3]int{150, 165, 185}, 247, 37), false))
		}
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

// fitPickerFrame 在终端变矮时只渲染一个窗口（固定头部 fixedTop 行 + 底部 fixedBottom 行钉住），
// 保证选中行始终可见、底部键帽栏与下边框常驻且总行数不超过终端高度。
func fitPickerFrame(lines []string, selectedLine int, height int, fixedTop int, fixedBottom int) ([]string, int) {
	if height <= 0 || len(lines) <= height {
		return lines, selectedLine
	}
	if fixedTop < 0 {
		fixedTop = 0
	}
	if fixedBottom < 0 {
		fixedBottom = 0
	}
	if fixedTop+fixedBottom >= height || fixedTop+fixedBottom > len(lines) {
		limit := height
		if limit > len(lines) {
			limit = len(lines)
		}
		return lines[:limit], 0
	}

	top := append([]string(nil), lines[:fixedTop]...)
	bottom := append([]string(nil), lines[len(lines)-fixedBottom:]...)
	body := lines[fixedTop : len(lines)-fixedBottom]
	available := height - fixedTop - fixedBottom
	if available <= 0 {
		return append(top, bottom...), 0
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
	result = append(result, bottom...)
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

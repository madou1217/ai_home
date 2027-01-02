package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"time"
)

// of_transition.go：全站零屏闪页面切换引擎与「AI HOME」流光扫影动态 Banner 加载舞台。
//
// 根治屏闪的双重机制：
//   1. Alt-Screen 租约保持（ofHoldAltScreen / ofAdoptOrHoldAltScreen）：
//      在跨视图切换期间绝不发出 `\x1b[?1049l` 退回主屏，也绝不发出 `\x1b[2J` 白屏清空，
//      仅在用户真正按 q / Esc / Ctrl+C 离开 aih 时统一清屏退屏（零残影）。
//   2. 同步原子帧输出（\x1b[?2026h ... \x1b[?2026l）+ 28fps「AI HOME」流光动态加载页：
//      点击顶部任意导航标签的瞬间，目标标签下划线 ━━━ 立即就位，居中舞台以 3D 立体
//      「AI HOME」Banner 呈现温润青瓷/极光流光扫影与呼吸青瓷流云波，直至目标视图加载完成
//      并在首次 Draw() 中原子接管（ofCompleteActiveTransition），全程 0ms 黑闪、0% 暴露旧终端。

const (
	ofTransitionFrameInterval = 36 * time.Millisecond
	ofTransitionMinHold       = 260 * time.Millisecond
)

type ofTransitionSession struct {
	mu         sync.Mutex
	output     io.Writer
	req        ofNavRequest
	started    time.Time
	stopCh     chan struct{}
	doneCh     chan struct{}
	stopped    bool
	completing bool
}

var (
	ofActiveTransMu sync.Mutex
	ofActiveTrans   *ofTransitionSession
)

func ofIsTransitionActive() bool {
	ofActiveTransMu.Lock()
	active := ofActiveTrans != nil
	ofActiveTransMu.Unlock()
	return active
}

// ofTransitionMeta 根据目标导航请求解析优雅的中文标题、英文副标与活跃顶栏匹配信息。
func ofTransitionMeta(req ofNavRequest) (view ofViewID, pageTag, titleCN, titleEN, statusHint string) {
	view = req.View
	switch req.View {
	case ofViewHome, "":
		return ofViewHome, "概览", "智枢总台 · 概览", "CONTROL PLANE", "正在同步账号池、实时出口与活跃会话…"
	case ofViewAccounts:
		sub := "正在读取全量账号额度与运行态…"
		if req.Provider != "" {
			sub = fmt.Sprintf("正在加载 %s 账号池与额度窗口…", ofBrandOf(req.Provider).name)
		}
		return ofViewAccounts, "账号", "账号池管理", "ACCOUNTS", sub
	case ofViewSessions:
		return ofViewSessions, "会话", "受管持久会话", "SESSIONS", "正在扫描活跃终端与受管会话…"
	case ofViewUsage:
		return ofViewUsage, "用量", "模型用量与成本分析", "USAGE ANALYTICS", "正在聚合 7 日 Token 趋势与模型消耗…"
	case ofViewModels:
		return ofViewModels, "模型", "模型目录与能力矩阵", "MODEL CATALOG", "正在同步上游模型目录与可用通道…"
	case ofViewApps:
		return ofViewApps, "应用", "应用与代理看台", "APP DESK", "正在探测本机受管进程与代理车道…"
	case ofViewServers:
		return ofViewServers, "Server", "Server 集群配置", "SERVERS", "正在读取已配置控制面与连接状态…"
	case ofViewDoctor:
		return ofViewDoctor, "诊断", "系统健康诊断", "SYSTEM DOCTOR", "正在执行环境、投影与网关自检…"
	case ofViewResume:
		return ofViewResume, "续聊", "历史会话续聊", "SESSION RESUME", "正在索引跨厂商历史对话脉络…"
	case ofViewCommands:
		return ofViewCommands, "命令", "全站命令索引", "COMMAND PALETTE", "正在展开全站命令与工作台目录…"
	case ofViewCommand:
		if len(req.Args) > 0 {
			switch strings.ToLower(req.Args[0]) {
			case "proxy":
				return ofViewCommand, "代理池", "代理出口池与链路追踪", "EGRESS POOL", "正在读取实时节点延迟、吞吐与代理连接…"
			case "todo", "todolist":
				return ofViewCommand, "待办", "待办清单 TodoList", "TODOLIST SYNC", "正在同步宿主机共享待办与 WebUI 分组…"
			case "clip":
				return ofViewCommand, "剪贴板", "剪贴板工作台", "CLIPBOARD STUDIO", "正在加载历史记录与时间溯源索引…"
			case "mcp":
				return ofViewCommand, "MCP 服务", "原生 MCP 投影目录", "MCP REGISTRY", "正在检查托管 MCP 服务与传输状态…"
			case "skill":
				return ofViewCommand, "Skill 技能", "原生 Skill 技能目录", "SKILL REGISTRY", "正在加载已安装与可用技能清单…"
			case "plugin":
				return ofViewCommand, "插件管理", "插件宿主运行时", "PLUGIN HOST", "正在查询网关插件状态与健康探针…"
			case "backup":
				return ofViewCommand, "远程备份", "远程灾备与快照", "BACKUP STUDIO", "正在读取灾备目标与最新快照状态…"
			case "limits":
				return ofViewCommand, "并发与限流", "网关并发与限流配额", "RATE LIMITS", "正在读取全局与厂商级并发策略…"
			case "client-keys", "apikeys":
				return ofViewCommand, "客户端密钥", "网关客户端密钥", "CLIENT KEYS", "正在读取客户端 API 密钥与限额…"
			case "failure-policy":
				return ofViewCommand, "故障策略", "上游故障语义与路由策略", "FAILURE POLICY", "正在加载上游故障分类与退避规则…"
			case "server":
				return ofViewCommand, "Server 配置", "网关运行时配置", "SERVER CONFIG", "正在读取本机网关运行时参数…"
			case "provider":
				return ofViewCommand, "Provider 能力", "Provider 能力与边界", "PROVIDERS", "正在汇总各厂商运行态能力矩阵…"
			}
		}
	}
	return ofViewCommand, "", "AI HOME 工作台", "WORKSPACE", "正在准备视图与实时数据…"
}

// ofPrepareNavTransition 在旧视图关闭 terminal 之前抢先锁定 Alt-Screen 并立即启动动态 AI HOME 加载页，
// 从而连首次从独立命令（如 `aih ls` / `aih clip` / `aih todo`）点击顶栏切换都 100% 零屏闪。
func ofPrepareNavTransition(output io.Writer, req ofNavRequest) {
	if output == nil || !terminalWriterIsTTY(output) {
		return
	}
	ofHoldPendingAltScreen(output)
	ofStartTransition(output, req)
}

// ofEnsureTransitionRunning 若当前尚未运行过渡页则立即启动（并发安全）。
func ofEnsureTransitionRunning(output io.Writer, req ofNavRequest) {
	ofActiveTransMu.Lock()
	active := ofActiveTrans != nil
	ofActiveTransMu.Unlock()
	if !active {
		ofStartTransition(output, req)
	}
}

// ofStartTransition 在当前已锁定的 Alt-Screen 内启动 28fps 流光动态「AI HOME」过渡页。
func ofStartTransition(output io.Writer, req ofNavRequest) {
	if output == nil || !terminalWriterIsTTY(output) {
		return
	}
	ofStopActiveTransitionImmediate()
	ofClearActiveGraphics(output)

	sess := &ofTransitionSession{
		output:  output,
		req:     req,
		started: time.Now(),
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}

	ofActiveTransMu.Lock()
	ofActiveTrans = sess
	ofActiveTransMu.Unlock()

	// 先同步绘出第 0 帧，确保调用方返回前屏幕已经切入 AI HOME 加载舞台（零空白帧）。
	sess.paintFrame(0)

	go func() {
		defer close(sess.doneCh)
		if !terminalMotionEnabled() {
			<-sess.stopCh
			return
		}
		ticker := time.NewTicker(ofTransitionFrameInterval)
		defer ticker.Stop()
		frame := 1
		for {
			select {
			case <-sess.stopCh:
				return
			case <-ticker.C:
				sess.paintFrame(frame)
				frame++
			}
		}
	}()
}

// ofCompleteActiveTransition 由目标视图首次 terminalScreen.Draw() 自动触发：
// 确保过渡动效至少完成一次从容优雅的流光扫影（~260ms），随后同步停止动画协程，让首帧原子接管。
// 在整个过渡驻留期间保持 ofIsTransitionActive()==true，确保鼠标误点全部静默丢弃不穿透。
func ofCompleteActiveTransition() {
	ofActiveTransMu.Lock()
	sess := ofActiveTrans
	if sess == nil || sess.completing {
		ofActiveTransMu.Unlock()
		return
	}
	sess.completing = true
	ofActiveTransMu.Unlock()

	if terminalMotionEnabled() {
		if remain := ofTransitionMinHold - time.Since(sess.started); remain > 0 && remain <= ofTransitionMinHold {
			time.Sleep(remain)
		}
	}
	sess.stop()

	ofActiveTransMu.Lock()
	if ofActiveTrans == sess {
		ofActiveTrans = nil
	}
	ofActiveTransMu.Unlock()
}

// ofStopActiveTransitionImmediate 立即终止任何活跃过渡动画（用于退出、报错或切入静态输出前）。
func ofStopActiveTransitionImmediate() {
	ofActiveTransMu.Lock()
	sess := ofActiveTrans
	ofActiveTrans = nil
	ofActiveTransMu.Unlock()
	if sess != nil {
		sess.stop()
	}
}

func (t *ofTransitionSession) stop() {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	close(t.stopCh)
	t.mu.Unlock()
	<-t.doneCh
}

func (t *ofTransitionSession) paintFrame(frame int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return
	}
	width, height := terminalSize(t.output)
	if width < 24 || height < 8 {
		return
	}
	lines := renderOFTransitionFrame(width, height, t.req, frame)
	var body strings.Builder
	body.WriteString("\x1b[?2026h\x1b[?25l")
	maxRows := minInt(len(lines), height)
	for i := 0; i < maxRows; i++ {
		cell := ofCut(terminalCellText(lines[i]), maxInt(0, width-1))
		fmt.Fprintf(&body, "\x1b[%d;1H\x1b[0m%s\x1b[0m\x1b[K", i+1, cell)
	}
	for i := maxRows; i < height; i++ {
		fmt.Fprintf(&body, "\x1b[%d;1H\x1b[0m\x1b[K", i+1)
	}
	body.WriteString("\x1b[?2026l")
	_ = ofTermWrite(t.output, body.String())
}

// renderAnimatedHeroLogo 渲染带斜向流光扫影（Glaze Sheen）的 3D 立体「AI HOME」艺术字。
// 浅色终端如汝窑天青釉面掠过晨光；深色终端如极光棱镜掠过银白星芒，克制高级且绝对稳定。
func renderAnimatedHeroLogo(p pickerPalette, art []string, phase float64) []string {
	var c0, c1, c2, bevel0, bevel1, sheenRGB, bevelSheen [3]int
	if p.lightBG {
		// 宋瓷天青墨韵 + 温润珍珠天青扫光
		c0 = [3]int{12, 74, 110}
		c1 = [3]int{15, 118, 110}
		c2 = [3]int{55, 48, 163}
		bevel0 = [3]int{148, 163, 184}
		bevel1 = [3]int{129, 140, 248}
		sheenRGB = [3]int{14, 165, 233}
		bevelSheen = [3]int{56, 189, 248}
	} else {
		// 暗底极光棱镜 + 柔亮星白扫光
		c0 = [3]int{34, 211, 238}
		c1 = [3]int{129, 140, 248}
		c2 = [3]int{244, 114, 182}
		bevel0 = [3]int{56, 86, 128}
		bevel1 = [3]int{109, 68, 148}
		sheenRGB = [3]int{236, 254, 255}
		bevelSheen = [3]int{165, 243, 252}
	}

	// 斜向扫光波心从 -0.25 柔和滑过 1.35，循环往复（周期 ~1.25s）
	sweepPos := math.Mod(phase*0.82, 1.65) - 0.30
	const sigma = 0.14

	out := make([]string, len(art))
	rows := maxInt(1, len(art))
	for r, line := range art {
		runes := []rune(line)
		cols := maxInt(1, len(runes))
		var sb strings.Builder
		for c, ch := range runes {
			if ch == ' ' {
				sb.WriteByte(' ')
				continue
			}
			diag := (float64(c)/float64(cols))*0.82 + (float64(r)/float64(rows))*0.18
			dist := diag - sweepPos
			glow := math.Exp(-(dist * dist) / (2 * sigma * sigma))

			var rgb [3]int
			bold := false
			switch ch {
			case '█', '▀', '▄':
				base := ofLerp3RGB(c0, c1, c2, diag)
				mixAmt := glow * 0.68
				if p.lightBG {
					mixAmt = glow * 0.58
				}
				rgb = mixRGB(base, sheenRGB, mixAmt)
				bold = true
			default:
				base := ofLerp3RGB(bevel0, bevel1, bevel1, diag)
				rgb = mixRGB(base, bevelSheen, glow*0.55)
			}
			if p.depth == depthTruecolor {
				if bold {
					sb.WriteString(fmt.Sprintf("\x1b[1;38;2;%d;%d;%dm%c\x1b[0m", rgb[0], rgb[1], rgb[2], ch))
				} else {
					sb.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm%c\x1b[0m", rgb[0], rgb[1], rgb[2], ch))
				}
			} else {
				sb.WriteString(ofInk(p, string(ch), rgb))
			}
		}
		out[r] = sb.String()
	}
	return out
}

// renderCeladonWaveRibbon 渲染居中呼吸感「青瓷流云」微光轨迹（优雅来回滑动，绝不躁动）。
func renderCeladonWaveRibbon(p pickerPalette, trackW int, phase float64) string {
	if trackW < 12 {
		trackW = 12
	}
	// 柔和余弦往返 [0, 1]
	u := 0.5 - 0.5*math.Cos(phase*2.1)
	center := u * float64(trackW-1)
	accentA := [3]int{15, 118, 110}
	accentB := [3]int{55, 48, 163}
	if !p.lightBG {
		accentA = [3]int{34, 211, 238}
		accentB = [3]int{129, 140, 248}
	}
	lineBase := ofLineRGB(p)

	var sb strings.Builder
	for i := 0; i < trackW; i++ {
		d := math.Abs(float64(i) - center)
		t := float64(i) / float64(maxInt(1, trackW-1))
		glowCol := mixRGB(accentA, accentB, t)
		switch {
		case d < 0.65:
			sb.WriteString(ofBold(p, ofInk(p, "◈", glowCol)))
		case d < 2.2:
			sb.WriteString(ofInk(p, "━", glowCol))
		case d < 4.5:
			fade := mixRGB(lineBase, glowCol, 0.55)
			sb.WriteString(ofRaw(p, "━", fade))
		case d < 7.2:
			fade := mixRGB(lineBase, glowCol, 0.28)
			sb.WriteString(ofRaw(p, "─", fade))
		default:
			sb.WriteString(ofRaw(p, "─", lineBase))
		}
	}
	return sb.String()
}

func ofCenterInWidth(content string, width int) string {
	cw := ofSize(content)
	if cw >= width {
		return ofCut(content, width)
	}
	padL := (width - cw) / 2
	return strings.Repeat(" ", padL) + content
}

func renderOFTransitionFrame(width, height int, req ofNavRequest, frame int) []string {
	p := newPickerPalette()
	s := newOFScreen(p, width)
	view, pageTag, titleCN, titleEN, statusHint := ofTransitionMeta(req)
	phase := float64(frame) * 0.085

	topStats := []ofStat{
		{dot: ofPink, words: ofSpinnerGlyph(frame) + " 切换中", hot: true},
	}
	navLine, ruleLine, _ := ofRenderNavDockWithRule(p, view, pageTag, s.avail, 3, 2)
	lines := []string{
		s.row(ofTopBar(p, s.avail, titleCN, topStats)),
		s.row(navLine),
		s.row(ruleLine),
	}

	// 构建居中「AI HOME」流光舞台卡片
	art := ofCockpitLogo51
	if s.avail < 64 {
		art = ofCockpitLogoCompact
	}
	cardW := minInt(s.avail, 76)
	if s.avail < 64 {
		cardW = maxInt(28, s.avail-2)
	}
	innerW := maxInt(22, cardW-4)

	logoRows := renderAnimatedHeroLogo(p, art, phase)
	waveW := minInt(44, maxInt(18, innerW-10))
	waveLine := ofWhisperText(p, "◇  ") + renderCeladonWaveRibbon(p, waveW, phase) + ofWhisperText(p, "  ◇")

	routeBadge := ofInk(p, "◆", ofPink) + "  " + ofHeroInk(p, titleCN)
	if titleEN != "" && innerW >= 42 {
		routeBadge += "  " + ofWhisperText(p, "·  "+titleEN)
	}
	statusLine := ofInk(p, ofSpinnerGlyph(frame), ofPink) + "  " + ofDimText(p, ofCut(statusHint, maxInt(12, innerW-6)))

	stageBody := []string{""}
	for _, lr := range logoRows {
		stageBody = append(stageBody, ofCenterInWidth(lr, innerW))
	}
	stageBody = append(stageBody,
		"",
		ofCenterInWidth(waveLine, innerW),
		"",
		ofCenterInWidth(routeBadge, innerW),
		ofCenterInWidth(statusLine, innerW),
		"",
	)

	stageCard := ofCardMeta(p, "", "", stageBody, cardW, ofTonePink)

	// 垂直居中排布（保留顶部 3 行导航 + 底部 2 行页脚）
	availH := maxInt(len(stageCard), height-len(lines)-2)
	topPad := maxInt(0, (availH-len(stageCard))/2)
	for i := 0; i < topPad && len(lines) < height-2; i++ {
		lines = append(lines, s.row(""))
	}
	leftOffset := maxInt(0, (s.avail-cardW)/2)
	leftIndent := strings.Repeat(" ", leftOffset)
	for _, cl := range stageCard {
		if len(lines) >= height-2 {
			break
		}
		lines = append(lines, s.row(leftIndent+cl))
	}
	for len(lines) < height-2 {
		lines = append(lines, s.row(""))
	}

	footLeft := ofWhisperText(p, "AI HOME · 零屏闪平滑过渡")
	footRight := ofLivePulseBadge(p, "同步就绪", frame, ofGood)
	lines = append(lines, s.row(""), s.row(ofEnds(footLeft, footRight, s.avail)))
	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}

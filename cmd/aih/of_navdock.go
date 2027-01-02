package main

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
)

// of_navdock.go：全站无退出统一导航菜单栏（Top Navigation Dock）与跨视图无限零退屏调度循环。
// 无论用户从 `aih`、`aih ls`、`aih ss`、`aih usage`、`aih proxy pool` 还是任意工作台进入，
// 顶栏第 2 行始终提供可鼠标直点、可键盘直达的全局导航菜单（含 `☰ 菜单 Ctrl+K`），
// 在同一个终端会话内任意互跳、无需退出重开命令；按 q / Esc / Ctrl+C 才干净退屏。

type ofNavDockItem struct {
	View     ofViewID
	PageTag  string // 用于 ofViewCommand 匹配当前激活页名（如 "代理池"）
	Label    string
	Key      string
	Req      ofNavRequest
	IsFinder bool
	Priority int // 0=核心必显, 1=中屏显示, 2=宽屏显示
}

type ofNavDockHit struct {
	x, y, width int
	Req         ofNavRequest
	IsFinder    bool
}

// ofNavJumpError 是全站统一的跨视图跳转信号：任何交互屏返回此错误即在同会话内无缝切入目标视图。
type ofNavJumpError struct {
	Req ofNavRequest
}

func (e ofNavJumpError) Error() string { return "nav-jump:" + string(e.Req.View) }

var ofNavLoopActive atomic.Bool

var ofNavDockCatalog = []ofNavDockItem{
	{View: ofViewHome, Label: "概览", Key: "h", Req: ofNavRequest{View: ofViewHome}, Priority: 0},
	{View: ofViewAccounts, Label: "账号", Key: "a", Req: ofNavRequest{View: ofViewAccounts}, Priority: 0},
	{View: ofViewSessions, Label: "会话", Key: "w", Req: ofNavRequest{View: ofViewSessions}, Priority: 0},
	{View: ofViewUsage, Label: "用量", Key: "s", Req: ofNavRequest{View: ofViewUsage}, Priority: 0},
	{View: ofViewModels, Label: "模型", Key: "m", Req: ofNavRequest{View: ofViewModels}, Priority: 1},
	{View: ofViewApps, Label: "应用", Key: "p", Req: ofNavRequest{View: ofViewApps}, Priority: 1},
	{View: ofViewServers, Label: "Server", Key: "v", Req: ofNavRequest{View: ofViewServers}, Priority: 2},
	{View: ofViewCommand, PageTag: "代理池", Label: "代理", Key: "g", Req: ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}, Priority: 1},
	{View: ofViewCommand, PageTag: "待办", Label: "待办", Key: "", Req: ofNavRequest{View: ofViewCommand, Args: []string{"todo"}}, Priority: 2},
	{View: ofViewCommand, PageTag: "剪贴板", Label: "剪贴板", Key: "", Req: ofNavRequest{View: ofViewCommand, Args: []string{"clip"}}, Priority: 2},
	{View: ofViewDoctor, Label: "诊断", Key: "D", Req: ofNavRequest{View: ofViewDoctor}, Priority: 2},
	{View: ofViewResume, Label: "续聊", Key: "", Req: ofNavRequest{View: ofViewResume}, Priority: 2},
}

// ofRenderNavDockWithRule 渲染 2 行建筑感全局导航栏：
//   Row y   : 干净清爽的无杂音顶栏标签（激活项以 ◆ + 粗体深墨/纯白凸显，右侧克制 `≡ 菜单 ^K`）
//   Row y+1 : 横贯整屏的素瓷细线（─），并在当前激活标签正下方精准绘制加粗高亮重线（━━━）
func ofRenderNavDockWithRule(p pickerPalette, active ofViewID, activePageName string, width, startX, y int) (string, string, []ofNavDockHit) {
	if width < 28 {
		return "", "", nil
	}
	menuLabel := "≡ 菜单 ^K"
	if width < 72 {
		menuLabel = "≡ 菜单"
	}
	menuBtn := ofGhostChip(p, menuLabel)
	menuW := ofSize(menuBtn)
	maxLeft := width - menuW - 2
	if maxLeft < 10 {
		return ofEnds("", menuBtn, width), ofRuleLine(p, width), []ofNavDockHit{{x: startX + width - menuW, y: y, width: menuW, IsFinder: true}}
	}

	maxPrio := 2
	if width < 102 {
		maxPrio = 1
	}
	if width < 70 {
		maxPrio = 0
	}

	gapW := 3
	if width < 118 {
		gapW = 2
	}

	var hits []ofNavDockHit
	var parts []string
	used := 0
	activeStart, activeEnd := -1, -1
	for _, item := range ofNavDockCatalog {
		if item.Priority > maxPrio {
			continue
		}
		isActive := item.View == active
		if item.View == ofViewCommand {
			isActive = active == ofViewCommand && item.PageTag != "" && strings.Contains(activePageName, item.PageTag)
		}
		var seg string
		if isActive {
			seg = ofInk(p, "◆", ofPink) + " " + ofHeroInk(p, item.Label)
		} else {
			seg = ofRaw(p, item.Label, ofNavIdleRGB(p))
		}
		sw := ofSize(seg)
		gap := 0
		if len(parts) > 0 {
			gap = gapW
		}
		if used+gap+sw > maxLeft {
			continue
		}
		if gap > 0 {
			used += gap
		}
		if isActive {
			activeStart = used
			activeEnd = used + sw
		}
		hits = append(hits, ofNavDockHit{
			x:     startX + used,
			y:     y,
			width: sw,
			Req:   item.Req,
		})
		parts = append(parts, seg)
		used += sw
	}

	menuX := startX + width - menuW
	hits = append(hits, ofNavDockHit{
		x:        menuX,
		y:        y,
		width:    menuW,
		IsFinder: true,
	})
	navLine := ofEnds(strings.Join(parts, strings.Repeat(" ", gapW)), menuBtn, width)

	// 构建横贯细线 + 精准激活重线 ━━━
	var ruleLine string
	if activeStart >= 0 && activeEnd > activeStart && activeEnd <= width {
		barStart := activeStart
		barEnd := activeEnd
		if barEnd < width {
			barEnd++
		}
		leftLen := barStart
		barLen := barEnd - barStart
		rightLen := maxInt(0, width-barEnd)
		ruleLine = ofRaw(p, strings.Repeat("─", leftLen), ofLineRGB(p)) +
			ofBold(p, ofInk(p, strings.Repeat("━", barLen), ofPink)) +
			ofRaw(p, strings.Repeat("─", rightLen), ofLineRGB(p))
	} else {
		ruleLine = ofRuleLine(p, width)
	}
	return navLine, ruleLine, hits
}

// ofRenderNavDock 兼容单行调用方，保持完全一致的清爽标签与克制菜单按钮样式。
func ofRenderNavDock(p pickerPalette, active ofViewID, activePageName string, width, startX, y int) (string, []ofNavDockHit) {
	navLine, _, hits := ofRenderNavDockWithRule(p, active, activePageName, width, startX, y)
	return navLine, hits
}

// ofRenderNavDockWithBackRule 用于从 Server 下钻进入的子屏（返回按钮 + 精准底线 + 右侧克制菜单）。
func ofRenderNavDockWithBackRule(p pickerPalette, backLabel, detail string, width, startX, y int) (string, string, []ofNavDockHit, int) {
	back := ofBold(p, ofInk(p, backLabel, ofPink))
	backW := ofSize(back)
	menuLabel := "≡ 菜单 ^K"
	if width < 72 {
		menuLabel = "≡ 菜单"
	}
	menuBtn := ofGhostChip(p, menuLabel)
	menuW := ofSize(menuBtn)
	midW := maxInt(0, width-backW-menuW-4)
	left := back
	if detail != "" && midW > 6 {
		left += "  " + ofWhisperText(p, "·") + "  " + ofDimText(p, ofCut(detail, midW))
	}
	hits := []ofNavDockHit{{
		x:        startX + width - menuW,
		y:        y,
		width:    menuW,
		IsFinder: true,
	}}
	rule := ofBold(p, ofInk(p, strings.Repeat("━", minInt(width, backW)), ofPink)) +
		ofRaw(p, strings.Repeat("─", maxInt(0, width-backW)), ofLineRGB(p))
	return ofEnds(left, menuBtn, width), rule, hits, backW
}

// ofRenderNavDockWithBack 兼容单行调用方。
func ofRenderNavDockWithBack(p pickerPalette, backLabel, detail string, width, startX, y int) (string, []ofNavDockHit, int) {
	navLine, _, hits, backW := ofRenderNavDockWithBackRule(p, backLabel, detail, width, startX, y)
	return navLine, hits, backW
}

func ofMatchNavDockHit(hits []ofNavDockHit, ev terminalMouseEvent) (*ofNavDockHit, bool) {
	if ev.release || ev.button != 0 {
		return nil, false
	}
	for i := range hits {
		h := hits[i]
		if ev.y == h.y && ev.x >= h.x && ev.x < h.x+h.width {
			return &h, true
		}
	}
	return nil, false
}

// ofExtractNavJump 从错误链提取跨视图跳转请求（兼容 ofNavJumpError 与 lsNavJumpError）。
func ofExtractNavJump(err error) (ofNavRequest, bool) {
	if err == nil {
		return ofNavRequest{}, false
	}
	var nav ofNavJumpError
	if errors.As(err, &nav) {
		return nav.Req, true
	}
	var lsJump lsNavJumpError
	if errors.As(err, &lsJump) {
		return lsJump.req, true
	}
	return ofNavRequest{}, false
}

// runOFNavLoop 在同一终端进程内无限循环承接跨视图跳转，直到用户主动按 q / Esc / Ctrl+C 退出。
// 全程持有单一 Alt-Screen 租约，每次切页展示 28fps 流光「AI HOME」过渡页，彻底消除退屏屏闪。
func runOFNavLoop(ctx context.Context, runtime commandRuntime, firstReq ofNavRequest) error {
	if !ofNavLoopActive.CompareAndSwap(false, true) {
		// 已经在外层导航循环中：立即启动目标过渡页并将跳转请求交回外层循环，绝不递归套娃。
		ofPrepareNavTransition(runtime.stdout, firstReq)
		return ofNavJumpError{Req: firstReq}
	}
	defer ofNavLoopActive.Store(false)

	releaseAlt := ofAdoptOrHoldAltScreen(runtime.stdout)
	defer releaseAlt()

	current := &firstReq
	for current != nil {
		req := *current
		current = nil
		// 若尚未启动过渡页，立即启动 AI HOME 流光过渡加载舞台；首次目标视图 Draw() 会自动原子接管。
		ofEnsureTransitionRunning(runtime.stdout, req)
		// 此时旧视图已同步停止读键协程；启动过渡期 stdin 静默吸收协程，吞掉加载期间的误点/连点，
		// 绝不回显 ^[[<0;...M 导致屏抖，也不把过期点击重放进新视图；同时保留 Ctrl+C 即时中断能力。
		viewCtx, viewCancel := context.WithCancel(ctx)
		ofStartTransitionDrain(runtime.stdin, viewCancel)
		err := dispatchOFNavInProcess(viewCtx, runtime, req)
		ofStopTransitionDrain()
		viewCancel()
		if nextReq, jumped := ofExtractNavJump(err); jumped {
			r := nextReq
			current = &r
			continue
		}
		if err != nil {
			ofStopActiveTransitionImmediate()
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || isSilentCode(err) {
				if errors.Is(err, context.Canceled) && ctx.Err() == nil {
					return lsExitCode(130)
				}
				return err
			}
			// 某子视图缺配置/无数据（如 models 未配管理密钥）时，不把用户踢出统一终端，
			// 而是留在宋瓷工作台里展示真实原因并保留顶部导航栏与 Ctrl+K 菜单。
			if fbErr := runOFNavFallbackView(ctx, runtime, req, err); fbErr != nil {
				if nextReq, jumped := ofExtractNavJump(fbErr); jumped {
					r := nextReq
					current = &r
					continue
				}
				return fbErr
			}
			return nil
		}
		return nil
	}
	return nil
}

// dispatchOFNavInProcess 在同进程内执行目标视图（零子进程冷启动开销，退屏即回循环）。
func dispatchOFNavInProcess(ctx context.Context, runtime commandRuntime, req ofNavRequest) error {
	switch req.View {
	case ofViewHome, "":
		_, err := runOFCockpit(ctx, runtime)
		return err
	case ofViewAccounts:
		args := []string{"ls"}
		if req.Provider != "" {
			args = append(args, req.Provider)
		}
		if req.Server != "" {
			args = append(args, "--server", req.Server)
		}
		_, err := runRootLS(ctx, args, runtime)
		return err
	case ofViewSessions:
		return runGlobalSessionPicker(ctx, runtime, false, false)
	case ofViewUsage:
		args := []string{"usage"}
		if req.Provider != "" {
			args = append(args, "--provider", req.Provider)
		}
		_, err := runUsage(ctx, args, runtime)
		return err
	case ofViewModels:
		ensureManagementKeyEnv()
		args := []string{"models"}
		if req.Provider != "" {
			args = append(args, req.Provider)
		}
		if req.Server != "" {
			args = append(args, "--server", req.Server)
		}
		return run(ctx, args, runtime)
	case ofViewApps:
		return run(ctx, []string{"app"}, runtime)
	case ofViewServers:
		_, err := runServerProfiles(ctx, []string{"server", "ls"}, runtime)
		return err
	case ofViewDoctor:
		_, err := runDoctorCommand(ctx, []string{"doctor"}, runtime)
		return err
	case ofViewResume:
		_, err := runResume(ctx, []string{"resume"}, runtime)
		return err
	case ofViewCommands:
		_, err := runCommandNavigatorDirect(ctx, runtime, req.Query)
		return err
	case ofViewCommand:
		if len(req.Args) == 0 {
			return nil
		}
		ensureManagementKeyEnv()
		switch req.Args[0] {
		case "server":
			if handled, err := runServerProfiles(ctx, req.Args, runtime); handled {
				return err
			}
			if handled, err := runServerConfig(ctx, req.Args, runtime); handled {
				return err
			}
			if handled, err := runServerEnv(ctx, req.Args, runtime); handled {
				return err
			}
			if handled, err := runServerLifecycle(ctx, req.Args, runtime); handled {
				return err
			}
			_, err := runServerFallback(req.Args, runtime)
			return err
		case "doctor":
			_, err := runDoctorCommand(ctx, req.Args, runtime)
			return err
		case "resume":
			_, err := runResume(ctx, req.Args, runtime)
			return err
		case "usage":
			_, err := runUsage(ctx, req.Args, runtime)
			return err
		case "ls":
			_, err := runRootLS(ctx, req.Args, runtime)
			return err
		}
		return run(ctx, req.Args, runtime)
	default:
		return nil
	}
}

func runOFNavFallbackView(ctx context.Context, runtime commandRuntime, req ofNavRequest, cause error) error {
	if !canRunOFWorkbench(runtime) {
		return cause
	}
	pageName := "视图暂不可用"
	hintCmd := "aih doctor"
	switch req.View {
	case ofViewModels:
		pageName = "模型工作台"
		hintCmd = "aih models --server"
	case ofViewResume:
		pageName = "历史续聊"
		hintCmd = "aih ss"
	case ofViewCommand:
		if len(req.Args) > 0 {
			pageName = strings.Join(req.Args, " ")
			hintCmd = "aih " + pageName
		}
	}
	reason := lsCleanLine(cause.Error())
	spec := &ofWorkbenchSpec{
		PageName:    pageName,
		Heading:     pageName + " · 需要前置条件",
		Subtitle:    "留在当前终端会话中 · 点击顶部菜单或按快捷键随时切换其它视图",
		TopStats:    []ofStat{{dot: ofWarn, words: "暂未就绪", hot: true}},
		ListTitle:   "状态说明",
		DetailTitle: "排查与建议",
		Items: []ofWorkbenchItem{
			{
				ID:       "cause",
				Icon:     "◐",
				IconRGB:  ofWarn,
				Title:    reason,
				Subtitle: "可点击顶部菜单栏或按 Ctrl+K 切换任意视图",
				Badge:    "提示",
				BadgeRGB: ofWarn,
				Tone:     ofToneWarn,
				CopyText: hintCmd,
				Detail: func(p pickerPalette, width int) []string {
					lines := []string{
						ofInk(p, "当前视图返回：", ofDim),
						"",
					}
					for _, wl := range terminalWrap(reason, maxInt(16, width)) {
						lines = append(lines, ofInk(p, wl, ofWarn))
					}
					lines = append(lines,
						"",
						ofInk(p, "建议操作：", ofDim),
						ofInk(p, "· 按 v 打开 Server 列表或选择远端只读查看", ofText),
						ofInk(p, "· 按 h 返回驾驶舱，a 账号，w 会话，s 用量，g 代理池", ofText),
						ofInk(p, "· 按 Ctrl+K 或点击右上「☰ 菜单」检索全部命令", ofText),
						ofInk(p, "· 按 y 复制建议命令："+hintCmd, ofDim),
					)
					return lines
				},
			},
		},
	}
	return runOFWorkbench(ctx, runtime, spec)
}

func runCommandNavigatorDirect(ctx context.Context, runtime commandRuntime, query string) (bool, error) {
	terminal, err := openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
	if err != nil || terminal == nil {
		return false, err
	}
	defer terminal.close()
	req, navErr := runCommandNavigatorBorrowed(ctx, runtime, terminal, loadNavigatorCatalog(), query)
	if navErr != nil {
		return true, navErr
	}
	if req != nil {
		return true, ofNavJumpError{Req: *req}
	}
	return true, nil
}

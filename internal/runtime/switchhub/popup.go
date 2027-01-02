package switchhub

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"golang.org/x/term"
)

// PopupOptions configures one interactive tmux popup instance.
type PopupOptions struct {
	Home     string
	HostHome string
	Socket   string
	Session  string
	PaneID   string
	PanePID  int
	Reason   string
}

type actionResult struct {
	message string
	err     error
}

func runeDisplayWidth(r rune) int {
	if r >= 0x2E80 || (r >= 0x3000 && r <= 0x9FFF) || r >= 0xFF00 {
		return 2
	}
	return 1
}

func strDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeDisplayWidth(r)
	}
	return w
}

func truncateDisplay(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if strDisplayWidth(s) <= maxW {
		return s
	}
	w := 0
	var b strings.Builder
	for _, r := range s {
		rw := runeDisplayWidth(r)
		if w+rw > maxW-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	b.WriteString("…")
	return b.String()
}

func padDisplay(s string, width int) string {
	s = truncateDisplay(s, width)
	gap := width - strDisplayWidth(s)
	if gap > 0 {
		return s + strings.Repeat(" ", gap)
	}
	return s
}

func formatAccountLine(item AccountItem, isCurrent bool) string {
	marker := "   "
	if isCurrent {
		marker = "● "
	}
	head := fmt.Sprintf("%s#%s %-11s", marker, item.CLIID, item.ProviderID)
	usage := ""
	if item.RemainingPct != nil {
		usage = fmt.Sprintf("余量 %.0f%%", *item.RemainingPct)
		if strings.TrimSpace(item.UsageLabel) != "" && item.UsageLabel != "5h" {
			usage = fmt.Sprintf("%.0f%%", *item.RemainingPct)
		}
	}
	mid := head
	if usage != "" {
		mid += "  " + usage
	}
	if strings.TrimSpace(item.Plan) != "" {
		mid += "  " + strings.TrimSpace(item.Plan)
	}
	if item.Blocked {
		mid += "  [" + item.BlockLabel + "]"
	} else if item.CooldownUntil.After(time.Now()) {
		mid += "  [冷却至 " + item.CooldownUntil.Local().Format("15:04") + "]"
	}
	return mid
}

// RunPopup runs the interactive account switcher inside a tmux display-popup.
func RunPopup(ctx context.Context, opts PopupOptions) int {
	input := os.Stdin
	closeInput := func() {}
	if !term.IsTerminal(int(input.Fd())) {
		f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "aih: 打开弹窗终端失败: %v\n", err)
			return 1
		}
		input = f
		closeInput = func() { _ = f.Close() }
	}
	defer closeInput()

	oldState, err := term.MakeRaw(int(input.Fd()))
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "aih: 设置终端模式失败: %v\n", err)
		return 1
	}
	defer term.Restore(int(input.Fd()), oldState)

	out := os.Stdout
	_, _ = out.WriteString("\x1b[?25l\x1b[2J\x1b[H")
	defer out.WriteString("\x1b[0m\x1b[?25h\n")

	removeMarker := writePopupMarker(opts.Home, opts.Socket, opts.Session)
	defer removeMarker()

	// Ensure aih-go keybinding exists on this socket too.
	EnsureKeybinding(ctx, opts.Socket, opts.Home)

	home := strings.TrimSpace(opts.Home)
	socket := strings.TrimSpace(opts.Socket)
	session := strings.TrimSpace(opts.Session)
	paneID := strings.TrimSpace(opts.PaneID)
	panePID := opts.PanePID
	if paneID == "" || panePID <= 0 {
		if info, ok := lookupPaneInfo(ctx, socket, session); ok {
			if paneID == "" {
				paneID = info.paneID
			}
			if panePID <= 0 {
				panePID = info.pid
			}
		}
	}

	ctrl := NewControlClient(home)
	provider := resolveSessionProvider(home, socket, session)

	var (
		accounts []AccountItem
		proxySt  ProxyStatus
		proxyOK  bool
		sel      int
		selRef   string
		status   string
		confirmR bool
		busy     bool
	)

	reload := func() {
		lctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if st, ok := ctrl.Probe(lctx, panePID); ok {
			proxySt, proxyOK = st, true
		} else {
			proxyOK = false
		}
		if prov := strings.ToLower(strings.TrimSpace(proxySt.Current.ProviderID)); proxyOK && prov != "" {
			provider = resolveSessionProvider(home, socket, session)
		}
		list, lerr := ListAccounts(lctx, home, provider)
		if lerr == nil {
			accounts = list
			if selRef != "" {
				for i, it := range accounts {
					if it.Ref == selRef {
						sel = i
						return
					}
				}
			}
			if sel >= len(accounts) {
				sel = len(accounts) - 1
			}
			if sel < 0 {
				sel = 0
			}
		}
	}
	reload()

	currentRef := func() string {
		if proxyOK && proxySt.Current.AccountRef != "" {
			return proxySt.Current.AccountRef
		}
		return currentRegistryAccountRef(home, socket, session)
	}

	keyCh := make(chan string, 32)
	errCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 128)
		for {
			n, rerr := input.Read(buf)
			if n > 0 {
				keyCh <- string(buf[:n])
			}
			if rerr != nil {
				errCh <- rerr
				return
			}
		}
	}()

	actionCh := make(chan actionResult, 1)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	render := func() {
		w, h, szErr := term.GetSize(int(out.Fd()))
		if szErr != nil || w <= 0 {
			w = 80
		}
		if h <= 0 {
			h = 24
		}
		innerW := w - 4
		if innerW < 40 {
			innerW = 40
		}
		lines := make([]string, 0, 32)
		lines = append(lines, "切号与会话恢复   session "+session)
		modeLabel := "可用（不重启 CLI，秒级切换）"
		if !proxyOK {
			if SupportsProxySwitch(provider) {
				modeLabel = "未接入（旧代理进程无手动接口；Enter 将切号并恢复原对话）"
			} else {
				modeLabel = "当前 provider 无会话内代理（Enter 切号并恢复原对话）"
			}
		}
		curInfo := currentRef()
		for _, it := range accounts {
			if it.Ref == curInfo {
				curInfo = fmt.Sprintf("#%s (%s)", it.CLIID, it.ProviderID)
				break
			}
		}
		lines = append(lines, fmt.Sprintf("当前: %s   无缝热切换: %s", curInfo, modeLabel))
		if opts.Reason == "stall" {
			lines = append(lines, "提示: 检测到会话运行中但长时间无 token 输出，疑似账号/上游卡住。")
		}
		if proxyOK {
			lines = append(lines, fmt.Sprintf("代理状态: 在途请求 %d，冷却等待 %d", proxySt.Inflight, proxySt.CooldownWaiters))
		}
		lines = append(lines, "──────── 选择账号（↑/↓ 或 j/k）────────")

		maxRows := h - len(lines) - 4
		if maxRows < 3 {
			maxRows = 3
		}
		start := 0
		if sel >= maxRows {
			start = sel - maxRows + 1
		}
		endIdx := start + maxRows
		if endIdx > len(accounts) {
			endIdx = len(accounts)
		}
		if len(accounts) == 0 {
			lines = append(lines, "  未找到该账号池下的启用账号")
		}
		for i := start; i < endIdx; i++ {
			it := accounts[i]
			isCur := it.Ref != "" && (it.Ref == currentRef() ||
				(proxyOK && it.CLIID != "" && it.CLIID == proxySt.Current.AccountID && it.ProviderID == proxySt.Current.ProviderID))
			rowText := formatAccountLine(it, isCur)
			padded := padDisplay(rowText, innerW)
			if i == sel {
				lines = append(lines, "\x1b[7m> "+padded+"\x1b[0m")
			} else {
				lines = append(lines, "  "+padded)
			}
		}
		lines = append(lines, "")
		if confirmR {
			lines = append(lines, "\x1b[33m确认：切到选中账号并用 --resume 恢复原对话（重启一次 CLI，不丢上下文）。再按 Enter 执行，Esc 取消。\x1b[0m")
		} else if status != "" {
			lines = append(lines, status)
		} else {
			lines = append(lines, "Enter 切号并恢复卡住请求  u 仅切号  R 重启式切号  r 刷新  Esc 关闭")
		}

		var b strings.Builder
		b.WriteString("\x1b[H")
		for _, line := range lines {
			b.WriteString(padDisplay(line, innerW))
			b.WriteString("\x1b[K\r\n")
		}
		b.WriteString("\x1b[J")
		_, _ = out.WriteString(b.String())
	}
	render()

	startFallback := func(item AccountItem) {
		busy = true
		status = "正在切号并以原会话恢复..."
		render()
		go func() {
			actx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			err := RestartPaneWithAccount(actx, home, socket, session, paneID, panePID, item)
			actionCh <- actionResult{err: err}
		}()
	}

	for {
		select {
		case <-ctx.Done():
			return 0
		case <-errCh:
			return 0
		case <-ticker.C:
			if !busy {
				keepSel := sel
				if sel >= 0 && sel < len(accounts) {
					selRef = accounts[sel].Ref
				}
				reload()
				sel = keepSel
				if sel < 0 {
					sel = 0
				}
				if sel >= len(accounts) && len(accounts) > 0 {
					sel = len(accounts) - 1
				}
				render()
			}
		case res := <-actionCh:
			busy = false
			confirmR = false
			if res.err != nil {
				status = "失败: " + truncateDisplay(res.err.Error(), 120)
				reload()
				render()
				continue
			}
			msg := res.message
			if msg == "" {
				msg = "切号操作已完成"
			}
			sessionToast(socket, session, msg)
			return 0
		case chunk := <-keyCh:
			if busy {
				continue
			}
			switch strings.TrimSpace(chunk) {
			case "q", "Q":
				return 0
			}
			switch chunk {
			case "\r", "\n":
				if sel < 0 || sel >= len(accounts) {
					continue
				}
				item := accounts[sel]
				if item.Blocked {
					status = "该账号" + item.BlockLabel + "（认证失效，需重新登录），不能切号，请选择其它账号"
					confirmR = false
					render()
					continue
				}
				if confirmR || !proxyOK {
					if confirmR {
						confirmR = false
						startFallback(item)
					} else {
						confirmR = true
						status = ""
					}
					render()
					continue
				}
				// Seamless proxy switch: interrupt hung request and switch current.
				target := item
				busy = true
				status = "正在无缝切号..."
				render()
				go func() {
					actx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					defer cancel()
					outcome, sErr := ctrl.Switch(actx, panePID, target.Ref, true)
					if sErr != nil {
						actionCh <- actionResult{err: sErr}
						return
					}
					msg := fmt.Sprintf("已无缝切到 #%s（%s），正在用新账号重试", outcome.To.AccountID, outcome.To.ProviderID)
					actionCh <- actionResult{message: msg}
				}()
			case "\x1b[A", "\x1bOA", "k":
				if sel > 0 {
					sel--
					confirmR = false
				}
				render()
			case "\x1b[B", "\x1bOB", "j":
				if sel < len(accounts)-1 {
					sel++
					confirmR = false
				}
				render()
			case "\x1b":
				if confirmR {
					confirmR = false
					render()
					continue
				}
				return 0
			case "u":
				if proxyOK && sel >= 0 && sel < len(accounts) {
					target := accounts[sel]
					if target.Blocked {
						status = "该账号" + target.BlockLabel + "，不可切号"
						render()
						continue
					}
					busy = true
					status = "正在仅切换账号（不中断当前请求）..."
					render()
					go func() {
						actx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
						defer cancel()
						outcome, sErr := ctrl.Switch(actx, panePID, target.Ref, false)
						if sErr != nil {
							actionCh <- actionResult{err: sErr}
							return
						}
						actionCh <- actionResult{message: fmt.Sprintf("已切到 #%s（下一次请求起用新账号）", outcome.To.AccountID)}
					}()
				}
			case "R":
				if sel >= 0 && sel < len(accounts) {
					if accounts[sel].Blocked {
						status = "该账号" + accounts[sel].BlockLabel + "，不可切号"
						render()
						continue
					}
					if confirmR {
						startFallback(accounts[sel])
					} else {
						confirmR = true
					}
				}
				render()
			case "r":
				keepSel := sel
				reload()
				sel = keepSel
				status = "已刷新账号列表"
				render()
			}
		}
	}
}

func lookupPaneInfo(ctx context.Context, socket, session string) (struct {
	paneID string
	pid    int
}, bool) {
	out, err := runTmux(ctx, socket, "list-panes", "-t", "="+session, "-F", "#{pane_id}\t#{pane_pid}")
	if err != nil {
		return struct {
			paneID string
			pid    int
		}{}, false
	}
	parts := strings.SplitN(strings.Split(out, "\n")[0], "\t", 2)
	res := struct {
		paneID string
		pid    int
	}{paneID: parts[0]}
	if len(parts) > 1 {
		_, _ = fmt.Sscanf(parts[1], "%d", &res.pid)
	}
	return res, res.paneID != ""
}

func resolveSessionProvider(home, socket, session string) string {
	registry, err := persistent.NewRegistry(fmt.Sprintf("%s/run", strings.TrimRight(home, "/")))
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		if e, ok, gErr := registry.Get(ctx, socket, session); gErr == nil && ok && strings.TrimSpace(e.Provider) != "" {
			return strings.ToLower(strings.TrimSpace(e.Provider))
		}
	}
	return strings.TrimPrefix(socket, "aih-tmux-")
}

func currentRegistryAccountRef(home, socket, session string) string {
	registry, err := persistent.NewRegistry(fmt.Sprintf("%s/run", strings.TrimRight(home, "/")))
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if e, ok, err := registry.Get(ctx, socket, session); err == nil && ok {
		if r := strings.TrimSpace(e.CurrentAccountRef); r != "" {
			return r
		}
		return strings.TrimSpace(e.AccountRef)
	}
	return ""
}

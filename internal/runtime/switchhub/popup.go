package switchhub

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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
	Client   string
	Reason   string
}

type actionResult struct {
	message string
	err     error
}

func runeDisplayWidth(r rune) int {
	switch {
	case r == 0:
		return 0
	case r >= 0x1100 && r <= 0x115F,
		r >= 0x2329 && r <= 0x232A,
		r >= 0x2E80 && r <= 0x303E,
		r >= 0x3040 && r <= 0xA4CF,
		r >= 0xAC00 && r <= 0xD7A3,
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0xFE10 && r <= 0xFE19,
		r >= 0xFE30 && r <= 0xFE6F,
		r >= 0xFF00 && r <= 0xFF60,
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F300 && r <= 0x1FAFF,
		r >= 0x20000 && r <= 0x3FFFD:
		return 2
	default:
		return 1
	}
}

func strDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeDisplayWidth(r)
	}
	return w
}

func truncateDisplay(s string, maxW int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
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

// uiPalette uses ONLY foreground SGR codes on transparent terminal background.
type uiPalette struct {
	accent string
	ok     string
	warn   string
	danger string
	dim    string
	reset  string
}

func paletteForDark(dark bool) uiPalette {
	if dark {
		return uiPalette{
			accent: "\x1b[1;38;5;81m",
			ok:     "\x1b[38;5;114m",
			warn:   "\x1b[38;5;179m",
			danger: "\x1b[38;5;203m",
			dim:    "\x1b[38;5;246m",
			reset:  "\x1b[0m",
		}
	}
	return uiPalette{
		accent: "\x1b[1;38;5;25m",
		ok:     "\x1b[38;5;22m",
		warn:   "\x1b[38;5;94m",
		danger: "\x1b[38;5;124m",
		dim:    "\x1b[38;5;240m",
		reset:  "\x1b[0m",
	}
}

var osc11AnyRe = regexp.MustCompile(`\x1b\]11;[^\x07\x1b]*(?:\x07|\x1b\\)`)
var osc11PrefixRe = regexp.MustCompile("\x1b]11;")

func hexComponentToByte(h string) float64 {
	h = strings.TrimSpace(h)
	if len(h) == 0 {
		return 0
	}
	if len(h) == 1 {
		h = h + h
	}
	if len(h) > 2 {
		h = h[:2]
	}
	v, err := strconv.ParseUint(h, 16, 16)
	if err != nil {
		return 0
	}
	return float64(v)
}

// parseOSC11RGB extracts (r,g,b) from one OSC 11 payload after "11;". Accepts
// xterm "rgb:r:g:b" (/ or : separators, 1-4 hex digits per channel) and compact
// hex "rgb:RRGGBB" / "rgb:RRRRGGGGBBBB".
func parseOSC11RGB(payload string) (float64, float64, float64, bool) {
	idx := strings.Index(payload, "rgb:")
	if idx < 0 {
		return 0, 0, 0, false
	}
	body := strings.TrimSpace(payload[idx+4:])
	end := len(body)
	for i, r := range body {
		isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
		if !(r == ':' || r == '/' || isHex) {
			end = i
			break
		}
	}
	body = body[:end]
	if body == "" {
		return 0, 0, 0, false
	}
	var rs, gs, bs string
	if strings.Contains(body, ":") || strings.Contains(body, "/") {
		fields := strings.FieldsFunc(body, func(r rune) bool { return r == ':' || r == '/' })
		if len(fields) < 3 {
			return 0, 0, 0, false
		}
		rs, gs, bs = fields[0], fields[1], fields[2]
	} else {
		n := len(body)
		if n%3 != 0 {
			return 0, 0, 0, false
		}
		w := n / 3
		if w < 1 || w > 4 {
			return 0, 0, 0, false
		}
		rs, gs, bs = body[:w], body[w:2*w], body[2*w:]
	}
	return hexComponentToByte(rs), hexComponentToByte(gs), hexComponentToByte(bs), true
}

func hasCompleteOSC11(collected []byte) bool {
	idx := osc11PrefixRe.FindIndex(collected)
	if idx == nil {
		return false
	}
	rest := collected[idx[1]:]
	return bytes.Contains(rest, []byte{0x07}) || bytes.Contains(rest, []byte{0x1b, 0x5c})
}

func parseColorFGBGDark(raw string) (bool, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ";")
	if len(parts) < 2 {
		return false, false
	}
	bg, err := strconv.Atoi(strings.TrimSpace(parts[len(parts)-1]))
	if err != nil {
		return false, false
	}
	if bg == 0 || bg == 8 {
		return true, true
	}
	if bg == 7 || bg == 15 || (bg >= 9 && bg <= 15) {
		return false, true
	}
	return false, false
}

// detectDarkBackground queries OSC 11 right after MakeRaw and BEFORE starting
// the key reader goroutine. Non-reply bytes typed meanwhile are preserved.
func detectDarkBackground(input *os.File, out *os.File) (bool, string) {
	fallbackDark := true
	if d, ok := parseColorFGBGDark(os.Getenv("COLORFGBG")); ok {
		fallbackDark = d
	}
	// Windows console handles do not honor O_NONBLOCK in os.File; fall back to
	// COLORFGBG/dark instead of risking an uninterruptible Read.
	if runtime.GOOS == "windows" {
		return fallbackDark, ""
	}
	_, _ = out.WriteString("\x1b]11;?\x07")
	// os.Stdin's SetReadDeadline silently fails (ErrNoDeadline) on non-pollable
	// stdin handles. Switching O_NONBLOCK on the raw fd guarantees every Read
	// returns immediately, so the probe is bounded by a hard wall-clock deadline
	// and can never wedge the popup into a permanent blank box.
	fd := int(input.Fd())
	setFdNonblocking(fd, true)
	defer setFdNonblocking(fd, false)

	deadline := time.Now().Add(110 * time.Millisecond)
	var collected []byte
	buf := make([]byte, 128)
	for time.Now().Before(deadline) {
		n, err := input.Read(buf)
		if n > 0 {
			collected = append(collected, buf[:n]...)
			if hasCompleteOSC11(collected) {
				break
			}
			continue
		}
		if err != nil {
			time.Sleep(3 * time.Millisecond)
			continue
		}
		time.Sleep(2 * time.Millisecond)
	}

	if len(collected) == 0 {
		return fallbackDark, ""
	}
	// Preserve every non-OSC user byte verbatim (no TrimSpace that would eat
	// Space or CR keys pressed during the probe window).
	pending := string(osc11AnyRe.ReplaceAll(collected, nil))
	prefixIdx := osc11PrefixRe.FindIndex(collected)
	if prefixIdx != nil {
		rest := collected[prefixIdx[1]:]
		end := bytes.IndexByte(rest, 0x07)
		if end < 0 {
			end = bytes.Index(rest, []byte{0x1b, 0x5c})
		}
		if end >= 0 {
			payload := string(rest[:end])
			r, g, b, ok := parseOSC11RGB(payload)
			if ok {
				lum := 0.2126*r + 0.7152*g + 0.0722*b
				return lum < 128, pending
			}
		}
	}
	return fallbackDark, pending
}

type segment struct {
	text  string
	style string
}

// rowWithWidth computes display width on plain text BEFORE applying SGR codes,
// so every rendered row has exactly 'width' display columns and never wraps.
func rowWithWidth(segs []segment, width int, reset string) string {
	gapTotal := 0
	plainLen := 0
	for _, sg := range segs {
		plainLen += strDisplayWidth(sg.text)
	}
	gap := width - plainLen
	gapTotal = gap
	var b strings.Builder
	for i, sg := range segs {
		t := sg.text
		if i == len(segs)-1 && gapTotal > 0 {
			t += strings.Repeat(" ", gapTotal)
		}
		if sg.style != "" {
			b.WriteString(sg.style + t + reset)
		} else {
			b.WriteString(t)
		}
	}
	return b.String()
}

func formatAccountSegments(item AccountItem, selected, isCurrent bool, pal uiPalette, loading bool) []segment {
	cursorStyle := ""
	cursorText := "   "
	if selected {
		cursorStyle = pal.accent
		cursorText = "> "
	}
	markStyle := ""
	markText := "   "
	if isCurrent {
		markStyle = pal.ok
		markText = "● "
	}
	usage := "…"
	if item.RemainingPct != nil {
		usage = fmt.Sprintf("%.0f%%", *item.RemainingPct)
	} else if !loading {
		usage = "—"
	}
	tail := fmt.Sprintf("#%-3s %-11s %-7s", item.CLIID, item.ProviderID, usage)
	if strings.TrimSpace(item.Plan) != "" {
		tail += " " + strings.TrimSpace(item.Plan)
	}
	tailStyle := ""
	if item.Blocked {
		tail += " [需重登]"
		tailStyle = pal.warn
	} else if item.CooldownUntil.After(time.Now()) {
		tail += " [冷却至 " + item.CooldownUntil.Local().Format("15:04") + "]"
		tailStyle = pal.dim
	}
	baseStyle := ""
	if item.Blocked {
		baseStyle = pal.dim
	} else if selected {
		baseStyle = pal.accent
	}
	if tailStyle == "" {
		tailStyle = baseStyle
	}
	return []segment{
		{text: cursorText, style: cursorStyle},
		{text: markText, style: markStyle},
		{text: tail, style: tailStyle},
	}
}

// decodeOnePopupKey extracts one complete key from b. When flushEsc is false an
// incomplete ESC/CSI sequence waits for more bytes; when true a bare ESC is
// emitted as the Esc key so standalone Esc still closes promptly within ~30ms.
func decodeOnePopupKey(b []byte, flushEsc bool) (string, []byte, bool) {
	if len(b) == 0 {
		return "", b, true
	}
	if b[0] != 0x1b {
		if b[0] < utf8.RuneSelf {
			if b[0] == 0x0a {
				return string([]byte{0x0d}), b[1:], false
			}
			return string(b[:1]), b[1:], false
		}
		if !utf8.FullRune(b) {
			return "", b, true
		}
		r, size := utf8.DecodeRune(b)
		return string(r), b[size:], false
	}
	// ESC byte
	if len(b) == 1 {
		if flushEsc {
			return string([]byte{0x1b}), nil, false
		}
		return "", b, true
	}
	if b[1] != '[' && b[1] != 'O' {
		// Standalone Esc followed by an ordinary key (e.g. Esc then j quickly).
		return string([]byte{0x1b}), b[1:], false
	}
	// CSI / SS3 sequence: find final byte in 0x40..0x7E after parameter bytes.
	for i := 2; i < len(b) && i < 32; i++ {
		c := b[i]
		if c >= 0x40 && c <= 0x7e {
			return string(b[:i+1]), b[i+1:], false
		}
	}
	if len(b) >= 32 || flushEsc {
		// Malformed/overlong sequence: drop the ESC byte only and continue.
		return "", b[1:], false
	}
	return "", b, true
}

// popupRenderer performs line-level diff updates wrapped in DEC 2026 sync
// blocks and never issues a full-screen clear after startup.
type popupRenderer struct {
	out      *os.File
	prev     []string
	prevRowW int
	prevCol  int
	prevH    int
	started  bool
}

func (r *popupRenderer) draw(lines []string) {
	w, h, err := term.GetSize(int(r.out.Fd()))
	if err != nil || w <= 0 {
		w, h = 80, 24
	}
	rowW := w - 4
	if rowW < 30 {
		rowW = w
	}
	col := (w-rowW)/2 + 1
	if col < 1 {
		col = 1
	}
	if h < len(lines) {
		lines = lines[:h]
	}

	var b strings.Builder
	if !r.started {
		b.WriteString("\x1b[?2026h")
		for i, l := range lines {
			b.WriteString(fmt.Sprintf("\x1b[%d;%dH%s", i+1, col, l))
		}
		b.WriteString("\x1b[J")
		b.WriteString("\x1b[?2026l")
		r.started = true
	} else {
		maxLen := len(lines)
		if len(r.prev) > maxLen {
			maxLen = len(r.prev)
		}
		changed := make([]int, 0, 8)
		for i := 0; i < maxLen; i++ {
			cur := ""
			if i < len(lines) {
				cur = lines[i]
			}
			old := ""
			if i < len(r.prev) {
				old = r.prev[i]
			}
			if cur != old || rowW != r.prevRowW || col != r.prevCol || h != r.prevH {
				changed = append(changed, i)
			}
		}
		if len(changed) == 0 {
			return // zero bytes written when nothing changed
		}
		b.WriteString("\x1b[?2026h")
		for _, i := range changed {
			s := ""
			if i < len(lines) {
				s = lines[i]
			}
			b.WriteString(fmt.Sprintf("\x1b[%d;%dH%s\x1b[K", i+1, col, s))
		}
		b.WriteString("\x1b[?2026l")
	}
	prevCopy := make([]string, len(lines))
	copy(prevCopy, lines)
	r.prev = prevCopy
	r.prevRowW = rowW
	r.prevCol = col
	r.prevH = h
	_, _ = r.out.WriteString(b.String())
}

// RunPopup runs the interactive account switcher inside a tmux display-popup.
func RunPopup(ctx context.Context, opts PopupOptions) int {
	input := os.Stdin
	closeInput := func() {}
	if !term.IsTerminal(int(input.Fd())) {
		f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			return 1
		}
		input = f
		closeInput = func() { _ = f.Close() }
	}
	defer closeInput()

	oldState, err := term.MakeRaw(int(input.Fd()))
	if err != nil {
		return 1
	}
	defer term.Restore(int(input.Fd()), oldState)

	out := os.Stdout
	dark, pendingKeys := detectDarkBackground(input, out)
	pal := paletteForDark(dark)

	_, _ = out.WriteString("\x1b[?25l")
	defer out.WriteString("\x1b[0m\x1b[?25h")

	removeMarker := writePopupMarker(opts.Home, opts.Socket, opts.Session)
	defer removeMarker()

	renderer := &popupRenderer{out: out}

	home := strings.TrimSpace(opts.Home)
	socket := strings.TrimSpace(opts.Socket)
	session := strings.TrimSpace(opts.Session)
	clientTarget := resolvePopupClientTarget(ctx, socket, session, opts.Client)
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

	// Fast first-paint facts only (local DB index read; no per-account usage reads).
	accounts, _ := ListAccounts(ctx, home, provider)
	proxySt, proxyOK := func() (ProxyStatus, bool) {
		pctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
		defer cancel()
		return ctrl.Probe(pctx, panePID)
	}()

	var (
		sel         int
		selRef      string
		status      string
		statusKind  string
		busy        bool
		usageLoaded bool
	)

	actionCh := make(chan actionResult, 1)
	enrichCh := make(chan []AccountItem, 2)

	enrichNow := func(items []AccountItem) {
		go func() {
			ectx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			outItems := EnrichAccountsUsage(ectx, home, items)
			select {
			case enrichCh <- outItems:
			case <-ectx.Done():
			}
		}()
	}
	enrichNow(accounts)

	keyCh := make(chan string, 64)
	errCh := make(chan error, 1)
	rawCh := make(chan []byte, 64)
	go func() {
		buf := make([]byte, 256)
		for {
			n, rerr := input.Read(buf)
			if n > 0 {
				cp := append([]byte(nil), buf[:n]...)
				rawCh <- cp
			}
			if rerr != nil {
				errCh <- rerr
				return
			}
		}
	}()
	// Decode raw reads into complete logical keys so multi-key bursts are never
	// swallowed and split arrow-key CSI sequences are never mistaken for Esc.
	go func() {
		var pending []byte
		timer := time.NewTimer(time.Hour)
		if !timer.Stop() {
			<-timer.C
		}
		var timerC <-chan time.Time
		resetTimer := func(d time.Duration) {
			if !timer.Stop() && timerC != nil {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(d)
			timerC = timer.C
		}
		flushAvailable := func(flushEsc bool) {
			for len(pending) > 0 {
				key, rest, needMore := decodeOnePopupKey(pending, flushEsc)
				if needMore {
					break
				}
				pending = rest
				if key != "" {
					select {
					case keyCh <- key:
					case <-ctx.Done():
						return
					}
				}
			}
			if len(pending) > 0 && pending[0] == 0x1b {
				resetTimer(30 * time.Millisecond)
			} else {
				if !timer.Stop() && timerC != nil {
					select {
					case <-timer.C:
					default:
					}
				}
				timerC = nil
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case b, ok := <-rawCh:
				if !ok {
					return
				}
				pending = append(pending, b...)
				flushAvailable(false)
			case <-timerC:
				timerC = nil
				flushAvailable(true)
			}
		}
	}()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	currentRef := func() string {
		if proxyOK && proxySt.Current.AccountRef != "" {
			return proxySt.Current.AccountRef
		}
		return currentRegistryAccountRef(home, socket, session)
	}

	buildFrame := func() []string {
		w, h, szErr := term.GetSize(int(out.Fd()))
		if szErr != nil || w <= 0 {
			w = 80
		}
		if h <= 0 {
			h = 24
		}
		contentW := w - 4
		if contentW < 30 {
			contentW = w
		}

		lines := make([]string, 0, 32)
		lines = append(lines, rowWithWidth([]segment{
			{text: "切号与会话恢复", style: pal.accent},
			{text: "   " + session, style: pal.dim},
		}, contentW, pal.reset))

		modeText := "可用（不重启 CLI，秒级切换）"
		modeStyle := pal.ok
		if !proxyOK {
			modeText = "未接入当前代理（可选下方切号恢复）"
			modeStyle = pal.warn
		}
		curLabel := currentRef()
		for _, it := range accounts {
			if it.Ref == currentRef() {
				curLabel = fmt.Sprintf("#%s (%s)", it.CLIID, it.ProviderID)
				break
			}
		}
		lines = append(lines, rowWithWidth([]segment{
			{text: "当前: ", style: pal.dim},
			{text: curLabel, style: pal.ok},
			{text: "   无缝热切换: ", style: pal.dim},
			{text: modeText, style: modeStyle},
		}, contentW, pal.reset))

		if proxyOK {
			lines = append(lines, rowWithWidth([]segment{
				{text: fmt.Sprintf("代理状态: 在途请求 %d · 冷却等待 %d", proxySt.Inflight, proxySt.CooldownWaiters), style: pal.dim},
			}, contentW, pal.reset))
		} else {
			lines = append(lines, rowWithWidth([]segment{
				{text: provider + " · 快捷键 C-b a 可随时唤起本窗口", style: pal.dim},
			}, contentW, pal.reset))
		}
		if opts.Reason == "stall" {
			lines = append(lines, rowWithWidth([]segment{
				{text: "运行中长时间无 token 输出，疑似账号/上游卡住，建议切号。", style: pal.warn},
			}, contentW, pal.reset))
		}

		headerCount := len(lines)
		lines = append(lines, rowWithWidth([]segment{
			{text: "选择账号  (↑/↓ 或 j/k 选择)", style: pal.dim},
		}, contentW, pal.reset))

		footerLines := 2
		maxRows := h - headerCount - 2 - footerLines
		if maxRows < 2 {
			maxRows = 2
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
			lines = append(lines, rowWithWidth([]segment{{text: "未找到当前账号池下的启用账号", style: pal.dim}}, contentW, pal.reset))
		}
		loading := !usageLoaded
		for i := start; i < endIdx; i++ {
			it := accounts[i]
			isCur := it.Ref != "" && (it.Ref == currentRef() ||
				(proxyOK && it.CLIID != "" && it.CLIID == proxySt.Current.AccountID && it.ProviderID == proxySt.Current.ProviderID))
			segs := formatAccountSegments(it, i == sel, isCur, pal, loading)
			lines = append(lines, rowWithWidth(segs, contentW, pal.reset))
		}

		for len(lines) < h-footerLines {
			lines = append(lines, strings.Repeat(" ", contentW))
		}

		if busy {
			lines = append(lines, rowWithWidth([]segment{{text: status, style: pal.accent}}, contentW, pal.reset))

		} else if status != "" {
			stStyle := pal.ok
			if statusKind == "err" {
				stStyle = pal.danger
			} else if statusKind == "warn" {
				stStyle = pal.warn
			}
			lines = append(lines, rowWithWidth([]segment{{text: status, style: stStyle}}, contentW, pal.reset))
		} else {
			lines = append(lines, rowWithWidth([]segment{{text: "就绪", style: pal.dim}}, contentW, pal.reset))
		}

		footerText := "↑↓ 选号   Enter 切号   r 刷新   Esc 关闭"
		if proxyOK {
			footerText = "↑↓/j k 选号   Enter 切号   u 不打断在途   r 刷新   Esc 关闭"
		}
		lines = append(lines, rowWithWidth([]segment{{text: footerText, style: pal.dim}}, contentW, pal.reset))
		if len(lines) > h {
			lines = lines[:h]
		}
		return lines
	}

	render := func() { renderer.draw(buildFrame()) }
	// Start selection on the account currently in use (like a radio list), so
	// opening the popup never visually points at an unrelated account.
	initCur := currentRef()
	for i, it := range accounts {
		if (it.Ref != "" && it.Ref == initCur) ||
			(proxyOK && it.CLIID != "" && it.CLIID == proxySt.Current.AccountID && it.ProviderID == proxySt.Current.ProviderID) {
			sel = i
			selRef = it.Ref
			break
		}
	}
	if sel >= 0 && sel < len(accounts) && selRef == "" {
		selRef = accounts[sel].Ref
	}
	render() // instant first frame

	reloadBasic := func() {
		lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if st, ok := ctrl.Probe(lctx, panePID); ok {
			proxySt, proxyOK = st, true
		} else {
			proxyOK = false
		}
		if list, err := ListAccounts(lctx, home, provider); err == nil {
			usageByRef := make(map[string]AccountItem, len(accounts))
			for _, old := range accounts {
				usageByRef[old.Ref] = old
			}
			for i := range list {
				if old, ok := usageByRef[list[i].Ref]; ok {
					list[i].Plan = old.Plan
					list[i].RemainingPct = old.RemainingPct
					list[i].UsageLabel = old.UsageLabel
					list[i].ResetIn = old.ResetIn
				}
			}
			accounts = list
			if selRef != "" {
				for i, it := range accounts {
					if it.Ref == selRef {
						sel = i
						break
					}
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

	if pendingKeys != "" {
		rawCh <- []byte(pendingKeys)
	}

	for {
		select {
		case <-ctx.Done():
			return 0
		case <-errCh:
			return 0
		case enriched := <-enrichCh:
			byRef := make(map[string]AccountItem, len(enriched))
			for _, it := range enriched {
				byRef[it.Ref] = it
			}
			for i := range accounts {
				if u, ok := byRef[accounts[i].Ref]; ok {
					accounts[i].Plan = u.Plan
					accounts[i].RemainingPct = u.RemainingPct
					accounts[i].UsageLabel = u.UsageLabel
					accounts[i].ResetIn = u.ResetIn
				}
			}
			usageLoaded = true
			render()
		case <-ticker.C:
			if !busy {
				lctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
				if st, ok := ctrl.Probe(lctx, panePID); ok {
					proxySt, proxyOK = st, true
				} else {
					proxyOK = false
				}
				cancel()
				render()
			}
		case res := <-actionCh:
			busy = false
			if res.err != nil {
				status = "失败: " + res.err.Error()
				statusKind = "err"
				reloadBasic()
				render()
				continue
			}
			msg := res.message
			if msg == "" {
				msg = "切号操作已完成"
			}
			sessionToast(socket, session, clientTarget, msg)
			return 0
		case chunk := <-keyCh:
			if busy {
				continue
			}
			if chunk == "q" || chunk == "Q" || chunk == string([]byte{3}) {
				return 0
			}
			switch chunk {
			case "\r", "\n":
				if sel < 0 || sel >= len(accounts) {
					continue
				}
				item := accounts[sel]
				if item.Blocked {
					status = "该账号" + item.BlockLabel + "（认证失效，需重新登录），不能切号"
					statusKind = "warn"
					render()
					continue
				}
				if !proxyOK {
					status = "当前会话未接入热切换代理，本窗口不执行任何重启或命令操作"
					statusKind = "warn"
					render()
					continue
				}
				// Selecting the account already active is a no-op: just close cleanly
				// without aborting its in-flight streams.
				if item.Ref != "" && item.Ref == proxySt.Current.AccountRef {
					sessionToast(socket, session, clientTarget, "当前已是 #"+item.CLIID)
					return 0
				}
				target := item
				busy = true
				status = "正在切号到 #" + target.CLIID + "..."
				statusKind = ""
				render()
				go func() {
					actx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					defer cancel()
					outcome, sErr := ctrl.Switch(actx, panePID, target.Ref, true)
					if sErr != nil {
						actionCh <- actionResult{err: sErr}
						return
					}
					actionCh <- actionResult{message: fmt.Sprintf("已切到 #%s，会话与进程不变", outcome.To.AccountID)}
				}()
			case "\x1b[A", "\x1bOA", "k":
				if sel > 0 {
					sel--
					selRef = accounts[sel].Ref
				}
				status = ""
				statusKind = ""
				render()
			case "\x1b[B", "\x1bOB", "j":
				if sel < len(accounts)-1 {
					sel++
					selRef = accounts[sel].Ref
				}
				status = ""
				statusKind = ""
				render()
			case "\x1b":
				return 0
			case "u":
				if proxyOK && sel >= 0 && sel < len(accounts) {
					target := accounts[sel]
					if target.Blocked {
						status = "该账号" + target.BlockLabel + "，不可切号"
						statusKind = "warn"
						render()
						continue
					}
					if target.Ref != "" && target.Ref == proxySt.Current.AccountRef {
						sessionToast(socket, session, clientTarget, "当前已是 #"+target.CLIID)
						return 0
					}
					busy = true
					status = "正在平滑切到 #" + target.CLIID + "..."
					statusKind = ""
					render()
					go func() {
						actx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
						defer cancel()
						outcome, sErr := ctrl.Switch(actx, panePID, target.Ref, false)
						if sErr != nil {
							actionCh <- actionResult{err: sErr}
							return
						}
						actionCh <- actionResult{message: fmt.Sprintf("已切到 #%s（下一请求生效，未打断在途）", outcome.To.AccountID)}
					}()
				}
			case "r":
				reloadBasic()
				usageLoaded = false
				enrichNow(accounts)
				status = "已刷新列表，额度后台更新中"
				statusKind = ""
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

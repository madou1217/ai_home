package main

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/term"
)

// 全局终端写入锁与持久化租约（Alt-Screen + Raw 模式 + SGR 鼠标追踪）：
// 1. ofTermOutMu 严格串行化所有终端控制序列与帧输出，彻底杜绝过渡动画与视图切换并发写 stdout 导致的
//    CSI 逃逸序列交错、同步帧 (?2026h/?2026l) 撕裂以及终端鼠标指针形态乱跳（箭头/工字/手指）。
// 2. ofLeaseMu 以幂等状态机管理跨 Tab 持久化租约（替代容易泄漏的深度计数），确保切换期间
//    Raw 模式（ECHO=OFF）、Alt-Screen（?1049h）与鼠标追踪（?1000h?1006h）连续保持 0 中断；
//    仅在用户真正退出 aih 或交接给外部 CLI/tmux 会话时统一执行一次完整干净退屏与 termios 恢复。
var (
	ofTermOutMu sync.Mutex

	ofLeaseMu       sync.Mutex
	ofLeaseActive   bool
	ofLeasePending  bool
	ofLeaseOut      io.Writer

	ofRawMu        sync.Mutex
	ofRawActive    bool
	ofRawFD        int
	ofRawOrigState *term.State
)

const ofTerminalTeardownSeq = "\x1b[?2026l\x1b[0m\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[2J\x1b[H\x1b[?25h\x1b[?1049l\r\x1b[K"

func ofTermWrite(w io.Writer, s string) error {
	if w == nil || s == "" {
		return nil
	}
	ofTermOutMu.Lock()
	_, err := io.WriteString(w, s)
	ofTermOutMu.Unlock()
	return err
}

func ofIsAltScreenHeld() bool {
	ofLeaseMu.Lock()
	held := ofLeaseActive
	ofLeaseMu.Unlock()
	return held
}

// ofTerminalRawAcquire 获取终端 Raw 模式租约（进程内唯一真源，避免跨 Tab 切换时
// term.Restore 短暂恢复 ECHO=ON 导致鼠标点击在过渡期回显 ^[[<0;...M 造成整屏剧烈抖动）。
// 独立退出时若无跨视图持久化租约，release 会立即恢复原 termios；若已晋升为跨视图切换，
// 原 termios 所有权自动移交给外层持久化租约，直至最终离开 aih 或附着外部会话时再统一恢复。
func ofTerminalRawAcquire(stdin *os.File) (func(), error) {
	if stdin == nil {
		return func() {}, nil
	}
	fd := int(stdin.Fd())
	ofRawMu.Lock()
	if ofRawActive && ofRawFD == fd {
		ofRawMu.Unlock()
		return func() {}, nil
	}
	prev, err := term.MakeRaw(fd)
	if err != nil {
		ofRawMu.Unlock()
		return nil, err
	}
	ofRawActive = true
	ofRawFD = fd
	ofRawOrigState = prev
	ofRawMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			if ofIsAltScreenHeld() {
				// 仍在跨视图持久化租约内：严禁在切换间隙关闭 Raw 模式（防止 ECHO 抖动）。
				return
			}
			ofRestoreTerminalRawLocked()
		})
	}, nil
}

func ofRestoreTerminalRawLocked() {
	ofRawMu.Lock()
	defer ofRawMu.Unlock()
	if !ofRawActive {
		return
	}
	if ofRawOrigState != nil {
		_ = term.Restore(ofRawFD, ofRawOrigState)
	}
	ofRawActive = false
	ofRawOrigState = nil
	ofRawFD = 0
}

func ofTerminalEnterModes() string {
	modes := "\x1b[?1049h\x1b[0m\x1b[?25l\x1b[?2004h"
	if os.Getenv("AIH_MOUSE") != "0" {
		modes += "\x1b[?1000h\x1b[?1006h"
	}
	return modes
}

// ofHoldPendingAltScreen 在旧视图关闭前幂等锁定持久化 Alt-Screen 与 Raw 租约（供 runOFNavLoop 接管），
// 绝不重复累加引用计数、绝不重复下发模式切换指令。
func ofHoldPendingAltScreen(output io.Writer) {
	if output == nil || !terminalWriterIsTTY(output) {
		return
	}
	ofLeaseMu.Lock()
	if ofLeaseActive {
		if ofLeaseOut == nil {
			ofLeaseOut = output
		}
		ofLeaseMu.Unlock()
		return
	}
	ofLeaseActive = true
	ofLeasePending = true
	ofLeaseOut = output
	ofLeaseMu.Unlock()

	handoffTerminalActivity()
	_ = ofTermWrite(output, ofTerminalEnterModes())
}

// ofAdoptOrHoldAltScreen 在外层 runOFNavLoop 入口接管或开启持久化租约；
// 返回的 release() 仅在用户真正退出 aih 时执行一次完整干净退屏 + termios 恢复。
func ofAdoptOrHoldAltScreen(output io.Writer) func() {
	if output == nil || !terminalWriterIsTTY(output) {
		return func() {}
	}
	needEnter := false
	ofLeaseMu.Lock()
	if !ofLeaseActive {
		ofLeaseActive = true
		ofLeasePending = false
		ofLeaseOut = output
		needEnter = true
	} else {
		ofLeasePending = false
		if ofLeaseOut == nil {
			ofLeaseOut = output
		}
	}
	ofLeaseMu.Unlock()
	if needEnter {
		handoffTerminalActivity()
		_ = ofTermWrite(output, ofTerminalEnterModes())
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			ofReleaseTerminalLease(output)
		})
	}
}

// ofReleaseTerminalLeaseForExec 在从跨视图会话直接附着 tmux / 启动子 CLI 前释放全部 TUI 租约。
func ofReleaseTerminalLeaseForExec(output io.Writer) {
	ofReleaseTerminalLease(output)
}

func ofReleaseTerminalLease(fallback io.Writer) {
	ofStopActiveTransitionImmediate()
	ofStopTransitionDrain()

	ofLeaseMu.Lock()
	wasActive := ofLeaseActive
	w := ofLeaseOut
	ofLeaseActive = false
	ofLeasePending = false
	ofLeaseOut = nil
	ofLeaseMu.Unlock()

	if w == nil {
		w = fallback
	}
	ofClearActiveGraphics(w)
	if wasActive {
		_ = ofTermWrite(w, ofTerminalTeardownSeq)
	}
	ofRestoreTerminalRawLocked()
}

// terminalScreen owns the alternate screen, modes and frame cache. It never
// wraps stdio or reads stdin; the input pump is stopped before Close/attach.
// Mouse tracking is button-only (not motion), so ordinary selection remains
// available with the terminal's Shift modifier. AIH_MOUSE=0 opts out entirely.
type terminalScreen struct {
	output        io.Writer
	width, height int
	lines         []string
	mouse         bool
	borrowedAlt   bool
	activeGraphic *ofImagePlacement
	closed        sync.Once
}

func terminalInteractive(input io.Reader, output io.Writer) bool {
	file, ok := input.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) || !terminalWriterIsTTY(output) || os.Getenv("AIH_TUI") == "0" {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(os.Getenv("TERM")))
	if name == "dumb" {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	for _, prefix := range []string{"xterm", "tmux", "screen", "rxvt", "kitty", "alacritty", "wezterm", "foot", "iterm", "vte", "konsole"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	// Unknown/legacy terminals get a stable snapshot, not unsupported cursor,
	// alternate-screen or mouse sequences. Capability claims may opt in.
	return os.Getenv("COLORTERM") == "truecolor" && name != "vt100" && name != "vt220"
}

func openTerminalScreen(output io.Writer) *terminalScreen {
	handoffTerminalActivity()
	borrowed := ofIsAltScreenHeld()
	s := &terminalScreen{output: output, mouse: os.Getenv("AIH_MOUSE") != "0", borrowedAlt: borrowed}
	if !borrowed {
		// 仅独立首次进入 TUI 时下发完整模式序列；复用持久化租约期间模式始终保持锁定，
		// 绝不重复发送 ?1049h / ?1000h 扰动终端指针或与过渡帧冲突。
		modes := "\x1b[?1049h\x1b[0m\x1b[?25l\x1b[?2004h"
		if s.mouse {
			modes += "\x1b[?1000h\x1b[?1006h"
		}
		_ = ofTermWrite(output, modes)
	}
	return s
}

func (s *terminalScreen) Close() {
	s.closed.Do(func() {
		ofClearActiveGraphics(s.output)
		s.activeGraphic = nil
		if s.borrowedAlt || ofIsAltScreenHeld() {
			// 外层跨视图租约仍持有 Alt-Screen 与鼠标模式：保持零干扰，绝不插入孤立控制序列。
			return
		}
		_ = ofTermWrite(s.output, ofTerminalTeardownSeq)
	})
}

func (s *terminalScreen) Draw(lines []string, width, height int) error {
	return s.DrawWithGraphic(lines, width, height, nil)
}

func (s *terminalScreen) DrawWithGraphic(lines []string, width, height int, graphic *ofImagePlacement) error {
	// 若当前正运行 AI HOME 流光过渡加载页，在首次正式绘制前从容收束并原子接管屏幕。
	ofCompleteActiveTransition()

	width, height = maxInt(1, width), maxInt(1, height)
	var body strings.Builder
	graphicChanged := !s.activeGraphic.sameGeometry(graphic)

	// 先清理旧原生图层，彻底杜绝切换条目或离开图片视图后的图形残影。
	if s.activeGraphic != nil && (graphic == nil || graphicChanged) {
		if s.activeGraphic.Proto == ofImgProtoKitty {
			body.WriteString(ofBuildKittyDeleteSeq(s.activeGraphic.TmuxWrap))
		} else if s.activeGraphic.Proto == ofImgProtoITerm2 {
			// iTerm2 依赖覆写原区域字符格来清除旧图
			s.lines = nil
		}
	}

	fullRepaint := s.lines == nil || width != s.width || height != s.height
	if fullRepaint {
		s.lines = nil
		if !s.borrowedAlt {
			body.WriteString("\x1b[2J\x1b[H")
		} else {
			// 复用的 Alt-Screen 绝不先发 \x1b[2J 白屏清空：直接逐行原子覆写 + 尾行清零，零屏闪。
			body.WriteString("\x1b[H")
		}
	}
	next := make([]string, minInt(len(lines), height))
	overlayRowsTouched := false
	for i := range next {
		// Keep the last physical column unused. This avoids delayed autowrap
		// and the bottom-right scroll even on terminals ignoring synchronized IO.
		next[i] = ofCut(terminalCellText(lines[i]), maxInt(0, width-1))
		if !fullRepaint && i < len(s.lines) && s.lines[i] == next[i] {
			continue
		}
		if graphic != nil && i+1 >= graphic.Row && i+1 < graphic.Row+graphic.Rows {
			overlayRowsTouched = true
		}
		fmt.Fprintf(&body, "\x1b[%d;1H\x1b[0m%s\x1b[0m\x1b[K", i+1, next[i])
	}
	if fullRepaint && len(next) < height {
		for r := len(next) + 1; r <= height; r++ {
			fmt.Fprintf(&body, "\x1b[%d;1H\x1b[0m\x1b[K", r)
		}
	} else if len(next) < len(s.lines) {
		fmt.Fprintf(&body, "\x1b[%d;1H\x1b[J", len(next)+1)
	}

	// 仅在图层变化、整屏重绘或所在行被字符覆写时才在同步帧末尾精准贴图，静默心跳零重传零闪烁。
	if graphic != nil && len(graphic.PNGBytes) > 0 && (graphicChanged || fullRepaint || overlayRowsTouched) {
		switch graphic.Proto {
		case ofImgProtoKitty:
			if s.activeGraphic != nil && s.activeGraphic.Proto == ofImgProtoKitty && !graphicChanged {
				body.WriteString(ofBuildKittyDeleteSeq(graphic.TmuxWrap))
			}
			body.WriteString(ofBuildKittyTransmitSeq(graphic))
			ofMarkGraphicRendered(graphic.Proto, graphic.TmuxWrap)
		case ofImgProtoITerm2:
			body.WriteString(ofBuildITerm2TransmitSeq(graphic))
			ofMarkGraphicRendered(graphic.Proto, graphic.TmuxWrap)
		}
	}
	if body.Len() == 0 {
		s.activeGraphic = graphic
		return nil
	}
	if err := ofTermWrite(s.output, "\x1b[?2026h"+body.String()+"\x1b[?2026l"); err != nil {
		return err
	}
	s.width, s.height, s.lines = width, height, next
	s.activeGraphic = graphic
	return nil
}

func terminalMotionEnabled() bool {
	return os.Getenv("AIH_MOTION") != "0" && os.Getenv("AIH_REDUCED_MOTION") != "1" && os.Getenv("TERM") != "dumb"
}

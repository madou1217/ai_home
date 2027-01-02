package main

// commandActivity owns only compact lifecycle feedback on a human terminal.
// It never wraps stdio (children must retain their real TTY descriptors), reads
// input, changes raw mode, or invents a percentage for unmeasured work.
import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// Some legacy help/report adapters only receive a Writer, not the runtime.
// Screen ownership must still stop this process's heartbeat before painting.
var terminalActivityOwner struct {
	sync.Mutex
	current *commandActivity
}

func handoffTerminalActivity() {
	terminalActivityOwner.Lock()
	activity := terminalActivityOwner.current
	terminalActivityOwner.Unlock()
	activity.handoff()
}

// clearTerminalActivityLine clears any in-place transient stderr progress line
// before a non-fullscreen command writes to stdout, preventing stdout's top bar
// from being appended onto the transient line and wrapping off-screen.
func clearTerminalActivityLine() {
	terminalActivityOwner.Lock()
	activity := terminalActivityOwner.current
	terminalActivityOwner.Unlock()
	activity.clearLiveForOutput()
}

type commandActivity struct {
	mu            sync.Mutex
	output        io.Writer
	label         string
	phase         string
	started       time.Time
	changed       time.Time
	width         int
	palette       pickerPalette
	live          bool
	suppressWatch bool
	detached      bool
	requests      int
	stop          chan struct{}
	stopped       chan struct{}
	stopOnce      sync.Once
}

func startCommandActivity(arguments []string, runtime commandRuntime) *commandActivity {
	label, startupOnly := commandActivityPolicy(arguments)
	if label == "" || !terminalWriterIsTTY(runtime.stdout) || !terminalWriterIsTTY(runtime.stderr) {
		return nil
	}
	now := time.Now()
	activity := &commandActivity{
		output: runtime.stderr, label: label, phase: label + " · 执行中",
		started: now, changed: now, width: commandActivityWidth(runtime.stderr),
		palette: newPickerPalette(), stop: make(chan struct{}), stopped: make(chan struct{}),
	}
	terminalActivityOwner.Lock()
	terminalActivityOwner.current = activity
	terminalActivityOwner.Unlock()
	activity.liveStatus("…", label+" · 正在准备", ofDim)
	go activity.watch()
	if startupOnly {
		activity.handoff()
	}
	return activity
}

func (activity *commandActivity) watch() {
	defer close(activity.stopped)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-activity.stop:
			return
		case now := <-ticker.C:
			activity.mu.Lock()
			if !activity.detached && !activity.suppressWatch && now.Sub(activity.changed) >= 2*time.Second {
				phase := activity.phase
				if activity.requests > 0 {
					phase = "等待 Server 响应"
				}
				activity.liveStatus("…", phase+" · 已用时 "+activity.elapsed()+" · Ctrl+C 中断", ofDim)
				activity.changed = now
			}
			activity.mu.Unlock()
		}
	}
}

// line commits one complete, width-bounded result row.
func (activity *commandActivity) line(mark, message string, color [3]int) {
	activity.write(mark, message, color, false)
}

// liveStatus updates one transient status line in place. Terminal-owning child
// processes call handoff first, so a heartbeat never appends scrollback lines
// while a picker, tmux client or native TUI owns the terminal.
func (activity *commandActivity) liveStatus(mark, message string, color [3]int) {
	activity.write(mark, message, color, true)
}

func (activity *commandActivity) write(mark, message string, color [3]int, live bool) {
	if ofIsAltScreenHeld() {
		return
	}
	width := maxInt(1, activity.width-2)
	text := mark + " " + strings.TrimSpace(stripANSI(message))
	rendered := "  " + ofInk(activity.palette, stripANSI(ofCut(text, width)), color)
	if activity.live {
		_, _ = fmt.Fprint(activity.output, "\r\x1b[2K")
	}
	if live {
		_, _ = fmt.Fprint(activity.output, rendered)
	} else {
		_, _ = fmt.Fprintln(activity.output, rendered)
	}
	activity.live = live
}

func commandActivityWidth(output io.Writer) int {
	if file, ok := output.(interface{ Fd() uintptr }); ok {
		if width, _, err := term.GetSize(int(file.Fd())); err == nil && width > 0 {
			return width
		}
	}
	return 80
}

func (activity *commandActivity) elapsed() string {
	return time.Since(activity.started).Round(100 * time.Millisecond).String()
}

func (activity *commandActivity) stage(label string) {
	if activity == nil {
		return
	}
	activity.mu.Lock()
	defer activity.mu.Unlock()
	if activity.detached {
		return
	}
	activity.phase = label
	activity.changed = time.Now()
	activity.line("…", label, ofDim)
}

func (activity *commandActivity) result(label string, warning bool) {
	if activity == nil {
		return
	}
	activity.mu.Lock()
	defer activity.mu.Unlock()
	if activity.detached {
		return
	}
	activity.changed = time.Now()
	if warning {
		activity.line("!", label, ofWarn)
	} else {
		activity.line("✓", label, ofGood)
	}
}

func (activity *commandActivity) clearLiveForOutput() {
	if activity == nil || ofIsAltScreenHeld() {
		return
	}
	activity.mu.Lock()
	defer activity.mu.Unlock()
	if activity.detached {
		return
	}
	if activity.live {
		_, _ = fmt.Fprint(activity.output, "\r\x1b[2K")
		activity.live = false
	}
	activity.suppressWatch = true
}

// handoff stops all feedback before an existing TUI, prompt or stream owns the
// terminal. No footer is printed after the owner exits, including native CLIs.
func (activity *commandActivity) handoff() {
	if activity == nil {
		return
	}
	activity.mu.Lock()
	if activity.live {
		_, _ = fmt.Fprint(activity.output, "\r\x1b[2K")
		activity.live = false
	}
	activity.detached = true
	activity.mu.Unlock()
	activity.stopOnce.Do(func() { close(activity.stop) })
	<-activity.stopped
}

func (activity *commandActivity) finish(code int) {
	if activity == nil {
		return
	}
	defer func() {
		terminalActivityOwner.Lock()
		if terminalActivityOwner.current == activity {
			terminalActivityOwner.current = nil
		}
		terminalActivityOwner.Unlock()
	}()
	activity.stopOnce.Do(func() { close(activity.stop) })
	<-activity.stopped
	activity.mu.Lock()
	defer activity.mu.Unlock()
	if activity.detached {
		return
	}
	message := activity.label + " · 执行结束 · 用时 " + activity.elapsed()
	mark, color := "✓", ofGood
	if code == 130 || code == 143 || code == 129 {
		mark, color = "!", ofWarn
		message = activity.label + " · 已中断 · 用时 " + activity.elapsed()
	} else if code != 0 {
		mark, color = "!", ofWarn
		message = fmt.Sprintf("%s · 未完成（退出码 %d）· 用时 %s", activity.label, code, activity.elapsed())
	}
	activity.line(mark, message, color)
}

// withCommandActivityHTTP preserves the concrete *http.Client and all of its
// settings: AGY, for example, clones it to extend only the timeout. Only this
// runtime's transport is decorated; http.DefaultTransport is never mutated.
func withCommandActivityHTTP(runtime commandRuntime) commandRuntime {
	client, ok := runtime.managementAPI.(*http.Client)
	if !ok || runtime.activity == nil {
		return runtime
	}
	copy := *client
	transport := copy.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	copy.Transport = commandActivityTransport{base: transport, activity: runtime.activity}
	runtime.managementAPI = &copy
	return runtime
}

// commandActivityTransport reports waiting without logging request URLs,
// queries, headers, bodies or credentials, including overlapping requests.
type commandActivityTransport struct {
	base     http.RoundTripper
	activity *commandActivity
}

func (transport commandActivityTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	activity := transport.activity
	activity.mu.Lock()
	activity.requests++
	activity.mu.Unlock()
	defer func() {
		activity.mu.Lock()
		activity.requests--
		activity.mu.Unlock()
	}()
	return transport.base.RoundTrip(request)
}

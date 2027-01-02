// Package titlehost supervises the independent terminal-title renderer child
// process. The long-lived session host (tmux attach launcher, foreground CLI or
// native-terminal supervisor) only keeps the renderer alive: the renderer
// itself runs the title facts/rotator loop in a separate executable. When the
// on-disk executable is replaced, the host restarts the renderer with the new
// binary, so title rendering changes apply to running sessions without
// reopening or reattaching them.
package titlehost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

// Command is the hidden CLI entry that runs the renderer loop in-process.
const Command = "__title-render"

const (
	defaultPollInterval = time.Second
	childStopTimeout    = 750 * time.Millisecond
	restartBackoffMin   = 300 * time.Millisecond
	restartBackoffMax   = 5 * time.Second
)

// Config is the one-line JSON envelope handed to the renderer over stdin.
type Config struct {
	Mode     string          `json:"mode"`
	Provider json.RawMessage `json:"provider,omitempty"`
	Native   json.RawMessage `json:"native,omitempty"`
}

// EventLine is one event line handed to the renderer over stdin after Config.
type EventLine struct {
	AccountSwitch *sessionevents.AccountSwitch `json:"accountSwitch,omitempty"`
}

// EncodeConfig marshals a renderer configuration for mode ("provider" or
// "native").
func EncodeConfig(mode string, payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	switch mode {
	case "provider":
		return json.Marshal(Config{Mode: mode, Provider: raw})
	case "native":
		return json.Marshal(Config{Mode: mode, Native: raw})
	default:
		return nil, errors.New("titlehost: unknown renderer mode")
	}
}

// Options configures one supervised renderer.
type Options struct {
	Config     []byte
	Stdout     io.Writer
	Events     <-chan sessionevents.AccountSwitch
	Executable string

	// poll overrides the binary hot-swap check interval (tests only).
	poll time.Duration
}

// Start launches the renderer child and keeps it alive. It watches the
// executable path and restarts the child when the file on disk is replaced.
// The returned stop function terminates the child and waits for it; it is safe
// to call more than once.
func Start(ctx context.Context, opts Options) func() {
	if len(opts.Config) == 0 {
		return func() {}
	}
	exePath := strings.TrimSpace(opts.Executable)
	if exePath == "" {
		path, err := os.Executable()
		if err != nil || strings.TrimSpace(path) == "" {
			return func() {}
		}
		exePath = path
	}
	poll := opts.poll
	if poll <= 0 {
		poll = defaultPollInterval
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	sup := &supervisor{
		ctx:     runCtx,
		exePath: exePath,
		config:  opts.Config,
		stdout:  opts.Stdout,
		events:  opts.Events,
		poll:    poll,
	}
	go func() {
		defer close(done)
		sup.run()
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

type supervisor struct {
	ctx     context.Context
	exePath string
	config  []byte
	stdout  io.Writer
	events  <-chan sessionevents.AccountSwitch
	poll    time.Duration
}

// executableStamp fingerprints the on-disk renderer executable. Atomic rename
// changes the inode while some build/install paths rewrite the file in place
// and keep the inode; checking size and mtime as well catches both.
type executableStamp struct {
	info    os.FileInfo
	size    int64
	modTime time.Time
}

func statExecutable(path string) (executableStamp, error) {
	info, err := os.Stat(path)
	if err != nil {
		return executableStamp{}, err
	}
	return executableStamp{info: info, size: info.Size(), modTime: info.ModTime()}, nil
}

func (s executableStamp) same(other executableStamp) bool {
	if s.info == nil || other.info == nil {
		return false
	}
	if !os.SameFile(s.info, other.info) {
		return false
	}
	return s.size == other.size && s.modTime.Equal(other.modTime)
}

type rendererChild struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	wait     chan error
	stopPump chan struct{}
}

func (s *supervisor) run() {
	ticker := time.NewTicker(s.poll)
	defer ticker.Stop()
	var (
		child    *rendererChild
		waitCh   <-chan error
		restart  *time.Timer
		restartC <-chan time.Time
		backoff  = restartBackoffMin
		binStamp executableStamp
	)
	if stamp, err := statExecutable(s.exePath); err == nil {
		binStamp = stamp
	}

	scheduleRestart := func() {
		if restart != nil {
			return
		}
		restart = time.NewTimer(backoff)
		restartC = restart.C
		backoff = min(backoff*2, restartBackoffMax)
	}
	startChild := func() {
		c, err := launchChild(s.exePath, s.config, s.stdout, s.events)
		if err != nil {
			scheduleRestart()
			return
		}
		child = c
		waitCh = c.wait
		backoff = restartBackoffMin
		if stamp, statErr := statExecutable(s.exePath); statErr == nil {
			binStamp = stamp
		}
	}
	startChild()

	for {
		select {
		case <-s.ctx.Done():
			if restart != nil {
				restart.Stop()
			}
			stopChild(child)
			return
		case <-waitCh:
			child = nil
			waitCh = nil
			scheduleRestart()
		case <-restartC:
			restart = nil
			restartC = nil
			if child == nil {
				startChild()
			}
		case <-ticker.C:
			stamp, err := statExecutable(s.exePath)
			if err != nil {
				continue
			}
			if binStamp.info != nil && binStamp.same(stamp) {
				continue
			}
			binStamp = stamp
			if child != nil {
				stopChild(child)
				child = nil
				waitCh = nil
			}
			if restart != nil {
				restart.Stop()
				restart = nil
				restartC = nil
			}
			backoff = restartBackoffMin
			startChild()
		}
	}
}

func launchChild(exePath string, config []byte, stdout io.Writer, events <-chan sessionevents.AccountSwitch) (*rendererChild, error) {
	stdinRead, stdinWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exePath, Command)
	cmd.Stdin = stdinRead
	cmd.Stdout = stdout
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdinRead.Close()
		_ = stdinWrite.Close()
		return nil, err
	}
	_ = stdinRead.Close()
	child := &rendererChild{
		cmd:      cmd,
		stdin:    stdinWrite,
		wait:     make(chan error, 1),
		stopPump: make(chan struct{}),
	}
	go func() {
		waitErr := cmd.Wait()
		close(child.stopPump)
		child.wait <- waitErr
	}()
	go pumpRendererInput(stdinWrite, config, events, child.stopPump)
	return child, nil
}

func pumpRendererInput(stdin io.WriteCloser, config []byte, events <-chan sessionevents.AccountSwitch, stop <-chan struct{}) {
	defer stdin.Close()
	line := append(append([]byte(nil), config...), '\n')
	if _, err := stdin.Write(line); err != nil {
		return
	}
	for {
		select {
		case <-stop:
			return
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			payload, err := json.Marshal(EventLine{AccountSwitch: &event})
			if err != nil {
				continue
			}
			if _, err := stdin.Write(append(payload, '\n')); err != nil {
				return
			}
		}
	}
}

func stopChild(child *rendererChild) {
	if child == nil {
		return
	}
	_ = child.stdin.Close()
	timer := time.NewTimer(childStopTimeout)
	defer timer.Stop()
	select {
	case <-child.wait:
		return
	case <-timer.C:
	}
	_ = child.cmd.Process.Kill()
	<-child.wait
}

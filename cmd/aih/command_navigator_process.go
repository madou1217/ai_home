package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	goruntime "runtime"
	"strings"
	"time"

	"golang.org/x/term"
)

type navigatorCommandResult struct {
	code int
	err  error
}

// The parent input pump must be stopped and raw mode restored before this
// boundary. Children retain actual TTY descriptors, including ASCII wrappers.
// A crash or context cancellation cannot leave the caller in the child's mode.
func runNavigatorCommand(ctx context.Context, runtime commandRuntime, entry *navigatorEntry) (result navigatorCommandResult) {
	action := navigatorEntryAction(entry)
	if len(action.args) == 0 {
		return navigatorCommandResult{code: -1, err: errors.New("此入口不从导航直接执行")}
	}
	input, ok := runtime.stdin.(*os.File)
	if !ok {
		return navigatorCommandResult{code: -1, err: errors.New("子视图需要真实终端输入")}
	}
	output, err := navigatorProcessWriter(runtime.stdout)
	if err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	stderr, err := navigatorProcessWriter(runtime.stderr)
	if err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	previous, err := term.GetState(int(input.Fd()))
	if err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	started := false
	defer func() {
		if started {
			if result.code < 0 {
				// A signal-killed child may still own the alternate screen.
				(&terminalScreen{output: runtime.stdout}).Close()
			} else {
				// A normal child already restored 1049. Sending 1049l again
				// restores the saved cursor twice on some terminals and lets
				// later output overwrite half the previous report.
				_, _ = io.WriteString(runtime.stdout, "\x1b[?2026l\x1b[0m\x1b[?1000l\x1b[?1006l\x1b[?2004l\x1b[?25h")
			}
		}
		_ = term.Restore(int(input.Fd()), previous)
	}()
	executable, err := os.Executable()
	if err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	_, _ = fmt.Fprintln(runtime.stdout, "› aih "+strings.Join(action.args, " "))
	child := exec.CommandContext(ctx, executable, action.args...)
	child.Stdin, child.Stdout, child.Stderr = input, output, stderr
	// Navigation promises an inspectable view, including reports shorter than
	// the terminal. This per-child setting never changes the caller's shell.
	child.Env = make([]string, 0, len(os.Environ())+1)
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "AIH_PAGER=") {
			child.Env = append(child.Env, variable)
		}
	}
	child.Env = append(child.Env, "AIH_PAGER=1")
	child.Cancel = func() error {
		if child.Process == nil {
			return os.ErrProcessDone
		}
		if goruntime.GOOS == "windows" {
			return child.Process.Kill()
		}
		return child.Process.Signal(os.Interrupt)
	}
	child.WaitDelay = 2 * time.Second
	if err = child.Start(); err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	started = true
	err = child.Wait()
	if err == nil {
		return navigatorCommandResult{}
	}
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		return navigatorCommandResult{code: exited.ExitCode()}
	}
	return navigatorCommandResult{code: -1, err: err}
}

func navigatorProcessWriter(writer io.Writer) (*os.File, error) {
	if file, ok := writer.(*os.File); ok {
		return file, nil
	}
	if handle, ok := writer.(interface{ Fd() uintptr }); ok {
		for _, file := range []*os.File{os.Stdout, os.Stderr} {
			if file.Fd() == handle.Fd() {
				return file, nil
			}
		}
	}
	return nil, errors.New("子视图需要原始终端输出描述符，不能通过管道代替")
}

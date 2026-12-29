package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/accountwriterlease"
)

func TestHardShutdownGuardDoesNotFireBeforeShutdownStarts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exitCh := make(chan int, 2)
	stop := installHardShutdownGuardWithSignals(ctx, make(chan os.Signal, 4), 60*time.Millisecond, func(code int) {
		exitCh <- code
	})
	defer stop()

	time.Sleep(150 * time.Millisecond)
	select {
	case code := <-exitCh:
		t.Fatalf("guard fired before shutdown started with code %d", code)
	default:
	}

	cancel()
	select {
	case code := <-exitCh:
		if code != 0 {
			t.Fatalf("hard ceiling exit code = %d, want 0 (non-zero respawns old binary via KeepAlive.SuccessfulExit=false)", code)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("hard ceiling did not fire after shutdown context canceled")
	}
}

func TestHardShutdownGuardSecondSignalExitsZeroImmediately(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigCh := make(chan os.Signal, 4)
	exitCh := make(chan int, 2)
	stop := installHardShutdownGuardWithSignals(ctx, sigCh, 5*time.Second, func(code int) {
		exitCh <- code
	})
	defer stop()

	cancel()
	// Give guard goroutine time to enter phase 2.
	time.Sleep(30 * time.Millisecond)
	sigCh <- syscall.SIGTERM

	select {
	case code := <-exitCh:
		if code != 0 {
			t.Fatalf("second-signal exit code = %d, want 0", code)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("second signal during shutdown did not trigger immediate exit(0)")
	}
}

func TestHardShutdownGuardStopIsIdempotentAndPreventsExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exitCh := make(chan int, 2)
	stop := installHardShutdownGuardWithSignals(ctx, make(chan os.Signal, 4), 150*time.Millisecond, func(code int) {
		exitCh <- code
	})

	cancel()
	time.Sleep(20 * time.Millisecond)
	doneStop := make(chan struct{})
	go func() {
		stop()
		stop()
		close(doneStop)
	}()
	select {
	case <-doneStop:
	case <-time.After(1 * time.Second):
		t.Fatal("stop() blocked or was not idempotent")
	}

	time.Sleep(250 * time.Millisecond)
	select {
	case code := <-exitCh:
		t.Fatalf("guard fired after stop() with code %d", code)
	default:
	}
}

func TestCloseWriterLeaseBoundedReleasesLease(t *testing.T) {
	home := t.TempDir()
	lease, err := accountwriterlease.Acquire(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := closeWriterLeaseBounded(lease, 1*time.Second); err != nil {
		t.Fatalf("closeWriterLeaseBounded failed: %v", err)
	}
	second, err := accountwriterlease.Acquire(home)
	if err != nil {
		t.Fatalf("new owner could not acquire writer lease immediately after bounded close: %v", err)
	}
	_ = second.Close()
}

func TestHardShutdownGuardProductionOSExitInSubprocess(t *testing.T) {
	if os.Getenv("AIH_GUARD_SUBPROCESS") == "1" {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(20 * time.Millisecond)
			cancel()
		}()
		// Real os.Exit callback: process must terminate with exit code 0 when hard ceiling fires.
		_ = installHardShutdownGuard(ctx, 80*time.Millisecond, os.Exit)
		// Simulate an unjoinable shutdown defer that would otherwise sleep forever.
		select {}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHardShutdownGuardProductionOSExitInSubprocess$")
	cmd.Env = append(os.Environ(), "AIH_GUARD_SUBPROCESS=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("subprocess did not exit cleanly (code 0) via real os.Exit: err=%v stderr=%s", err, stderr.String())
	}
	if elapsed > 5*time.Second {
		t.Fatalf("subprocess took too long to exit via hard ceiling: %v", elapsed)
	}
}

func TestProcessExitReleasesFlockEvenWhenLeaseMutexHeld(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("flock test uses unix semantics; Windows lock release covered by process handle close")
	}
	home := ""
	if os.Getenv("AIH_FLOCK_HELPER") != "1" {
		home = t.TempDir()
	}
	if os.Getenv("AIH_FLOCK_HELPER") == "1" {
		runFlockStuckHelper(os.Getenv("AIH_FLOCK_HOME"))
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessExitReleasesFlockEvenWhenLeaseMutexHeld$")
	cmd.Env = append(os.Environ(), "AIH_FLOCK_HELPER=1", "AIH_FLOCK_HOME="+home)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()

	scanner := bufio.NewScanner(stdoutPipe)
	gotLine := make(chan string, 1)
	go func() {
		if scanner.Scan() {
			gotLine <- scanner.Text()
		}
	}()

	select {
	case line := <-gotLine:
		if line != "stuck-close-ready" {
			t.Fatalf("unexpected helper line: %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not reach stuck-close state")
	}

	// 1. While old holder process is still alive (close timed out, Guard.Do holding l.mu),
	//    a new server MUST see ErrBusy — lock is genuinely contended.
	if _, err := accountwriterlease.Acquire(home); !errors.Is(err, accountwriterlease.ErrBusy) {
		t.Fatalf("expected ErrBusy while old holder alive with stuck lease mutex, got %v", err)
	}

	// 2. Old holder exits (as hard guard os.Exit(0) does after bounded close timeout).
	_, _ = io.WriteString(stdinPipe, "exit\n")
	_ = stdinPipe.Close()
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("old holder exited non-zero: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("old holder did not exit after permission to os.Exit(0)")
	}

	// 3. Kernel flock must now be immediately free to the successor (no 45s busy storm).
	deadline := time.Now().Add(2 * time.Second)
	for {
		next, err := accountwriterlease.Acquire(home)
		if err == nil {
			_ = next.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("successor could not acquire writer lease after old process exit: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func runFlockStuckHelper(home string) {
	lease, err := accountwriterlease.Acquire(home)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper acquire failed: %v\n", err)
		os.Exit(2)
	}
	guard, err := lease.Borrow(home)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper borrow failed: %v\n", err)
		os.Exit(2)
	}
	enteredDo := make(chan struct{})
	var once sync.Once
	go func() {
		_ = guard.Do(func() error {
			once.Do(func() { close(enteredDo) })
			// Simulate a critical section deadlocked on non-context work while holding lease.l.mu.
			select {}
		})
	}()
	<-enteredDo

	// Bounded close times out because Lease.Close waits l.mu held by stuck Guard.Do.
	closeErr := closeWriterLeaseBounded(lease, 100*time.Millisecond)
	if closeErr == nil {
		fmt.Fprintln(os.Stderr, "helper expected closeWriterLeaseBounded to time out while Guard.Do holds mutex")
		os.Exit(3)
	}

	fmt.Fprintln(os.Stdout, "stuck-close-ready")
	_ = os.Stdout.Sync()

	// Wait for parent signal, then do exactly what hard guard does: os.Exit(0)
	// without blocking on deferred Lease.Close / l.mu.
	_, _ = bufio.NewReader(os.Stdin).ReadByte()
	os.Exit(0)
}

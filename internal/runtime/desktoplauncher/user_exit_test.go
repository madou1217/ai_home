package desktoplauncher

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestTrayExitChild(t *testing.T) {
	if os.Getenv("AIH_TEST_TRAY_EXIT_CHILD") != "1" {
		return
	}
	s := bufio.NewScanner(os.Stdin)
	if !s.Scan() {
		os.Exit(1)
	}
	fmt.Println("{\"version\":1,\"type\":\"ready\"}")
	for s.Scan() {
		if string(s.Bytes()) == "{\"type\":\"launcher-show\",\"version\":1}" {
			fmt.Println("{\"version\":1,\"type\":\"error\",\"code\":\"desktop_helper_user_exit\",\"retryable\":false}")
			// Give the host reader time to consume the terminal lifecycle event.
			time.Sleep(80 * time.Millisecond)
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestTrayExitStopsAutomaticRestartAndAllowsExplicitResume(t *testing.T) {
	var builds atomic.Int32
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	l, err := New(Options{Build: func(context.Context) (LaunchSpec, error) {
		builds.Add(1)
		return LaunchSpec{File: exe, Args: []string{"-test.run=^TestTrayExitChild$"}, Env: append(os.Environ(), "AIH_TEST_TRAY_EXIT_CHILD=1")}, nil
	}, RestartDelay: 30 * time.Millisecond, HandshakeTimeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err = l.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err = l.Send(map[string]any{"type": "launcher-show"}); err != nil {
		t.Fatal(err)
	}
	if err = l.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if builds.Load() != 1 {
		t.Fatal("tray exit restarted helper")
	}
	if err = l.Start(ctx); !errors.Is(err, ErrUserPaused) {
		t.Fatalf("automatic start after user exit: %v", err)
	}
	if err = l.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if builds.Load() != 2 {
		t.Fatal("explicit resume did not start a helper")
	}
}

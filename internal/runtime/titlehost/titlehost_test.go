package titlehost

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func waitFileContent(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(data)) == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	data, _ := os.ReadFile(path)
	t.Fatalf("marker = %q, want %q", strings.TrimSpace(string(data)), want)
}

func writeRendererScript(t *testing.T, path, version string) {
	t.Helper()
	body := "#!/bin/sh\nprintf '%s' '" + version + "' > '" + path + ".version'\ncat >/dev/null\n"
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func waitFileLineCount(t *testing.T, path string, want int) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && len(strings.Fields(string(data))) >= want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	data, _ := os.ReadFile(path)
	t.Fatalf("line count in %s = %d, want >= %d", path, len(strings.Fields(string(data))), want)
}

func writeCountingRendererScript(t *testing.T, path, counter string) {
	t.Helper()
	body := "#!/bin/sh\nprintf 'run\\n' >> '" + counter + "'\ncat >/dev/null\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestStartHotSwapsRendererWhenExecutableChangesInPlace(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "renderer.sh")
	counter := exe + ".runs"
	writeCountingRendererScript(t, exe, counter)
	stop := Start(context.Background(), Options{
		Config:     []byte(`{"mode":"provider"}`),
		Executable: exe,
		poll:       30 * time.Millisecond,
	})
	defer stop()
	waitFileLineCount(t, counter, 1)

	// Some build/install paths rewrite the executable in place, keeping the
	// inode; the supervisor must still notice the newer mtime.
	newer := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(exe, newer, newer); err != nil {
		t.Fatal(err)
	}
	waitFileLineCount(t, counter, 2)
}

func TestHeartbeatFiresWhenProgressStops(t *testing.T) {
	stalled := make(chan struct{}, 1)
	heartbeat := NewHeartbeat(60*time.Millisecond, 10*time.Millisecond, func() { stalled <- struct{}{} })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	heartbeat.Start(ctx)
	select {
	case <-stalled:
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat watchdog did not fire after progress stopped")
	}
}

func TestHeartbeatDoesNotFireWhileLoopKeepsBeating(t *testing.T) {
	stalled := make(chan struct{}, 1)
	heartbeat := NewHeartbeat(250*time.Millisecond, 10*time.Millisecond, func() { stalled <- struct{}{} })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	heartbeat.Start(ctx)
	for i := 0; i < 20; i++ {
		time.Sleep(20 * time.Millisecond)
		heartbeat.Beat()
	}
	cancel()
	select {
	case <-stalled:
		t.Fatal("heartbeat watchdog fired while the loop kept beating")
	default:
	}
}

func TestStartHotSwapsRendererWhenExecutableIsReplaced(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "renderer.sh")
	marker := exe + ".version"
	writeRendererScript(t, exe, "v1")
	stop := Start(context.Background(), Options{
		Config:     []byte(`{"mode":"provider"}`),
		Executable: exe,
		poll:       30 * time.Millisecond,
	})
	defer stop()
	waitFileContent(t, marker, "v1")

	writeRendererScript(t, exe, "v2")
	waitFileContent(t, marker, "v2")

	stop()
	// stop is idempotent and waits for the child to exit.
	stop()
}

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

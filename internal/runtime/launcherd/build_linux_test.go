//go:build linux

package launcherd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPackagedLauncherDoesNotNeedCompiler(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	rel := filepath.ToSlash(filepath.Join("bin", "native", "linux-"+arch, gtkBinaryName))
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	// The test executable is a real ELF for this machine. No native dependency
	// or shell is needed to test manifest verification and resource staging.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	manifest := map[string]any{"go_core": map[string]any{"launcher": map[string]string{"binary": rel, "sha256": hex.EncodeToString(sum[:])}}}
	raw, _ := json.Marshal(manifest)
	if err = os.WriteFile(filepath.Join(root, "BUILD_INFO.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIH_PACKAGE_ROOT", root)
	t.Setenv("PATH", t.TempDir())
	binary, err := Build(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(filepath.Dir(binary), "launcher-porcelain", "fonts", "Inter.ttf")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("tampered"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = Build(context.Background(), home); err == nil {
		t.Fatal("tampered artifact accepted")
	}
}

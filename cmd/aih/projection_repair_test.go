package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRepairProviderProjectionTargetsFindingAccounts 保证进入会话前的自愈
// 会扫描该 Provider 的所有账号投影，而不是只认当前账号。agy 的 bin 必须
// 从历史共享链接迁移成本地真实目录：宿主目标缺失时也不能再悬空；其它
// 共享条目（log）的宿主目录仍要被补回来。
func TestRepairProviderProjectionTargetsFindingAccounts(t *testing.T) {
	aiHome := t.TempDir()
	host := t.TempDir()
	account := "acct_" + strings.Repeat("a", 20)
	projection := filepath.Join(aiHome, "run", "auth-projections", "agy", account)
	cliDir := filepath.Join(projection, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		t.Fatalf("mkdir projection: %v", err)
	}
	binLink := filepath.Join(cliDir, "bin")
	if err := os.Symlink(filepath.Join(host, ".gemini", "antigravity-cli", "bin"), binLink); err != nil {
		t.Fatalf("create dangling bin link: %v", err)
	}
	if _, err := os.Stat(binLink); err == nil {
		t.Fatal("bin link should start dangling")
	}
	logLink := filepath.Join(cliDir, "log")
	if err := os.Symlink(filepath.Join(host, ".gemini", "antigravity-cli", "log"), logLink); err != nil {
		t.Fatalf("create dangling log link: %v", err)
	}
	// 另一个 Provider 的投影不能被 agy 的自愈碰到。
	foreign := filepath.Join(aiHome, "run", "auth-projections", "codex", account, ".codex")
	if err := os.MkdirAll(foreign, 0o700); err != nil {
		t.Fatalf("mkdir foreign projection: %v", err)
	}

	runtime := commandRuntime{
		lookupEnv: func(name string) (string, bool) {
			switch name {
			case "AIH_HOME_DIR":
				return aiHome, true
			case "AIH_HOST_HOME":
				return host, true
			}
			return "", false
		},
		userHomeDir: func() (string, error) { return host, nil },
		stdout:      &bytes.Buffer{},
		stderr:      &bytes.Buffer{},
	}
	repairProviderProjectionTargets("agy", runtime)

	info, err := os.Lstat(binLink)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("projection bin must be a real directory, got %v (err=%v)", info, err)
	}
	if _, err := os.Stat(filepath.Join(host, ".gemini", "antigravity-cli", "bin")); err == nil {
		t.Fatal("agy bin must not be recreated on the host")
	}
	if _, err := os.Stat(logLink); err != nil {
		t.Fatalf("projection log link still dangling: %v", err)
	}
	if info, err := os.Stat(filepath.Join(host, ".gemini", "antigravity-cli", "log")); err != nil || !info.IsDir() {
		t.Fatalf("host log target was not restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(host, ".codex")); err == nil {
		t.Fatal("agy repair must not create another provider's host root")
	}
}

func TestRepairProviderProjectionTargetsToleratesMissingRoot(t *testing.T) {
	aiHome := t.TempDir()
	host := t.TempDir()
	runtime := commandRuntime{
		lookupEnv: func(name string) (string, bool) {
			switch name {
			case "AIH_HOME_DIR":
				return aiHome, true
			case "AIH_HOST_HOME":
				return host, true
			}
			return "", false
		},
		userHomeDir: func() (string, error) { return host, nil },
		stdout:      &bytes.Buffer{},
		stderr:      &bytes.Buffer{},
	}
	repairProviderProjectionTargets("agy", runtime)
}

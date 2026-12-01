package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRepairProviderProjectionTargetsFindingAccounts 保证进入会话前的自愈
// 会扫描该 Provider 的所有账号投影，而不是只认当前账号；悬空共享链接
// 指向的宿主目录必须被补回来。agy 的 run_command 就是被这种悬空
// antigravity-cli/bin 卡死的。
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

	if _, err := os.Stat(filepath.Join(host, ".gemini", "antigravity-cli", "bin")); err != nil {
		t.Fatalf("host bin target was not restored: %v", err)
	}
	if _, err := os.Stat(binLink); err != nil {
		t.Fatalf("projection bin link still dangling: %v", err)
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

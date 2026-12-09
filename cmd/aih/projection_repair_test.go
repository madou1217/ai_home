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
// 继续与宿主共享，但物理副本锚定在 AIH 数据根下：宿主安装根删除后投影
// 仍可解析，run_command 的 MkdirAll 不会再 EEXIST。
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

	stable := filepath.Join(aiHome, "run", "provider-shared", "agy", "bin")
	if info, err := os.Stat(stable); err != nil || !info.IsDir() {
		t.Fatalf("shared anchor was not created: %v", err)
	}
	hostBin := filepath.Join(host, ".gemini", "antigravity-cli", "bin")
	if !linkPointsTo(hostBin, stable) {
		t.Fatalf("host bin must share the stable anchor, got %s", readLink(hostBin))
	}
	if !linkPointsTo(binLink, stable) {
		t.Fatalf("projection bin must share the stable anchor, got %s", readLink(binLink))
	}
	// 宿主安装根被删除后，投影链接必须继续解析；这是 run_command 不再 EEXIST 的关键。
	if err := os.Remove(hostBin); err != nil {
		t.Fatalf("remove host alias: %v", err)
	}
	if _, err := os.Stat(binLink); err != nil {
		t.Fatalf("projection bin must survive host alias deletion: %v", err)
	}
	if _, err := os.Stat(filepath.Join(host, ".codex")); err == nil {
		t.Fatal("agy repair must not create another provider's host root")
	}
}

func linkPointsTo(path string, target string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	destination, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(destination) {
		destination = filepath.Join(filepath.Dir(path), destination)
	}
	return filepath.Clean(destination) == filepath.Clean(target)
}

func readLink(path string) string {
	destination, _ := os.Readlink(path)
	return destination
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

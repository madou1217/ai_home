package accountprojection

import (
	"os"
	"path/filepath"
	"testing"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage"
)

// TestEnsureProjectionTargetsRepairsDanglingSharedLinks 覆盖所有已注册的
// fake-HOME 策略：投影里的托管共享链接指向被外部删除的宿主目录时，
// EnsureProjectionTargets 必须把宿主目标目录补回来，让链接重新解析。
//
// 这是 agy run_command 被 "mkdir ...: file exists" 卡死的回归守卫：
// 悬空 symlink 会让 CLI 自己的 MkdirAll 返回 EEXIST。
func TestEnsureProjectionTargetsRepairsDanglingSharedLinks(t *testing.T) {
	registry := providerstorage.New()
	tested := 0
	for _, definition := range providers.BuiltinManifest().Providers {
		policy, ok := registry.Policy(definition.ID)
		if !ok || policy.Mode != appprojection.ModeFakeHome || len(policy.ProjectionRoots) == 0 {
			continue
		}
		tested++
		t.Run(definition.ID, func(t *testing.T) {
			host := t.TempDir()
			root := t.TempDir()
			mapping := policy.ProjectionRoots[0]
			sourceRoot := pathUnder(root, mapping.From)
			hostRoot := pathUnder(host, mapping.To)
			if err := os.MkdirAll(sourceRoot, 0o700); err != nil {
				t.Fatalf("mkdir projection root: %v", err)
			}
			// 每个预创建目录在投影里都是指向宿主的托管链接；宿主目标先删掉。
			for _, name := range policy.PrecreatedDirectories {
				link := filepath.Join(sourceRoot, name)
				if _, err := os.Lstat(link); err == nil {
					continue
				}
				if err := os.Symlink(filepath.Join(hostRoot, name), link); err != nil {
					t.Fatalf("create dangling link %s: %v", name, err)
				}
				if _, err := os.Stat(link); err == nil {
					t.Fatalf("%s should start dangling", name)
				}
			}
			// 历史共享链接形态的本地目录（agy 的 bin）必须迁移成真实目录：
			// 宿主目标被删除后，CLI 自己的 MkdirAll 不能再撞上悬空链接 EEXIST。
			for _, name := range policy.LocalDirectories {
				link := filepath.Join(sourceRoot, name)
				if err := os.Symlink(filepath.Join(hostRoot, name), link); err != nil {
					t.Fatalf("create local directory link %s: %v", name, err)
				}
			}
			// 非预创建的共享文件不能因为自愈被误建成目录。
			fileLink := ""
			for _, name := range policy.SharedEntries {
				if containsName(policy.PrecreatedDirectories, name) {
					continue
				}
				fileLink = filepath.Join(sourceRoot, name)
				if err := os.Symlink(filepath.Join(hostRoot, name), fileLink); err != nil {
					t.Fatalf("create dangling file link %s: %v", name, err)
				}
				break
			}
			target := filepath.Join(hostRoot, policy.PrecreatedDirectories[0])
			if err := os.MkdirAll(target, 0o700); err != nil {
				t.Fatalf("seed host target: %v", err)
			}
			marker := filepath.Join(target, "keep.txt")
			if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
				t.Fatalf("seed host marker: %v", err)
			}

			if err := EnsureProjectionTargets(policy, root, host); err != nil {
				t.Fatalf("EnsureProjectionTargets() error = %v", err)
			}

			for _, name := range policy.PrecreatedDirectories {
				link := filepath.Join(sourceRoot, name)
				if _, err := os.Stat(link); err != nil {
					t.Fatalf("link %s still dangling after repair: %v", name, err)
				}
				info, err := os.Stat(filepath.Join(hostRoot, name))
				if err != nil || !info.IsDir() {
					t.Fatalf("host target %s is not a directory after repair: %v", name, err)
				}
			}
			for _, name := range policy.LocalDirectories {
				info, err := os.Lstat(filepath.Join(sourceRoot, name))
				if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
					t.Fatalf("local directory %s must be a real directory after repair: %v (err=%v)", name, info, err)
				}
			}
			if data, err := os.ReadFile(marker); err != nil || string(data) != "keep" {
				t.Fatalf("existing host content was not preserved: %q, %v", string(data), err)
			}
			if fileLink != "" {
				if _, err := os.Stat(fileLink); err == nil {
					t.Fatalf("shared file %s must not be materialized as a directory", fileLink)
				}
			}
		})
	}
	if tested == 0 {
		t.Fatal("no fake-HOME projection policy was exercised")
	}
}

// TestEnsureProjectionTargetsQuarantinesLocalFile 覆盖本地目录位置被普通文件
// 占用的形态：CLI 的 MkdirAll 同样会拿到 EEXIST，必须保留现场并恢复成目录。
func TestEnsureProjectionTargetsQuarantinesLocalFile(t *testing.T) {
	host := t.TempDir()
	root := t.TempDir()
	policy := appprojection.Policy{
		Provider:         "fixture",
		Mode:             appprojection.ModeFakeHome,
		NativeRoot:       []string{".fixture"},
		ProjectionRoots:  []appprojection.Mapping{{From: []string{".fixture"}, To: []string{".fixture"}}},
		LocalDirectories: []string{"bin"},
	}
	sourceRoot := filepath.Join(root, ".fixture")
	if err := os.MkdirAll(sourceRoot, 0o700); err != nil {
		t.Fatalf("mkdir source root: %v", err)
	}
	conflict := filepath.Join(sourceRoot, "bin")
	if err := os.WriteFile(conflict, []byte("keep-me"), 0o600); err != nil {
		t.Fatalf("write conflicting file: %v", err)
	}
	if err := EnsureProjectionTargets(policy, root, host); err != nil {
		t.Fatalf("EnsureProjectionTargets() error = %v", err)
	}
	info, err := os.Lstat(conflict)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("bin must become a real directory: %v (err=%v)", info, err)
	}
	matches, err := filepath.Glob(filepath.Join(sourceRoot, "bin.conflict-*"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("conflicting file must be preserved once: %v (err=%v)", matches, err)
	}
	if data, err := os.ReadFile(matches[0]); err != nil || string(data) != "keep-me" {
		t.Fatalf("conflicting content lost: %q (err=%v)", string(data), err)
	}
}

func TestEnsureProjectionTargetsSkipsNonFakeHome(t *testing.T) {
	host := t.TempDir()
	root := t.TempDir()
	policy := appprojection.Policy{Mode: appprojection.ModeNone, Provider: "none"}
	if err := EnsureProjectionTargets(policy, root, host); err != nil {
		t.Fatalf("EnsureProjectionTargets() error = %v", err)
	}
	entries, err := os.ReadDir(host)
	if err != nil {
		t.Fatalf("read host: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("non fake-HOME policy must not create host directories, got %d", len(entries))
	}
}

func pathUnder(root string, segments []string) string {
	return filepath.Join(append([]string{root}, segments...)...)
}

func containsName(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

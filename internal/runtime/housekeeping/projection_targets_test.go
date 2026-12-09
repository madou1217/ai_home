package housekeeping

import (
	"os"
	"path/filepath"
	"testing"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
)

// TestProjectionTargetsMissingDetectsLegacyLocalSymlink 保证周期巡检会把
// 「本地目录仍是历史共享链接」视为需要修复：链接悬空时 CLI 的 MkdirAll
// 会拿到 EEXIST，必须触发 EnsureProjectionTargets 迁移成真实目录。
func TestProjectionTargetsMissingDetectsLegacyLocalSymlink(t *testing.T) {
	host := t.TempDir()
	root := t.TempDir()
	policy := appprojection.Policy{
		Provider:              "fixture",
		Mode:                  appprojection.ModeFakeHome,
		NativeRoot:            []string{".fixture"},
		ProjectionRoots:       []appprojection.Mapping{{From: []string{".fixture"}, To: []string{".fixture"}}},
		LocalDirectories:      []string{"bin"},
		PrecreatedDirectories: nil,
	}
	sourceRoot := filepath.Join(root, ".fixture")
	hostRoot := filepath.Join(host, ".fixture")
	if err := os.MkdirAll(sourceRoot, 0o700); err != nil {
		t.Fatalf("mkdir source root: %v", err)
	}
	if err := os.MkdirAll(hostRoot, 0o700); err != nil {
		t.Fatalf("mkdir host root: %v", err)
	}
	link := filepath.Join(sourceRoot, "bin")
	if err := os.Symlink(filepath.Join(hostRoot, "bin"), link); err != nil {
		t.Fatalf("create legacy link: %v", err)
	}
	if !projectionTargetsMissing(policy, root, host) {
		t.Fatal("legacy local symlink must be reported as missing")
	}
	if err := os.Remove(link); err != nil {
		t.Fatalf("remove legacy link: %v", err)
	}
	if err := os.MkdirAll(link, 0o700); err != nil {
		t.Fatalf("create real directory: %v", err)
	}
	if projectionTargetsMissing(policy, root, host) {
		t.Fatal("real local directory must be considered healthy")
	}
}

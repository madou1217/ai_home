package housekeeping

import (
	"os"
	"path/filepath"
	"testing"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
	runtimeprojection "github.com/madou1217/ai_home/internal/runtime/accountprojection"
)

// TestProjectionTargetsMissingMigratesUnanchoredBin 保证周期巡检会把
// 「投影 bin 仍是真实目录/旧共享链接」识别为需要修复，并迁移到稳定共享锚点。
func TestProjectionTargetsMissingMigratesUnanchoredBin(t *testing.T) {
	host := t.TempDir()
	root := t.TempDir()
	aiHome := t.TempDir()
	policy := appprojection.Policy{
		Provider:              "fixture",
		Mode:                  appprojection.ModeFakeHome,
		NativeRoot:            []string{".fixture"},
		ProjectionRoots:       []appprojection.Mapping{{From: []string{".fixture"}, To: []string{".fixture"}}},
		SharedEntries:         []string{"bin"},
		PrecreatedDirectories: []string{"bin"},
		SharedAnchors: []appprojection.SharedAnchor{
			{Entry: "bin", Path: []string{"run", "provider-shared", "fixture", "bin"}},
		},
	}
	sourceRoot := filepath.Join(root, ".fixture")
	hostRoot := filepath.Join(host, ".fixture")
	if err := os.MkdirAll(sourceRoot, 0o700); err != nil {
		t.Fatalf("mkdir source root: %v", err)
	}
	if err := os.MkdirAll(hostRoot, 0o700); err != nil {
		t.Fatalf("mkdir host root: %v", err)
	}
	// 旧形态：投影里是真实目录，宿主里也是真实目录，两者没有共享。
	if err := os.MkdirAll(filepath.Join(sourceRoot, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir projection bin: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(hostRoot, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir host bin: %v", err)
	}
	if !projectionTargetsMissing(policy, root, host, aiHome) {
		t.Fatal("unanchored bin must be reported as missing")
	}
	if err := runtimeprojection.EnsureProjectionTargets(policy, root, host, aiHome); err != nil {
		t.Fatalf("EnsureProjectionTargets() error = %v", err)
	}
	if projectionTargetsMissing(policy, root, host, aiHome) {
		t.Fatal("anchored bin must be considered healthy")
	}
	stable := filepath.Join(aiHome, "run", "provider-shared", "fixture", "bin")
	if _, err := os.Stat(stable); err != nil {
		t.Fatalf("stable anchor missing: %v", err)
	}
	// 宿主安装根被删除后，投影仍必须可解析。
	if err := os.Remove(filepath.Join(hostRoot, "bin")); err != nil {
		t.Fatalf("remove host alias: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sourceRoot, "bin")); err != nil {
		t.Fatalf("projection bin must survive host alias deletion: %v", err)
	}
	if !projectionTargetsMissing(policy, root, host, aiHome) {
		t.Fatal("missing host alias must trigger repair")
	}
}

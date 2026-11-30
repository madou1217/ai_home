package desktopversion

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStableRank(t *testing.T) {
	for _, raw := range []string{"", "1.0", "1.0.01", "1.0.1-beta", "1.0.1+build", "-1.0.2", "1000000.0.0", "1.+1.0"} {
		if Rank(raw) != 0 {
			t.Errorf("unsafe rank %q", raw)
		}
	}
	if !(Rank("1.0.15") < Rank("1.0.16") && Rank("1.0.16") < Rank("1.0.17") && Rank("1.9.99") < Rank("1.10.0") && Rank("1.999999.999999") < Rank("2.0.0")) {
		t.Fatal("version ordering")
	}
}
func TestReleaseManifestWins(t *testing.T) {
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "package.json"), []byte("{\"name\":\"ai-home\",\"version\":\"1.0.15\"}"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "BUILD_INFO.json"), []byte("{\"name\":\"ai-home\",\"version\":\"1.0.17\"}"), 0600); e != nil {
		t.Fatal(e)
	}
	if FromRoots(root) != Rank("1.0.17") {
		t.Fatal("manifest version not used")
	}
}

func TestIdentityOrdering(t *testing.T) {
	versions := []string{"1.0.15", "1.0.16-alpha", "1.0.16-alpha.1", "1.0.16-alpha.beta", "1.0.16-beta", "1.0.16-beta.2", "1.0.16-beta.11", "1.0.16-rc.1", "1.0.16", "1.0.17-0"}
	for i := 1; i < len(versions); i++ {
		a, b := NewIdentity(versions[i-1], 999), NewIdentity(versions[i], 1)
		if a.Key == "" || b.Key == "" || a.Key >= b.Key {
			t.Fatalf("precedence %s >= %s: %q %q", versions[i-1], versions[i], a.Key, b.Key)
		}
	}
	if NewIdentity("1.0.16", 9).Key >= NewIdentity("1.0.16", 10).Key {
		t.Fatal("revision order")
	}
	if NewIdentity("1.0.16+sha1", 10) != NewIdentity("1.0.16+sha2", 10) {
		t.Fatal("semver build metadata changed precedence")
	}
	if LegacyKey(Rank("1.0.16")) != NewIdentity("1.0.16", 0).Key {
		t.Fatal("legacy compatibility")
	}
}

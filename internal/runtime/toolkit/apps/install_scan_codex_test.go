package apps

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

func TestCodexStandaloneRootsUseProviderContractConfigDir(t *testing.T) {
	hostHome := t.TempDir()
	codexHome := filepath.Join(t.TempDir(), "account-codex-home")
	got := codexStandaloneRoots(Options{
		HostHomeDir: hostHome,
		Env:         map[string]string{"CODEX_HOME": codexHome},
	})
	want := []string{
		filepath.Join(codexHome, "packages", "standalone"),
		filepath.Join(hostHome, providerroot.ConfigDir("codex"), "packages", "standalone"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("codexStandaloneRoots() = %#v, want %#v", got, want)
	}
}

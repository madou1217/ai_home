package providercli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

func TestPrepareGeminiGatewaySettingsUsesProviderRootContract(t *testing.T) {
	hostHome := t.TempDir()
	settingsDir := t.TempDir()
	env := []string{
		"GEMINI_CLI_SYSTEM_SETTINGS_PATH=" + filepath.Join(settingsDir, "system-settings.json"),
		"GEMINI_CLI_SYSTEM_DEFAULTS_PATH=" + filepath.Join(settingsDir, "system-defaults.json"),
	}

	updated, release, lease, err := prepareGeminiGatewaySettings(env, "linux", hostHome)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if lease != nil {
		defer lease.Close()
	}

	geminiHome, ok := environmentValue(updated, "GEMINI_CLI_HOME")
	if !ok || geminiHome == "" {
		t.Fatal("GEMINI_CLI_HOME was not set")
	}
	settingsPath := filepath.Join(geminiHome, providerroot.ConfigDir("gemini"), "settings.json")
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read projected Gemini settings at provider root: %v", err)
	}
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatalf("decode projected Gemini settings: %v", err)
	}
	security, ok := settings["security"].(map[string]any)
	if !ok {
		t.Fatal("security settings missing")
	}
	auth, ok := security["auth"].(map[string]any)
	if !ok || auth["selectedType"] != geminiGatewayAuth {
		t.Fatalf("Gemini gateway auth not selected: %#v", auth)
	}

	for _, name := range []string{"history", "tmp"} {
		if _, err := os.Stat(filepath.Join(hostHome, providerroot.ConfigDir("gemini"), name)); err != nil {
			t.Fatalf("host Gemini %s directory not prepared: %v", name, err)
		}
	}
}

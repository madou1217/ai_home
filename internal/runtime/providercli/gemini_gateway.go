package providercli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	projection "github.com/madou1217/ai_home/internal/runtime/accountprojection"
	"github.com/madou1217/ai_home/internal/runtime/leasedtemp"
)

const geminiGatewayAuth = "gemini-api-key"

// The interactive Gemini CLI validates the API-key auth enum, not its
// gateway enum. Use a private user settings projection with the managed
// endpoint and key. Never impersonate root-owned system settings or mutate
// the user's original authentication configuration.
func prepareGeminiGatewaySettings(env []string, platform, hostHome string) ([]string, func(), *os.File, error) {
	fail := func(err error) ([]string, func(), *os.File, error) {
		return nil, nil, nil, fmt.Errorf("Gemini Gateway authentication settings: %w", err)
	}
	system, _ := environmentValue(env, "GEMINI_CLI_SYSTEM_SETTINGS_PATH")
	if system == "" {
		switch platform {
		case "darwin":
			system = "/Library/Application Support/GeminiCli/settings.json"
		case "windows":
			system = `C:\ProgramData\gemini-cli\settings.json`
		default:
			system = "/etc/gemini-cli/settings.json"
		}
	}
	defaults, _ := environmentValue(env, "GEMINI_CLI_SYSTEM_DEFAULTS_PATH")
	if defaults == "" {
		defaults = filepath.Join(filepath.Dir(system), "system-defaults.json")
	}
	home := strings.TrimSpace(hostHome)
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return fail(err)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fail(err)
	}
	for _, path := range []string{system, defaults, filepath.Join(cwd, providerroot.ConfigDir("gemini"), "settings.json")} {
		config, err := readGeminiSettings(path)
		if err != nil {
			return fail(err)
		}
		if err := checkGeminiGatewayAuth(config, path); err != nil {
			return fail(err)
		}
	}
	hostRoot := filepath.Join(home, providerroot.ConfigDir("gemini"))
	config, err := readGeminiSettings(filepath.Join(hostRoot, "settings.json"))
	if err != nil {
		return fail(err)
	}
	security, err := geminiSettingsObject(config, "security")
	if err != nil {
		return fail(err)
	}
	auth, err := geminiSettingsObject(security, "auth")
	if err != nil {
		return fail(err)
	}
	auth["selectedType"] = geminiGatewayAuth
	// A user-level external auth or enforcement is not an administrator policy.
	// Preserve actual system/workspace policies via the preflight above.
	if enforced := auth["enforcedType"]; enforced != nil && enforced != "" && enforced != geminiGatewayAuth {
		return fail(errors.New("user settings enforce a different authentication type"))
	}
	if auth["useExternal"] == true {
		return fail(errors.New("user settings require external authentication"))
	}
	delete(config, "selectedAuthType")
	advanced, err := geminiSettingsObject(config, "advanced")
	if err != nil {
		return fail(err)
	}
	advanced["ignoreLocalEnv"] = true
	raw, err := json.Marshal(config)
	if err != nil {
		return fail(err)
	}
	dir, lease, err := leasedtemp.Create(leasedtemp.GeminiGateway, "")
	if err != nil {
		return fail(err)
	}
	release := func() {
		if err := leasedtemp.Release(dir, lease); err != nil && lease != nil {
			_ = lease.Close()
		}
	}
	complete := false
	defer func() {
		if !complete {
			release()
		}
	}()
	root := filepath.Join(dir, providerroot.ConfigDir("gemini"))
	if err := os.Mkdir(root, 0700); err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(root, "settings.json"), raw, 0600); err != nil {
		return fail(err)
	}
	// Share the same persistent native history/tmp as the account projection.
	// Credentials and OAuth artifacts are never copied or linked.
	linker := projection.NewLinker()
	for _, name := range []string{"history", "tmp"} {
		target := filepath.Join(hostRoot, name)
		if err := os.MkdirAll(target, 0700); err != nil {
			return fail(err)
		}
		if err := linker.Link(filepath.Join(root, name), target, true); err != nil {
			return fail(err)
		}
	}
	for _, name := range []string{"projects.json", "trustedFolders.json", "GEMINI.md", "commands", "skills", "agents"} {
		target := filepath.Join(hostRoot, name)
		info, err := os.Stat(target)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fail(err)
		}
		if err := linker.Link(filepath.Join(root, name), target, info.IsDir()); err != nil {
			return fail(err)
		}
	}
	env = setEnvironmentValue(env, "GEMINI_CLI_HOME", dir)
	// Gemini saves folder approvals by atomic rename, which replaces a file symlink.
	const trustedFoldersEnv = "GEMINI_CLI_TRUSTED_FOLDERS_PATH"
	if path, _ := environmentValue(env, trustedFoldersEnv); path == "" {
		env = setEnvironmentValue(env, trustedFoldersEnv, filepath.Join(hostRoot, "trustedFolders.json"))
	}
	env = setEnvironmentValue(env, "GEMINI_CLI_SYSTEM_SETTINGS_PATH", system)
	env = setEnvironmentValue(env, "GEMINI_CLI_SYSTEM_DEFAULTS_PATH", defaults)
	complete = true
	return env, release, lease, nil
}

func readGeminiSettings(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil || config == nil {
		return nil, fmt.Errorf("cannot verify %s: settings must be a JSON object", path)
	}
	return config, nil
}
func checkGeminiGatewayAuth(config map[string]any, path string) error {
	security, err := geminiSettingsObject(config, "security")
	if err != nil {
		return err
	}
	auth, err := geminiSettingsObject(security, "auth")
	if err != nil {
		return err
	}
	for _, value := range []any{config["selectedAuthType"], auth["selectedType"], auth["enforcedType"]} {
		if value != nil && value != "" && value != geminiGatewayAuth {
			return fmt.Errorf("existing authentication in %s conflicts with AIH Server", path)
		}
	}
	if auth["useExternal"] == true {
		return errors.New("existing policy requires external authentication")
	}
	return nil
}
func geminiSettingsObject(settings map[string]any, key string) (map[string]any, error) {
	if value, ok := settings[key]; ok {
		if object, ok := value.(map[string]any); ok {
			return object, nil
		}
		return nil, fmt.Errorf("invalid %s settings object", key)
	}
	object := map[string]any{}
	settings[key] = object
	return object, nil
}

package providercli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	codebuddyImagePasteHookEvent = "UserPromptSubmit"
	codebuddyImagePasteHookFile  = "codebuddy-image-paste-hook.js"
)

func hookShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// resolveCodebuddyImagePasteHook 定位仓库内的图片粘贴 hook 脚本。安装目录
// 不在源码树内时返回空串，保持 fail-soft（不阻塞 Provider 启动）。
func resolveCodebuddyImagePasteHook() string {
	if override := strings.TrimSpace(os.Getenv("AIH_CODEBUDDY_IMAGE_PASTE_HOOK")); override != "" {
		if info, err := os.Stat(override); err == nil && !info.IsDir() {
			return override
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Dir(exe)
	for depth := 0; depth < 6; depth++ {
		candidate := filepath.Join(dir, "scripts", codebuddyImagePasteHookFile)
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func codebuddyHookCommand(nodePath, scriptPath string) string {
	return hookShellQuote(nodePath) + " " + hookShellQuote(scriptPath) + " 2>/dev/null || true"
}

func readSettingsObject(path string) (map[string]any, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, true
		}
		return nil, false
	}
	if strings.TrimSpace(string(raw)) == "" {
		return map[string]any{}, true
	}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) != nil || parsed == nil {
		return nil, false
	}
	return parsed, true
}

func writeSettingsAtomic(path string, settings map[string]any) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	encoded, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".aih-settings-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer func() { _ = os.Remove(tempName) }()
	if err := temp.Chmod(mode); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(encoded); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}

// ensureCodebuddyImagePasteHook 在 CodeBuddy 家族实际使用的 configDir 里合并
// UserPromptSubmit hook。网关档使用独立的 run/codebuddy-gateway 配置根，
// 不会继承宿主 .codebuddy-cn/settings.json；没有这一步时粘贴的图片路径不会
// 被自动转成视觉描述。
func ensureCodebuddyImagePasteHook(providerID string, environment []string) {
	if !isCodeBuddyFamilyProvider(providerID) {
		return
	}
	configDir, _ := environmentValue(environment, "CODEBUDDY_CONFIG_DIR")
	configDir = strings.TrimSpace(configDir)
	if configDir == "" {
		return
	}
	scriptPath := resolveCodebuddyImagePasteHook()
	if scriptPath == "" {
		return
	}
	nodePath, err := exec.LookPath("node")
	if err != nil || strings.TrimSpace(nodePath) == "" {
		nodePath = "node"
	}
	settingsPath := filepath.Join(configDir, "settings.json")
	writablePath := settingsPath
	if resolved, evalErr := filepath.EvalSymlinks(settingsPath); evalErr == nil && strings.TrimSpace(resolved) != "" {
		writablePath = resolved
	}
	settings, ok := readSettingsObject(writablePath)
	if !ok {
		return
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	entries := []any{}
	if existing, ok := hooks[codebuddyImagePasteHookEvent].([]any); ok {
		entries = append(entries, existing...)
	}
	command := codebuddyHookCommand(nodePath, scriptPath)
	found := false
	changed := false
	nextEntries := make([]any, 0, len(entries)+1)
	for _, rawEntry := range entries {
		entry, ok := rawEntry.(map[string]any)
		if !ok {
			nextEntries = append(nextEntries, rawEntry)
			continue
		}
		hookList, _ := entry["hooks"].([]any)
		entryChanged := false
		nextHooks := make([]any, 0, len(hookList))
		for _, rawHook := range hookList {
			hook, ok := rawHook.(map[string]any)
			if !ok {
				nextHooks = append(nextHooks, rawHook)
				continue
			}
			hookCommand, _ := hook["command"].(string)
			if hook["type"] != "command" || !strings.Contains(hookCommand, codebuddyImagePasteHookFile) {
				nextHooks = append(nextHooks, rawHook)
				continue
			}
			found = true
			if hookCommand != command {
				updated := make(map[string]any, len(hook))
				for key, value := range hook {
					updated[key] = value
				}
				updated["command"] = command
				nextHooks = append(nextHooks, updated)
				entryChanged = true
				changed = true
			} else {
				nextHooks = append(nextHooks, rawHook)
			}
		}
		if entryChanged {
			updatedEntry := make(map[string]any, len(entry))
			for key, value := range entry {
				updatedEntry[key] = value
			}
			updatedEntry["hooks"] = nextHooks
			nextEntries = append(nextEntries, updatedEntry)
		} else {
			nextEntries = append(nextEntries, rawEntry)
		}
	}
	if !found {
		nextEntries = append(nextEntries, map[string]any{
			"matcher": "",
			"hooks":   []any{map[string]any{"type": "command", "command": command}},
		})
		changed = true
	}
	if !changed {
		return
	}
	hooks[codebuddyImagePasteHookEvent] = nextEntries
	settings["hooks"] = hooks
	_ = writeSettingsAtomic(writablePath, settings)
}

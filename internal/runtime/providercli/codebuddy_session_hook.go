package providercli

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/providersessionhook"
)

// codebuddySessionHookEvents 是需要注入官方会话归属上报的事件。
var codebuddySessionHookEvents = []string{"SessionStart", "UserPromptSubmit", "Stop", "SubagentStart", "SubagentStop"}

// ensureCodebuddySessionUsageHooks 把 AIH 官方会话 hook 合并进 CodeBuddy 家族实际使用的
// settings.json（解析软链到宿主共享文件，保留用户其它 hook）。
//
// settings.json 在家族内共享，且 CLI 二进制同名（codebuddy），无法靠 --provider 或父进程名区分
// 具体站点；统一传 --provider codebuddy 让发送器的 harness 守卫通过，服务端按 accountRef
// 反查 accounts.provider_id 还原真实站点（codebuddy / codebuddycn / workbuddy / workbuddycn）。
func ensureCodebuddySessionUsageHooks(providerID string, environment []string) {
	if !isCodeBuddyFamilyProvider(providerID) {
		return
	}
	configDir, _ := environmentValue(environment, "CODEBUDDY_CONFIG_DIR")
	configDir = strings.TrimSpace(configDir)
	if configDir == "" {
		return
	}
	settingsPath := filepath.Join(configDir, "settings.json")
	writablePath := settingsPath
	if resolved, err := filepath.EvalSymlinks(settingsPath); err == nil && strings.TrimSpace(resolved) != "" {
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

	changed := false
	for _, eventName := range codebuddySessionHookEvents {
		command := providersessionhook.BuildCommand(providersessionhook.CommandOptions{
			Provider:  "codebuddy",
			EventName: eventName,
		})
		entries, _ := hooks[eventName].([]any)
		nextEntries := make([]any, 0, len(entries)+1)

		for _, rawEntry := range entries {
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				nextEntries = append(nextEntries, rawEntry)
				continue
			}
			hookList, _ := entry["hooks"].([]any)
			nextHooks := make([]any, 0, len(hookList))
			for _, rawHook := range hookList {
				hook, ok := rawHook.(map[string]any)
				if !ok {
					nextHooks = append(nextHooks, rawHook)
					continue
				}
				hookCommand, _ := hook["command"].(string)
				if strings.Contains(hookCommand, providersessionhook.Marker) {
					continue
				}
				nextHooks = append(nextHooks, rawHook)
			}
			if len(nextHooks) == 0 {
				continue
			}
			if len(nextHooks) != len(hookList) {
				updated := make(map[string]any, len(entry))
				for key, value := range entry {
					updated[key] = value
				}
				updated["hooks"] = nextHooks
				nextEntries = append(nextEntries, updated)
			} else {
				nextEntries = append(nextEntries, rawEntry)
			}
		}
		nextEntries = append(nextEntries, map[string]any{
			"matcher": "",
			"hooks": []any{
				map[string]any{"type": "command", "command": command},
			},
		})

		oldRaw, _ := json.Marshal(hooks[eventName])
		newRaw, _ := json.Marshal(nextEntries)
		if string(oldRaw) != string(newRaw) {
			hooks[eventName] = nextEntries
			changed = true
		}
	}

	if !changed {
		return
	}
	settings["hooks"] = hooks
	_ = writeSettingsAtomic(writablePath, settings)
}

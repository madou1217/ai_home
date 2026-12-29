package providercli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/madou1217/ai_home/internal/runtime/providersessionhook"
)

func TestEnsureCodebuddySessionUsageHooksMergesPreservingExistingAndIdempotent(t *testing.T) {
	realDir := t.TempDir()
	// 模拟宿主共享 settings.json 与投影软链：写入必须落到真实文件且保留软链。
	realSettings := filepath.Join(realDir, "settings.json")
	initial := map[string]any{
		"hooks": map[string]any{
			"UserPromptSubmit": []any{
				map[string]any{
					"matcher": "",
					"hooks": []any{
						map[string]any{"type": "command", "command": "'node' '/repo/scripts/codebuddy-image-paste-hook.js'"},
					},
				},
			},
			"SessionStart": []any{
				map[string]any{
					"matcher": "",
					"hooks": []any{
						map[string]any{"type": "command", "command": "my-custom-session-hook"},
					},
				},
			},
		},
	}
	raw, _ := json.MarshalIndent(initial, "", "  ")
	if err := os.WriteFile(realSettings, raw, 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}

	linkDir := t.TempDir()
	linkSettings := filepath.Join(linkDir, "settings.json")
	if err := os.Symlink(realSettings, linkSettings); err != nil {
		t.Fatalf("symlink settings: %v", err)
	}

	env := []string{"CODEBUDDY_CONFIG_DIR=" + linkDir}
	ensureCodebuddySessionUsageHooks("codebuddycn", env)
	ensureCodebuddySessionUsageHooks("codebuddycn", env) // 第二次执行必须幂等

	afterRaw, err := os.ReadFile(realSettings)
	if err != nil {
		t.Fatalf("read real settings: %v", err)
	}
	if fi, err := os.Lstat(linkSettings); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("settings.json symlink was replaced instead of updated in target: fi=%v err=%v", fi, err)
	}

	var doc map[string]any
	if err := json.Unmarshal(afterRaw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	hooks := doc["hooks"].(map[string]any)
	for _, ev := range []string{"SessionStart", "UserPromptSubmit", "Stop"} {
		entries := hooks[ev].([]any)
		managedCount := 0
		foundManagedCommand := false
		for _, e := range entries {
			for _, h := range e.(map[string]any)["hooks"].([]any) {
				cmd := h.(map[string]any)["command"].(string)
				if strings.Contains(cmd, providersessionhook.Marker) {
					managedCount++
					if strings.Contains(cmd, "--provider 'codebuddy'") && strings.Contains(cmd, "__provider-hook") {
						foundManagedCommand = true
					}
				}
			}
		}
		if managedCount != 1 || !foundManagedCommand {
			t.Fatalf("event %s managed hook count=%d found=%v, entries=%v", ev, managedCount, foundManagedCommand, entries)
		}
	}
	// 保留已有图片粘贴 hook 与用户自定义 hook
	ups := hooks["UserPromptSubmit"].([]any)
	if len(ups) < 2 || !strings.Contains(afterRawString(afterRaw), "codebuddy-image-paste-hook.js") {
		t.Fatalf("image paste hook lost: %s", string(afterRaw))
	}
	if !strings.Contains(string(afterRaw), "my-custom-session-hook") {
		t.Fatalf("user SessionStart hook lost: %s", string(afterRaw))
	}

	// 非 CodeBuddy 家族 provider 不写入
	otherDir := t.TempDir()
	otherPath := filepath.Join(otherDir, "settings.json")
	if err := os.WriteFile(otherPath, raw, 0o600); err != nil {
		t.Fatalf("write other: %v", err)
	}
	ensureCodebuddySessionUsageHooks("claude", []string{"CODEBUDDY_CONFIG_DIR=" + otherDir})
	otherAfter, _ := os.ReadFile(otherPath)
	if string(otherAfter) != string(raw) {
		t.Fatalf("non-codebuddy settings modified unexpectedly")
	}
}

func afterRawString(b []byte) string { return string(b) }

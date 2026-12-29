package sessionread

import (
	"context"
	"strings"

	"github.com/madou1217/ai_home/internal/sessionscan/codebuddy"
	"github.com/madou1217/ai_home/internal/sessionscan/legacy"
	"github.com/madou1217/ai_home/internal/sessionscan/titlenorm"
)

// directSessionTitleByID resolves one session's title from its own transcript /
// cache entry without enumerating every project and session on disk. found=true
// means the session itself was located (even if it has no title yet), so callers
// must not fall back to a full project scan for a brand-new untitled session.
func directSessionTitleByID(ctx context.Context, opts Options, norm, id string) (title string, found bool) {
	hostHome := strings.TrimSpace(opts.HostHomeDir)
	if hostHome == "" {
		return "", false
	}
	switch {
	case IsCodebuddyFamilyProvider(norm):
		path, ok := codebuddy.SessionFilePath(hostHome, norm, id)
		if !ok {
			return "", false
		}
		return titlenorm.Normalize(codebuddy.ReadSessionTitle(path)), true
	case norm == "claude":
		path := ResolveClaudeSessionPath(hostHome, id, "")
		if path == "" {
			return "", false
		}
		return titlenorm.Normalize(legacy.ReadClaudeSessionTitle(path)), true
	case norm == "agy":
		homes := []string{hostHome}
		if runtimeDir := ResolveAccountRuntimeDir(opts.AIHomeDir, "agy", opts.AccountRef); runtimeDir != "" && runtimeDir != hostHome {
			homes = append(homes, runtimeDir)
		}
		for _, home := range homes {
			cacheMeta := readAgyConversationCache(home)
			if cached := strings.TrimSpace(cacheMeta.titles[id]); cached != "" {
				return titlenorm.Normalize(cached), true
			}
			path := ResolveAgySessionPath(home, id)
			if path == "" {
				continue
			}
			t := agySessionTitle(ctx, path)
			if strings.EqualFold(strings.TrimSpace(t), "Warmup") {
				t = ""
			}
			return titlenorm.Normalize(t), true
		}
		return "", false
	}
	return "", false
}

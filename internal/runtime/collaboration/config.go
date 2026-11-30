package collaboration

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// WriteConfig renders a client-owned configuration fragment; it never modifies
// a user's global config or leaks the membership token.
func WriteConfig(w io.Writer, format, executable, membership string) error {
	executable, err := filepath.Abs(executable)
	if err != nil {
		return err
	}
	membership, err = filepath.Abs(membership)
	if err != nil {
		return err
	}
	args := []string{"collab", "mcp", membership}
	switch format {
	case "claude", "codebuddy", "codebuddycn", "workbuddy", "workbuddycn", "gemini", "agy", "qoder", "qodercn", "kiro", "cline", "kimi":
		server := map[string]any{"command": executable, "args": args}
		switch format {
		case "claude":
			server["type"] = "stdio"
		case "codebuddy", "codebuddycn", "workbuddy", "workbuddycn":
			server["type"] = "stdio"
			// Direct exposure only for this collaboration server; never
			// authorize a generic deferred-tool executor.
			server["defer_loading"] = false
		case "cline", "kiro":
			server["disabled"] = false
		case "kimi":
			server["transport"] = "stdio"
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"mcpServers": map[string]any{"collab": server}})
	case "zcode":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"mcp": map[string]any{"servers": map[string]any{"collab": map[string]any{"type": "stdio", "command": executable, "args": args, "enabled": true, "alwaysLoad": true}}}})
	case "opencode":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"mcp": map[string]any{"collab": map[string]any{"type": "local", "command": append([]string{executable}, args...), "enabled": true}}})
	case "pi":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"mcpServers": map[string]any{"collab": map[string]any{"command": executable, "args": args, "exposure": "direct"}}})
	case "codex", "grok":
		command, err := json.Marshal(executable)
		if err != nil {
			return err
		}
		argv, err := json.Marshal(args)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "[mcp_servers.collab]\ncommand = %s\nargs = %s\n", command, argv)
		return err
	case "dsh", "dsh-tui":
		enc := yaml.NewEncoder(w)
		defer enc.Close()
		enc.SetIndent(2)
		return enc.Encode([]any{map[string]any{"insert": []any{map[string]any{"id": "aih-collaboration", "name": "@deepseek-ai/dsh-mcp-client", "config": map[string]any{"serverName": "collab", "transport": "stdio", "command": executable, "args": args, "startupTimeoutMs": 15000, "failOnStartupError": true}}}}})
	default:
		return errors.New("config format must be pi, codex, claude, codebuddy, codebuddycn, workbuddy, workbuddycn, opencode, gemini, agy, qoder, qodercn, kiro, zcode, grok, cline, kimi, dsh or dsh-tui")
	}
}

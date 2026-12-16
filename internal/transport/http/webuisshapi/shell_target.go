package webuisshapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Bind reuse to the saved destination, directory and jump chain, not to a
// display label or a credential. Rotating a key alone does not move a shell.
func shellTarget(workspace map[string]any, connections map[string]map[string]any) string {
	id := trimmedString(workspace["connectionId"])
	cfg, ok := buildSSHConfigChain(connections[id], connections, "")
	if !ok || id == "" || cfg.Host == "" {
		return ""
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode([]string{id, trimmedString(workspace["remoteRoot"])})
	for hop := &cfg; hop != nil; hop = hop.Jump {
		_ = enc.Encode([]any{hop.Host, hop.Port, hop.User})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func shellConnections(ctx context.Context, store Store) (map[string]map[string]any, error) {
	raw, found, err := store.ReadConnections(ctx)
	if err != nil {
		return nil, err
	}
	return parseConnectionsMap(raw, found)
}

func (h *WorkspaceTerminalHandler) matchesTarget(ctx context.Context, id, binding string) bool {
	raw, found, err := h.workspaces.ReadWorkspaces(ctx)
	if err != nil || !found || binding == "" {
		return false
	}
	ws, ok, err := findObjectByID(raw, found, id)
	if err != nil || !ok {
		return false
	}
	targets, err := shellConnections(ctx, h.connections)
	return err == nil && shellTarget(ws, targets) == binding
}

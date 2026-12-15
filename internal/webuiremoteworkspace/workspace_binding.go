package webuiremoteworkspace

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
)

// BoundWorkspace selects one registered workspace from a single app-state
// snapshot. An empty record means unbound; a broken registry is not a miss.
// Only the display record and a digest of the SSH chain may enter a receipt.
func BoundWorkspace(home, id string, values map[string]string) (WorkspaceRecord, [sha256.Size]byte, error) {
	var empty WorkspaceRecord
	var zero [sha256.Size]byte
	workspaces, err := registryEntries(values, workspacesKey)
	if err != nil || workspaces[id] == nil {
		return empty, zero, err
	}
	connections, err := registryEntries(values, connectionsKey)
	if err != nil {
		return empty, zero, err
	}
	rows := workspaceRecords(home, []any{workspaces[id]}, connections)
	if len(rows) != 1 || rows[0].ConnectionID == "" || connections[rows[0].ConnectionID] == nil {
		return empty, zero, nil
	}
	ws := rows[0]
	conn, ok := resolveJumpChain(connectionFromObject(connections[ws.ConnectionID]), connections, map[string]bool{ws.ConnectionID: true}, 0)
	if !ok {
		return empty, zero, errors.New("invalid SSH jump chain")
	}
	for hop := &conn; hop != nil; hop = hop.Jump {
		// An omitted user is valid: sshremote resolves the system user.
		if hop.Host == "" {
			return empty, zero, errors.New("missing SSH host")
		}
	}
	data, err := json.Marshal(conn)
	return ws, sha256.Sum256(data), err
}

func registryEntries(values map[string]string, key string) (map[string]map[string]any, error) {
	raw, present := values[key]
	if !present {
		return nil, nil
	}
	var entries []map[string]any
	if err := json.Unmarshal([]byte(raw), &entries); err != nil || entries == nil {
		return nil, errors.New("invalid SSH registry")
	}
	byID := make(map[string]map[string]any, len(entries))
	for _, entry := range entries {
		id := stringField(entry, "id")
		if id == "" || byID[id] != nil {
			return nil, errors.New("ambiguous SSH registry")
		}
		byID[id] = entry
	}
	return byID, nil
}

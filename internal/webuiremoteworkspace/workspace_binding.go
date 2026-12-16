package webuiremoteworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// BoundWorkspace selects one registered workspace from a single app-state
// snapshot. An empty record means unbound; a broken registry is not a miss.
// Only the display record and a digest of the SSH chain may enter a receipt.
func BoundWorkspace(home, id string, values map[string]string) (WorkspaceRecord, [sha256.Size]byte, error) {
	ws, conn, err := workspaceTarget(home, id, values)
	if err != nil || conn.ID == "" {
		return WorkspaceRecord{}, [sha256.Size]byte{}, err
	}
	data, err := json.Marshal(conn)
	return ws, sha256.Sum256(data), err
}

// LoadWorkspaceTarget resolves a root and its SSH chain in a single fresh
// transaction. Never cache the returned Connection or put it in a receipt.
func LoadWorkspaceTarget(ctx context.Context, home, id string) (WorkspaceRecord, Connection, error) {
	values, err := readWorkspaceRegistry(ctx, home)
	if err != nil {
		return WorkspaceRecord{}, Connection{}, &RemoteError{Status: http.StatusInternalServerError, Code: "remote_workspace_read_failed", Message: "无法读取远程工作区配置"}
	}
	ws, conn, err := workspaceTarget(home, id, values)
	if err != nil {
		return WorkspaceRecord{}, Connection{}, err
	}
	if ws.ID == "" {
		return WorkspaceRecord{}, Connection{}, &RemoteError{Status: http.StatusNotFound, Code: "workspace_not_found", Message: "远程工作区不存在"}
	}
	if conn.ID == "" {
		return WorkspaceRecord{}, Connection{}, &RemoteError{Status: http.StatusNotFound, Code: "connection_not_found", Message: "远程工作区关联的 SSH 连接不存在"}
	}
	return ws, conn, nil
}

// A missing connection is distinct from a missing workspace. A broken or
// ambiguous registry must not select a different host or fall back to local.
func workspaceTarget(home, id string, values map[string]string) (WorkspaceRecord, Connection, error) {
	workspaces, err := registryEntries(values, workspacesKey)
	if err != nil {
		return WorkspaceRecord{}, Connection{}, &RemoteError{Status: http.StatusInternalServerError, Code: "remote_workspace_read_failed", Message: "远程工作区配置无效"}
	}
	if workspaces[id] == nil {
		return WorkspaceRecord{}, Connection{}, nil
	}
	connections, err := registryEntries(values, connectionsKey)
	if err != nil {
		return WorkspaceRecord{}, Connection{}, &RemoteError{Status: http.StatusInternalServerError, Code: "ssh_connection_read_failed", Message: "SSH 连接配置无效"}
	}
	rows := workspaceRecords(home, []any{workspaces[id]}, connections)
	if len(rows) != 1 || rows[0].RemoteRoot == "" || strings.ContainsRune(rows[0].RemoteRoot, 0) {
		return WorkspaceRecord{}, Connection{}, nil
	}
	ws := rows[0]
	if connections[ws.ConnectionID] == nil {
		return ws, Connection{}, nil
	}
	conn, ok := resolveJumpChain(connectionFromObject(connections[ws.ConnectionID]), connections, map[string]bool{ws.ConnectionID: true}, 0)
	if !ok {
		return WorkspaceRecord{}, Connection{}, &RemoteError{Status: http.StatusBadRequest, Code: "ssh_egress_unresolved", Message: "该连接的出口连接不存在或跳板链无效。"}
	}
	for hop := &conn; hop != nil; hop = hop.Jump {
		// An omitted user is valid: sshremote resolves the system user.
		if hop.Host == "" {
			return WorkspaceRecord{}, Connection{}, &RemoteError{Status: http.StatusBadRequest, Code: "ssh_connection_read_failed", Message: "SSH 连接缺少主机名"}
		}
	}
	return ws, conn, nil
}

func registryEntries(values map[string]string, key string) (map[string]map[string]any, error) {
	raw := values[key]
	if strings.TrimSpace(raw) == "" {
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

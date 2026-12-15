package webuiprojectsapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"slices"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

var (
	errProjectHidden  = errors.New("project hidden or unbound")
	errProjectChanged = errors.New("project changed during discovery")
)

type projectPolicy struct {
	state      webuiProjectState
	workspaces []webuiremoteworkspace.WorkspaceRecord
	revision   [sha256.Size]byte
}

// Read visibility and SSH binding in one SQLite snapshot. Catalog discovery
// depends on every registration; a session receipt belongs to just one path.
func (handler *Handler) projectPolicy(ctx context.Context, path string) (projectPolicy, error) {
	var policy projectPolicy
	db, err := appstate.DatabasePath(handler.aiHomeDir)
	if err != nil {
		return policy, err
	}
	keys := []string{webuiProjectsKey}
	id, remote := webuiremoteworkspace.ParseShadowProject(handler.aiHomeDir, path)
	if path == "" || remote {
		keys = append(keys, "ssh_workspaces", "ssh_connections")
	}
	values, err := appstate.ReadKVBatch(ctx, db, keys)
	if err != nil {
		return policy, err
	}
	// ReadKVBatch also returns nil for a failed stat. A missing database
	// is valid on a fresh installation; other IO failures are not permission.
	if path != "" && values == nil {
		if _, statErr := os.Stat(db); !errors.Is(statErr, os.ErrNotExist) {
			return policy, errors.New("project registry unavailable")
		}
	}
	policy.state, err = decodeProjectState(values[webuiProjectsKey])
	if err != nil {
		return policy, err
	}
	if path == "" {
		policy.workspaces = webuiremoteworkspace.DecodeWorkspaces(handler.aiHomeDir, values["ssh_workspaces"], values["ssh_connections"])
		policy.revision = sha256.Sum256([]byte(values[webuiProjectsKey] + "\x00" + values["ssh_workspaces"] + "\x00" + values["ssh_connections"]))
		return policy, nil
	}
	if slices.Contains(policy.state.HiddenPaths, path) {
		return policy, errProjectHidden
	}
	// Claude uses the ordered known paths to disambiguate sanitized folder
	// names. Keep those paths, but ignore other projects' labels and hides.
	var opened openedProjectRecord
	var known []string
	for _, p := range policy.state.OpenedProjects {
		known = append(known, p.Path)
		if p.Path == path {
			opened = p
		}
	}
	var binding [sha256.Size]byte
	if remote {
		var ws webuiremoteworkspace.WorkspaceRecord
		ws, binding, err = webuiremoteworkspace.BoundWorkspace(handler.aiHomeDir, id, values)
		if err != nil {
			return policy, err
		}
		if ws.ID == "" || ws.ShadowPath != path {
			return policy, errProjectHidden
		}
		policy.workspaces = []webuiremoteworkspace.WorkspaceRecord{ws}
	}
	data, err := json.Marshal([]any{path, known, opened, policy.workspaces, binding})
	policy.revision = sha256.Sum256(data)
	return policy, err
}

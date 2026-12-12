package webuiprojectsapi

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/readview"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// Immutable inputs for the display overlay only. Filesystem permissions,
// SSE and full-session reads always use their own live scan.
type projectSnapshot struct {
	state      webuiProjectState
	workspaces []webuiremoteworkspace.WorkspaceRecord
	data       response
}

func (snapshot projectSnapshot) matches(state webuiProjectState, workspaces []webuiremoteworkspace.WorkspaceRecord) bool {
	return slices.Equal(snapshot.state.OpenedProjects, state.OpenedProjects) &&
		slices.Equal(snapshot.state.HiddenPaths, state.HiddenPaths) &&
		slices.Equal(snapshot.workspaces, workspaces)
}

// Keep directory checks (including manual projects on slow volumes) and
// remote shadow setup inside the flight. A polling GET never repeats them.
func (handler *Handler) projectInventory(ctx context.Context, refresh bool) (projectSnapshot, error) {
	ttl := 2 * time.Second
	if refresh {
		ttl = 0
	}
	return handler.inventory.Get(ctx, ttl, handler.scanTimeout+time.Second, func(probe context.Context) (projectSnapshot, error) {
		scanCtx, cancel := context.WithTimeout(probe, handler.scanTimeout)
		defer cancel()
		state, err := loadProjectState(scanCtx, handler.aiHomeDir)
		if err != nil {
			return projectSnapshot{}, err
		}
		workspaces, err := webuiremoteworkspace.LoadWorkspaces(scanCtx, handler.aiHomeDir)
		if err != nil {
			return projectSnapshot{}, err
		}
		projects, truncated := handler.scanProjects(scanCtx, state, aggregateOptions{})
		projects = applyProjectOverlay(handler.aiHomeDir, projects, state, workspaces, aggregateOptions{})
		for i := range projects {
			// Do not retain the backing array of thousands of omitted sessions.
			projects[i].Sessions = slices.Clone(projects[i].Sessions)
		}
		return projectSnapshot{state, workspaces, response{OK: true, Projects: projects, Truncated: truncated}}, nil
	})
}

func (handler *Handler) serveInventory(w http.ResponseWriter, r *http.Request) {
	// Leave room for checking current visibility and encoding a multi-MB response.
	policyCtx, finish := context.WithTimeout(r.Context(), 180*time.Millisecond)
	defer finish()
	ctx, cancel := context.WithTimeout(policyCtx, 100*time.Millisecond)
	defer cancel()
	snapshot, err := handler.projectInventory(ctx, r.URL.Query().Get("refresh") == "1")
	if ctx.Err() != nil {
		readview.Pending(w)
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "webui_projects_unavailable", "项目扫描未完成")
		return
	}
	// Recheck the display policy even for a newly completed scan. A remove,
	// rename or profile change during discovery must not expose an old row.
	state, err := loadProjectState(policyCtx, handler.aiHomeDir)
	var workspaces []webuiremoteworkspace.WorkspaceRecord
	if err == nil {
		workspaces, err = webuiremoteworkspace.LoadWorkspaces(policyCtx, handler.aiHomeDir)
	}
	if policyCtx.Err() != nil {
		readview.Pending(w)
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "webui_projects_unavailable", "项目状态复核失败")
		return
	}
	if !snapshot.matches(state, workspaces) {
		// A forced read joins a newer in-flight generation rather than
		// cancelling it. Never send the unchecked result of that read.
		_, _ = handler.projectInventory(ctx, true)
		readview.Pending(w)
		return
	}
	writeJSON(w, http.StatusOK, snapshot.data)
}

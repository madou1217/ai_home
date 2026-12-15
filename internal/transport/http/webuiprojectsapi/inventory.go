package webuiprojectsapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/readview"
)

// Store only the display result and the revision of its visibility inputs.
// The catalog and full-session receipts never share a scan or an expiry.
type projectSnapshot struct {
	revision [sha256.Size]byte
	data     response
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
		return handler.scanSnapshot(scanCtx, aggregateOptions{})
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
	current, err := handler.snapshotCurrent(policyCtx, snapshot, "")
	if policyCtx.Err() != nil {
		readview.Pending(w)
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "webui_projects_unavailable", "项目状态复核失败")
		return
	}
	if !current {
		// A forced read joins a newer in-flight generation rather than
		// cancelling it. Never send the unchecked result of that read.
		_, _ = handler.projectInventory(ctx, true)
		readview.Pending(w)
		return
	}
	writeJSON(w, http.StatusOK, snapshot.data)
}

func (handler *Handler) scanSnapshot(ctx context.Context, options aggregateOptions) (projectSnapshot, error) {
	policy, err := handler.projectPolicy(ctx, options.projectPath)
	if err != nil {
		return projectSnapshot{}, err
	}
	projects, truncated := handler.scanProjects(ctx, policy.state, options)
	projects = applyProjectOverlay(handler.aiHomeDir, projects, policy.state, policy.workspaces, options)
	for i := range projects {
		// Do not retain the backing array of thousands of omitted sessions.
		if cap(projects[i].Sessions) > len(projects[i].Sessions) {
			projects[i].Sessions = slices.Clone(projects[i].Sessions)
		}
	}
	return projectSnapshot{policy.revision, response{OK: true, Projects: projects, Truncated: truncated}}, nil
}

// os.Stat (notably on network volumes) and opening SQLite can outlive a
// context. Bound both the HTTP wait and the number of outstanding checks.
// Never join a previous check: a poll must observe the current policy.
func (handler *Handler) snapshotCurrent(ctx context.Context, snapshot projectSnapshot, path string) (bool, error) {
	select {
	case handler.policySlots <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	type check struct {
		current bool
		err     error
	}
	done := make(chan check, 1)
	go func() {
		defer func() { <-handler.policySlots }()
		if path != "" {
			info, err := os.Stat(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				done <- check{err: err}
				return
			}
			if err != nil || !info.IsDir() {
				done <- check{}
				return
			}
		}
		policy, err := handler.projectPolicy(ctx, path)
		current := policy.revision == snapshot.revision
		if path != "" && err == nil && !current {
			// A stale view is not proof of removal. The client must not
			// interpret a concurrent edit as an unknown project.
			err = errProjectChanged
		}
		done <- check{current, err}
	}()
	select {
	case result := <-done:
		return result.current, result.err
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

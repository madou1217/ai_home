package webuiprojectsapi

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"

	"github.com/madou1217/ai_home/internal/webuifile"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// WorkspaceProjectLookup keeps an explicitly supplied registry authoritative.
// The normal server has a live, single-root source instead of a display scan.
func WorkspaceProjectLookup(hostHome, aiHome string, paths func(context.Context) []string) webuifile.ProjectLookup {
	return func(ctx context.Context, root string) (bool, error) {
		if paths != nil {
			_, ok := webuifile.NewProjectRootsForHost(paths(ctx), hostHome).Authorize(root)
			return ok, nil
		}
		return RegisteredProjectRoot(ctx, hostHome, aiHome, root)
	}
}

// RegisteredProjectRoot checks one exact root against live project sources.
// Never use the cached display inventory for authorization or pass a path
// from an HTTP query to a provider as a known project.
func RegisteredProjectRoot(ctx context.Context, hostHome, aiHome, requested string) (bool, error) {
	hostHome, aiHome = trimSpace(hostHome), trimSpace(aiHome)
	if hostHome == "" || !filepath.IsAbs(requested) || webuifile.HostHomeRootDenied(requested, hostHome) {
		return false, nil
	}
	if aiHome == "" {
		aiHome = filepath.Join(hostHome, ".ai_home")
	}
	ctx, cancel := context.WithTimeout(ctx, DefaultScanTimeout)
	defer cancel()
	state, err := loadProjectState(ctx, aiHome)
	if err != nil {
		return false, err
	}
	root := filepath.Clean(requested)
	if slices.ContainsFunc(state.HiddenPaths, func(p string) bool { return filepath.Clean(p) == root }) {
		return false, nil
	}
	// Only a shadow needs the SSH registry. Its registration cannot be
	// inferred from provider history after a workspace has been removed.
	var shadows []webuiremoteworkspace.WorkspaceRecord
	id := webuiremoteworkspace.WorkspaceIDFromProjectPath(aiHome, root)
	if id != "" {
		ws, found, err := webuiremoteworkspace.FindWorkspace(ctx, aiHome, id)
		if err != nil {
			return false, err
		}
		if found {
			shadows = append(shadows, ws)
		}
	}
	scan := newScanner(ctx, hostHome, aiHome, DefaultMaxEntries)
	path := root
	manual := false
	for _, opened := range state.OpenedProjects {
		if filepath.Clean(opened.Path) == root {
			path, manual = opened.Path, true
			break
		}
		scan.extraKnownPaths = append(scan.extraKnownPaths, opened.Path)
	}
	var scanned []projectView
	if !manual && id == "" {
		path = scan.findProjectRoot(root)
		// Absence from a partial scan is not proof of an unregistered root.
		// The client may try to register a root on an authoritative miss.
		if path == "" && scan.truncated {
			return false, errors.New("project registry scan incomplete")
		}
		if path == "" || !isExistingDirectory(path) {
			return false, ctx.Err()
		}
		scanned = []projectView{{Path: path}}
	}
	// Same visibility rules as the list without assembling session cards.
	visible := applyProjectOverlay(aiHome, scanned, state, shadows, aggregateOptions{projectPath: path})
	return len(visible) != 0, ctx.Err()
}

func (scan *scanner) findProjectRoot(root string) string {
	// The snapshot may narrow the projection, but must still resolve duplicate
	// IDs and child-thread edges before we accept a visible thread.
	dir := scan.codexDir()
	snapshot := scan.readCodexThreadSnapshot(dir, root)
	if snapshot.Authoritative {
		names := sync.OnceValue(func() map[string]codexThreadName {
			return scan.readCodexThreadNames(filepath.Join(dir, "session_index.jsonl"))
		})
		for _, row := range snapshot.Rows {
			if scan.outOfTime() {
				return ""
			}
			if filepath.Clean(normalizeProjectPath(row.Cwd)) != root {
				continue
			}
			if _, path, ok := readCodexThreadRecord(dir, row, snapshot.SpawnedChildIDs, names()); ok {
				return path
			}
		}
	}
	// Keep single-root checks lazy: a match in Claude need not open any
	// subsequent provider database. The indexed Codex lookup ran above.
	var codex func() []rawProject
	if !snapshot.Authoritative {
		codex = func() []rawProject { return scan.codexProjects(scan.readCodexThreadSnapshot(dir, "")) }
	}
	for batch := range scan.projectBatches(codex, scan.opencodeProjects) {
		// A directory-entry limit can truncate a batch without invalidating
		// the projects it already contains. Request cancellation is separate.
		if scan.outOfTime() {
			return ""
		}
		for _, project := range batch {
			path := normalizeProjectPath(project.Path)
			if filepath.Clean(path) == root {
				return path
			}
		}
	}
	return ""
}

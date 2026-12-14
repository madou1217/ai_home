package webuifile

import (
	"context"
	"path/filepath"
	"strings"
)

// CodeProjectRegistryUnavailable distinguishes lookup failures from an unknown root.
const CodeProjectRegistryUnavailable = "project_registry_unavailable"

// ProjectLookup checks a single root against the live registry. Never use a
// cached project list for access control, or retry a miss against another source.
type ProjectLookup func(context.Context, string) (bool, error)

// ProjectLookupFromPaths adapts hosts that supply a complete registration list.
func ProjectLookupFromPaths(paths func() []string) ProjectLookup {
	if paths == nil {
		return nil
	}
	return func(_ context.Context, root string) (bool, error) {
		_, ok := NewProjectRoots(paths()).Authorize(root)
		return ok, nil
	}
}

// Registry returns only the requested root. A nil registry denies all roots.
func (lookup ProjectLookup) Registry(ctx context.Context, home, requested string) (*ProjectRoots, error) {
	requested = strings.TrimSpace(requested)
	if lookup == nil || !filepath.IsAbs(requested) || HostHomeRootDenied(requested, home) {
		return nil, nil
	}
	root := filepath.Clean(requested)
	ok, err := lookup(ctx, root)
	if err != nil || !ok {
		return nil, err
	}
	return NewProjectRootsForHost([]string{root}, home), nil
}

// Only directory browsing accepts a trusted directory as a project in its
// own right. File reads and Git queries must not inherit that exception.
func (lookup ProjectLookup) TreeRegistry(ctx context.Context, home, requested string, trusted []TrustedRoot) (*ProjectRoots, error) {
	root := filepath.Clean(strings.TrimSpace(requested))
	for _, entry := range NormalizeTrustedRoots(trusted) {
		if entry.Path == root {
			return NewProjectRootsForHost([]string{root}, home), nil
		}
	}
	return lookup.Registry(ctx, home, requested)
}

// ResolveFile uses the request context for discovery, not a detached scan of
// every provider. ResolveAuthorized still checks the file, realpath and trust.
func (lookup ProjectLookup) ResolveFile(ctx context.Context, fs FS, env Env, req Request, trusted []TrustedRoot) (*Target, *FileError) {
	var registry *ProjectRoots
	if strings.TrimSpace(req.Source) != SourceCodexMemory {
		var err error
		registry, err = lookup.Registry(ctx, env.HostHomeDir, req.ProjectPath)
		if err != nil {
			return nil, &FileError{Status: 503, Code: CodeProjectRegistryUnavailable, Message: "项目登记读取失败", Cause: err}
		}
	}
	return ResolveAuthorized(fs, env, registry, req, trusted)
}

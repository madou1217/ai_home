package workspaceconnector

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/permissionbroker"
)

const maxClassifiedWatchEvents = 2048

type classifiedWatchEvent struct {
	origin      string
	quarantined bool
}

type trackedOpenWrite struct {
	workspaceID string
	path        string
	release     func()
}

// conflictPlane binds permissionbroker.WriteConflictTracker into a live
// connector lifecycle so RemoteFS writes, RemoteExec/PTY windows, and
// RemoteWatch events correlate in real time without poisoning sibling paths.
type conflictPlane struct {
	tracker *permissionbroker.WriteConflictTracker

	mu              sync.Mutex
	caseInsensitive bool
	openHandles     map[string]trackedOpenWrite
	activeJobs      map[string]struct{}
	inFlight        map[string]int
	watchGen        string
	classified      map[uint64]classifiedWatchEvent
	classOrder      []uint64
}

func newConflictPlane() *conflictPlane {
	ci := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	return &conflictPlane{
		tracker: permissionbroker.NewWriteConflictTracker(permissionbroker.ConflictTrackerOptions{
			CaseInsensitive: ci,
		}),
		caseInsensitive: ci,
		openHandles:     make(map[string]trackedOpenWrite),
		activeJobs:      make(map[string]struct{}),
		inFlight:        make(map[string]int),
		classified:      make(map[uint64]classifiedWatchEvent),
	}
}

func (c *conflictPlane) pathKey(workspaceID, relPath string) string {
	rel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "./")
	if c.caseInsensitive {
		rel = strings.ToLower(rel)
	}
	return workspaceID + "\x00" + rel
}

// BeginInFlightMutation marks one or more workspace paths as actively being
// mutated by AIH RemoteFS so concurrent watch polls waking up between the OS
// syscall and journal commit do not misclassify AIH's own write as unmanaged.
func (c *conflictPlane) BeginInFlightMutation(workspaceID string, relPaths ...string) func() {
	if c == nil || len(relPaths) == 0 {
		return func() {}
	}
	keys := make([]string, 0, len(relPaths))
	c.mu.Lock()
	for _, rel := range relPaths {
		if strings.TrimSpace(rel) == "" {
			continue
		}
		k := c.pathKey(workspaceID, rel)
		c.inFlight[k]++
		keys = append(keys, k)
	}
	c.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			for _, k := range keys {
				if c.inFlight[k] <= 1 {
					delete(c.inFlight, k)
				} else {
					c.inFlight[k]--
				}
			}
			c.mu.Unlock()
		})
	}
}

func (c *conflictPlane) isInFlight(workspaceID, relPath string) bool {
	if c == nil || strings.TrimSpace(relPath) == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inFlight[c.pathKey(workspaceID, relPath)] > 0
}

func metadataVersion(md *p.MountMetadata) string {
	if md == nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", md.Size, md.ModifiedNS)
}

func statVersion(root, relPath string) string {
	rel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "./")
	if root == "" || rel == "" || rel == "." || !fs.ValidPath(rel) {
		return ""
	}
	info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "removed"
		}
		return ""
	}
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
}

func (c *conflictPlane) BeginJobWindow(jobID, workspaceID, cwd string) {
	if c == nil || jobID == "" {
		return
	}
	c.tracker.BeginExecWindow(jobID, workspaceID, "remoteexec", cwd)
	c.mu.Lock()
	c.activeJobs[jobID] = struct{}{}
	c.mu.Unlock()
}

func (c *conflictPlane) BeginSyncExecWindow(id, workspaceID, cwd string) func() {
	if c == nil || id == "" {
		return func() {}
	}
	return c.tracker.BeginExecWindow(id, workspaceID, "remoteexec", cwd)
}

func (c *conflictPlane) BeginPTYWindow(ptyID, workspaceID, cwd string) func() {
	if c == nil || ptyID == "" {
		return func() {}
	}
	return c.tracker.BeginExecWindow("pty:"+ptyID, workspaceID, "pty", cwd)
}

func (c *conflictPlane) EndWindow(id string) {
	if c == nil || id == "" {
		return
	}
	c.tracker.EndExecWindow(id)
	c.mu.Lock()
	delete(c.activeJobs, id)
	c.mu.Unlock()
}

func (c *conflictPlane) RecordRemoteFSMutation(workspaceID, relPath, mutationID, resultingVersion string) {
	if c == nil || relPath == "" {
		return
	}
	c.tracker.RecordRemoteFSMutation(workspaceID, relPath, mutationID, resultingVersion)
}

func (c *conflictPlane) RecordExternalConflict(workspaceID, relPath, expectedVersion, observedVersion, detail string) {
	if c == nil || relPath == "" {
		return
	}
	c.tracker.RecordExternalConflict(workspaceID, relPath, expectedVersion, observedVersion, detail)
}

func (c *conflictPlane) TrackOpenHandle(handle, workspaceID, relPath, expectedVersion string) {
	if c == nil || handle == "" || relPath == "" {
		return
	}
	release := c.tracker.TrackOpenWrite(workspaceID, relPath, expectedVersion)
	c.mu.Lock()
	if prev, ok := c.openHandles[handle]; ok && prev.release != nil {
		prev.release()
	}
	c.openHandles[handle] = trackedOpenWrite{
		workspaceID: workspaceID,
		path:        relPath,
		release:     release,
	}
	c.mu.Unlock()
}

func (c *conflictPlane) LookupOpenHandle(handle string) (string, string, bool) {
	if c == nil || handle == "" {
		return "", "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.openHandles[handle]
	return entry.workspaceID, entry.path, ok
}

func (c *conflictPlane) ReleaseOpenHandle(handle string) {
	if c == nil || handle == "" {
		return
	}
	c.mu.Lock()
	entry, ok := c.openHandles[handle]
	if ok {
		delete(c.openHandles, handle)
	}
	c.mu.Unlock()
	if ok && entry.release != nil {
		entry.release()
	}
}

func (c *conflictPlane) ReleaseAllOpenHandles() {
	if c == nil {
		return
	}
	c.mu.Lock()
	releases := make([]func(), 0, len(c.openHandles))
	for handle, entry := range c.openHandles {
		if entry.release != nil {
			releases = append(releases, entry.release)
		}
		delete(c.openHandles, handle)
	}
	c.mu.Unlock()
	for _, fn := range releases {
		fn()
	}
}

func (c *conflictPlane) refreshCompletedJobs(jobs *jobManager) {
	if c == nil || jobs == nil || jobs.stateDir == "" {
		return
	}
	c.mu.Lock()
	ids := make([]string, 0, len(c.activeJobs))
	for id := range c.activeJobs {
		ids = append(ids, id)
	}
	c.mu.Unlock()
	for _, id := range ids {
		dir := filepath.Join(jobs.stateDir, id)
		status, found := readJSONStatus(filepath.Join(dir, "status.json"))
		if found && status.State != "" && status.State != p.JobRunning {
			c.EndWindow(id)
		}
	}
}

func (c *conflictPlane) AnnotateWatchResult(workspaceID, root string, jobs *jobManager, result *p.MountWatchResult) {
	if c == nil || result == nil {
		return
	}
	c.mu.Lock()
	if result.Generation != "" && result.Generation != c.watchGen {
		c.watchGen = result.Generation
		c.classified = make(map[uint64]classifiedWatchEvent)
		c.classOrder = c.classOrder[:0]
	}
	c.mu.Unlock()
	if result.Reset || len(result.Events) == 0 {
		return
	}
	c.refreshCompletedJobs(jobs)
	for i := range result.Events {
		ev := &result.Events[i]
		c.mu.Lock()
		cached, exists := c.classified[ev.Sequence]
		c.mu.Unlock()
		if exists {
			ev.Origin = cached.origin
			ev.Quarantined = cached.quarantined
			continue
		}
		var entry classifiedWatchEvent
		if c.isInFlight(workspaceID, ev.Path) {
			entry = classifiedWatchEvent{
				origin:      p.WatchOriginAIHRemoteFS,
				quarantined: false,
			}
		} else {
			observed := statVersion(root, ev.Path)
			cls := c.tracker.ObserveWatchEvent(workspaceID, ev.Path, ev.Kind, observed)
			entry = classifiedWatchEvent{
				origin:      string(cls.Origin),
				quarantined: cls.Quarantined,
			}
		}
		c.mu.Lock()
		if result.Generation == c.watchGen {
			if _, already := c.classified[ev.Sequence]; !already {
				c.classified[ev.Sequence] = entry
				c.classOrder = append(c.classOrder, ev.Sequence)
				if len(c.classOrder) > maxClassifiedWatchEvents {
					evict := c.classOrder[0]
					c.classOrder = c.classOrder[1:]
					delete(c.classified, evict)
				}
			}
		}
		c.mu.Unlock()
		ev.Origin = entry.origin
		ev.Quarantined = entry.quarantined
	}
}

func (c *conflictPlane) List(workspaceID string) p.WatchConflictsResult {
	if c == nil {
		return p.WatchConflictsResult{Conflicts: []p.WatchConflictRecord{}}
	}
	raw := c.tracker.ListConflicts(workspaceID)
	out := make([]p.WatchConflictRecord, 0, len(raw))
	for _, rec := range raw {
		out = append(out, p.WatchConflictRecord{
			WorkspaceID:     rec.WorkspaceID,
			Path:            rec.Path,
			Origin:          string(rec.Origin),
			EventKind:       rec.EventKind,
			ExpectedVersion: rec.ExpectedVersion,
			ObservedVersion: rec.ObservedVersion,
			Detail:          rec.Detail,
			Quarantined:     rec.Quarantined,
			Occurrences:     rec.Occurrences,
			FirstSeenAt:     rec.FirstSeenAt.UnixMilli(),
			LastSeenAt:      rec.LastSeenAt.UnixMilli(),
		})
	}
	return p.WatchConflictsResult{Conflicts: out}
}

func (c *conflictPlane) Clear(workspaceID, relPath string) p.ClearWatchConflictResult {
	if c == nil {
		return p.ClearWatchConflictResult{}
	}
	relPath = strings.TrimSpace(relPath)
	if relPath == "" {
		return p.ClearWatchConflictResult{Cleared: c.tracker.ClearWorkspaceConflicts(workspaceID)}
	}
	if c.tracker.ClearConflict(workspaceID, relPath) {
		return p.ClearWatchConflictResult{Cleared: 1}
	}
	return p.ClearWatchConflictResult{}
}

// trackedWritePlane decorates writePlane so committed RemoteFS mutations,
// open write handles, lease-retired handles, and optimistic version conflicts
// feed into conflictPlane uniformly.
type trackedWritePlane struct {
	writePlane
	conflicts   *conflictPlane
	workspaceID string
	root        string
}

func wrapTrackedWritePlane(inner writePlane, conflicts *conflictPlane, workspaceID, root string) writePlane {
	if inner == nil || conflicts == nil {
		return inner
	}
	return &trackedWritePlane{
		writePlane:  inner,
		conflicts:   conflicts,
		workspaceID: workspaceID,
		root:        root,
	}
}

func (w *trackedWritePlane) Close() error {
	w.conflicts.ReleaseAllOpenHandles()
	return w.writePlane.Close()
}

func (w *trackedWritePlane) ResetSession() error {
	w.conflicts.ReleaseAllOpenHandles()
	return w.writePlane.ResetSession()
}

func (w *trackedWritePlane) Execute(ctx context.Context, in p.MutationRequest) (p.MutationResult, error) {
	paths := []string{in.Path}
	if in.Destination != "" {
		paths = append(paths, in.Destination)
	}
	endInFlight := w.conflicts.BeginInFlightMutation(w.workspaceID, paths...)
	defer endInFlight()
	res, err := w.writePlane.Execute(ctx, in)
	if err != nil {
		if p.ErrorCode(err) == p.CodeVersionConflict {
			w.conflicts.RecordExternalConflict(w.workspaceID, in.Path, metadataVersion(in.Expected), statVersion(w.root, in.Path), "RemoteFS mutation optimistic version conflict")
		}
		return res, err
	}
	if res.State == "rejected" && res.Code == p.CodeVersionConflict {
		w.conflicts.RecordExternalConflict(w.workspaceID, in.Path, metadataVersion(in.Expected), statVersion(w.root, in.Path), "RemoteFS mutation rejected on optimistic version conflict")
		return res, nil
	}
	if res.State == "committed" {
		switch in.Operation {
		case p.MutationUnlink, p.MutationRmdir:
			w.conflicts.RecordRemoteFSMutation(w.workspaceID, in.Path, in.ID, "removed")
		case p.MutationRename:
			w.conflicts.RecordRemoteFSMutation(w.workspaceID, in.Path, in.ID+":from", "removed")
			if in.Destination != "" {
				ver := metadataVersion(res.Metadata)
				if ver == "" {
					ver = statVersion(w.root, in.Destination)
				}
				w.conflicts.RecordRemoteFSMutation(w.workspaceID, in.Destination, in.ID+":to", ver)
			}
		default:
			ver := metadataVersion(res.Metadata)
			if ver == "" {
				ver = statVersion(w.root, in.Path)
			}
			w.conflicts.RecordRemoteFSMutation(w.workspaceID, in.Path, in.ID, ver)
		}
	}
	return res, nil
}

func (w *trackedWritePlane) OpenWritable(ctx context.Context, in p.MountWriteOpenRequest) (p.MountOpenResult, error) {
	res, err := w.writePlane.OpenWritable(ctx, in)
	if err != nil {
		if p.ErrorCode(err) == p.CodeVersionConflict {
			w.conflicts.RecordExternalConflict(w.workspaceID, in.Path, metadataVersion(&in.Expected), statVersion(w.root, in.Path), "RemoteFS write open optimistic version conflict")
		}
		return res, err
	}
	if res.Handle != "" {
		ver := metadataVersion(&res.Metadata)
		if ver == "" {
			ver = metadataVersion(&in.Expected)
		}
		w.conflicts.TrackOpenHandle(res.Handle, w.workspaceID, in.Path, ver)
	}
	return res, nil
}

func (w *trackedWritePlane) WriteHandle(ctx context.Context, in p.MountWriteHandleRequest) (p.MutationResult, error) {
	wsID, path, hasHandle := w.conflicts.LookupOpenHandle(in.Handle)
	if wsID == "" {
		wsID = w.workspaceID
	}
	var endInFlight func()
	if hasHandle {
		endInFlight = w.conflicts.BeginInFlightMutation(wsID, path)
		defer endInFlight()
	}
	res, err := w.writePlane.WriteHandle(ctx, in)
	if err != nil {
		if hasHandle && p.ErrorCode(err) == p.CodeVersionConflict {
			w.conflicts.RecordExternalConflict(wsID, path, "", statVersion(w.root, path), "RemoteFS write handle optimistic version conflict")
		}
		return res, err
	}
	if hasHandle && res.State == "rejected" && res.Code == p.CodeVersionConflict {
		w.conflicts.RecordExternalConflict(wsID, path, "", statVersion(w.root, path), "RemoteFS write handle rejected on optimistic version conflict")
		return res, nil
	}
	if hasHandle && res.State == "committed" {
		ver := metadataVersion(res.Metadata)
		if ver == "" {
			ver = statVersion(w.root, path)
		}
		w.conflicts.RecordRemoteFSMutation(wsID, path, in.ID, ver)
	}
	return res, nil
}

func (w *trackedWritePlane) ReleaseWriteHandle(in p.MountHandleRequest) error {
	w.conflicts.ReleaseOpenHandle(in.Handle)
	return w.writePlane.ReleaseWriteHandle(in)
}

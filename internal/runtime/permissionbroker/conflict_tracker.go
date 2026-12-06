package permissionbroker

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// WriteOrigin classifies who produced an observed filesystem mutation.
type WriteOrigin string

const (
	OriginAIHRemoteFS       WriteOrigin = "aih_remotefs"
	OriginAIHRemoteExec     WriteOrigin = "aih_remoteexec"
	OriginExternalUnmanaged WriteOrigin = "external_unmanaged"
)

const (
	defaultExecGraceWindow = 2 * time.Second
	defaultRemoteFSEchoTTL = 5 * time.Second
)

// ConflictTrackerOptions tunes attribution windows for WriteConflictTracker.
type ConflictTrackerOptions struct {
	ExecGraceWindow time.Duration
	RemoteFSEchoTTL time.Duration
	CaseInsensitive bool
	Now             func() time.Time
}

// ExecWindow tracks one active or recently exited RemoteExec/PTY execution
// scope so watch events produced during execution are attributed accurately.
type ExecWindow struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspaceId"`
	Kind        string    `json:"kind"` // "remoteexec" or "pty"
	Cwd         string    `json:"cwd"`
	StartedAt   time.Time `json:"startedAt"`
	EndedAt     time.Time `json:"endedAt,omitempty"`
}

// ConflictRecord captures per-path write conflict quarantine state without
// globally poisoning the entire workspace mount.
type ConflictRecord struct {
	WorkspaceID     string      `json:"workspaceId"`
	Path            string      `json:"path"`
	Origin          WriteOrigin `json:"origin"`
	EventKind       string      `json:"eventKind,omitempty"`
	ExpectedVersion string      `json:"expectedVersion,omitempty"`
	ObservedVersion string      `json:"observedVersion,omitempty"`
	Detail          string      `json:"detail,omitempty"`
	Quarantined     bool        `json:"quarantined"`
	Occurrences     int         `json:"occurrences"`
	FirstSeenAt     time.Time   `json:"firstSeenAt"`
	LastSeenAt      time.Time   `json:"lastSeenAt"`
}

// WatchClassification is returned when a RemoteWatch event is evaluated.
type WatchClassification struct {
	WorkspaceID string          `json:"workspaceId"`
	Path        string          `json:"path"`
	Origin      WriteOrigin     `json:"origin"`
	WindowID    string          `json:"windowId,omitempty"`
	MutationID  string          `json:"mutationId,omitempty"`
	Quarantined bool            `json:"quarantined"`
	Conflict    *ConflictRecord `json:"conflict,omitempty"`
}

type trackedMutation struct {
	workspaceID string
	path        string
	mutationID  string
	version     string
	recordedAt  time.Time
}

type openWriteHandle struct {
	id              uint64
	workspaceID     string
	path            string
	expectedVersion string
	openedAt        time.Time
}

type conflictKey struct {
	workspaceID string
	pathKey     string
}

const maxTrackedLastVersions = 4096

type trackedVersion struct {
	version   string
	updatedAt time.Time
}

// WriteConflictTracker correlates active RemoteExec/PTY windows, RemoteFS
// authority mutations, open AIH write handles, and RemoteWatch events.
// External unmanaged write competition quarantines only the affected path
// rather than globally poisoning the mount.
type WriteConflictTracker struct {
	mu              sync.Mutex
	execGrace       time.Duration
	remoteFSEchoTTL time.Duration
	caseInsensitive bool
	now             func() time.Time

	windows     map[string]*ExecWindow
	mutations   map[conflictKey][]trackedMutation
	openWrites  map[conflictKey][]*openWriteHandle
	lastVersion map[conflictKey]trackedVersion
	conflicts   map[conflictKey]*ConflictRecord
	nextWriteID uint64
}

func NewWriteConflictTracker(opts ConflictTrackerOptions) *WriteConflictTracker {
	execGrace := opts.ExecGraceWindow
	if execGrace <= 0 {
		execGrace = defaultExecGraceWindow
	}
	echoTTL := opts.RemoteFSEchoTTL
	if echoTTL <= 0 {
		echoTTL = defaultRemoteFSEchoTTL
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &WriteConflictTracker{
		execGrace:       execGrace,
		remoteFSEchoTTL: echoTTL,
		caseInsensitive: opts.CaseInsensitive,
		now:             nowFn,
		windows:         make(map[string]*ExecWindow),
		mutations:       make(map[conflictKey][]trackedMutation),
		openWrites:      make(map[conflictKey][]*openWriteHandle),
		lastVersion:     make(map[conflictKey]trackedVersion),
		conflicts:       make(map[conflictKey]*ConflictRecord),
	}
}

// BeginExecWindow registers an active RemoteExec or PTY command window and
// returns an idempotent finish callback that starts the post-exit grace period.
func (t *WriteConflictTracker) BeginExecWindow(id, workspaceID, kind, cwd string) func() {
	normCwd, ok := normalizeWorkspacePath(cwd)
	if !ok {
		normCwd = "."
	}
	t.mu.Lock()
	now := t.now()
	t.pruneLocked(now)
	t.windows[id] = &ExecWindow{
		ID:          id,
		WorkspaceID: workspaceID,
		Kind:        kind,
		Cwd:         normCwd,
		StartedAt:   now,
	}
	t.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			t.EndExecWindow(id)
		})
	}
}

// EndExecWindow marks an execution window finished while keeping it eligible
// during ExecGraceWindow to attribute trailing watch notifications.
func (t *WriteConflictTracker) EndExecWindow(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if w, ok := t.windows[id]; ok && w.EndedAt.IsZero() {
		w.EndedAt = t.now()
	}
}

// ActiveExecWindows returns currently active (or in-grace) RemoteExec/PTY windows.
func (t *WriteConflictTracker) ActiveExecWindows(workspaceID string) []ExecWindow {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked(t.now())
	out := make([]ExecWindow, 0, len(t.windows))
	for _, w := range t.windows {
		if workspaceID != "" && w.WorkspaceID != workspaceID {
			continue
		}
		out = append(out, *w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// TrackOpenWrite records an in-flight AIH RemoteFS write handle on relPath so
// concurrent external mutations immediately quarantine that path only.
func (t *WriteConflictTracker) TrackOpenWrite(workspaceID, relPath, expectedVersion string) func() {
	norm, ok := normalizeWorkspacePath(relPath)
	if !ok {
		return func() {}
	}
	key := t.key(workspaceID, norm)
	t.mu.Lock()
	t.nextWriteID++
	handleID := t.nextWriteID
	entry := &openWriteHandle{
		id:              handleID,
		workspaceID:     workspaceID,
		path:            norm,
		expectedVersion: expectedVersion,
		openedAt:        t.now(),
	}
	t.openWrites[key] = append(t.openWrites[key], entry)
	if expectedVersion != "" {
		t.setLastVersionLocked(key, expectedVersion, entry.openedAt)
	}
	t.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			list := t.openWrites[key]
			for i, h := range list {
				if h.id == handleID {
					list = append(list[:i], list[i+1:]...)
					break
				}
			}
			if len(list) == 0 {
				delete(t.openWrites, key)
			} else {
				t.openWrites[key] = list
			}
		})
	}
}

// RecordRemoteFSMutation logs a committed AIH RemoteFS authority mutation so
// its corresponding RemoteWatch echo is attributed to aih_remotefs.
func (t *WriteConflictTracker) RecordRemoteFSMutation(workspaceID, relPath, mutationID, resultingVersion string) {
	norm, ok := normalizeWorkspacePath(relPath)
	if !ok {
		return
	}
	key := t.key(workspaceID, norm)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.pruneLocked(now)
	t.mutations[key] = append(t.mutations[key], trackedMutation{
		workspaceID: workspaceID,
		path:        norm,
		mutationID:  mutationID,
		version:     resultingVersion,
		recordedAt:  now,
	})
	if resultingVersion != "" {
		t.setLastVersionLocked(key, resultingVersion, now)
	}
}

// ObserveWatchEvent classifies an incoming RemoteWatch event against known
// RemoteFS mutations and active RemoteExec/PTY windows, quarantining only the
// affected path when unmanaged external write competition is detected.
func (t *WriteConflictTracker) ObserveWatchEvent(workspaceID, relPath, eventKind, observedVersion string) WatchClassification {
	norm, ok := normalizeWorkspacePath(relPath)
	if !ok {
		norm = strings.TrimSpace(relPath)
	}
	key := t.key(workspaceID, norm)

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.pruneLocked(now)

	// 1. Check recent AIH RemoteFS mutation echoes (scan backwards so slightly
	// out-of-order watch echoes for rapid mutations are still recognized).
	if muts := t.mutations[key]; len(muts) > 0 {
		for i := len(muts) - 1; i >= 0; i-- {
			m := muts[i]
			if observedVersion == "" || m.version == "" || observedVersion == m.version {
				return WatchClassification{
					WorkspaceID: workspaceID,
					Path:        norm,
					Origin:      OriginAIHRemoteFS,
					MutationID:  m.mutationID,
				}
			}
		}
	}

	// 2. Check active (or in-grace) RemoteExec / PTY execution window covering this path.
	if win := t.matchExecWindowLocked(workspaceID, norm); win != nil {
		// If an AIH RemoteFS write handle is simultaneously open on the exact
		// same path, quarantine that single path for explicit reconciliation.
		if writes := t.openWrites[key]; len(writes) > 0 {
			rec := t.quarantineLocked(key, workspaceID, norm, OriginAIHRemoteExec, eventKind, writes[len(writes)-1].expectedVersion, observedVersion, "concurrent RemoteExec/PTY write while RemoteFS write handle is open", now)
			return WatchClassification{
				WorkspaceID: workspaceID,
				Path:        norm,
				Origin:      OriginAIHRemoteExec,
				WindowID:    win.ID,
				Quarantined: true,
				Conflict:    &rec,
			}
		}
		return WatchClassification{
			WorkspaceID: workspaceID,
			Path:        norm,
			Origin:      OriginAIHRemoteExec,
			WindowID:    win.ID,
		}
	}

	// 3. Unmanaged external write detected. Quarantine ONLY this path when it
	// collides with an active AIH write handle, diverges from the last AIH
	// authority version tracked for this path, or lacks an observed version to
	// prove invariance against a tracked version.
	expectedVersion := t.lastVersion[key].version
	hasOpenWrite := len(t.openWrites[key]) > 0
	if hasOpenWrite {
		expectedVersion = t.openWrites[key][len(t.openWrites[key])-1].expectedVersion
	}
	versionDiverged := observedVersion != "" && expectedVersion != "" && observedVersion != expectedVersion
	if hasOpenWrite || versionDiverged || (observedVersion == "" && expectedVersion != "") {
		detail := "external unmanaged modification collided with tracked AIH file state"
		if hasOpenWrite {
			detail = "external unmanaged modification occurred during open AIH RemoteFS write"
		}
		rec := t.quarantineLocked(key, workspaceID, norm, OriginExternalUnmanaged, eventKind, expectedVersion, observedVersion, detail, now)
		return WatchClassification{
			WorkspaceID: workspaceID,
			Path:        norm,
			Origin:      OriginExternalUnmanaged,
			Quarantined: true,
			Conflict:    &rec,
		}
	}

	return WatchClassification{
		WorkspaceID: workspaceID,
		Path:        norm,
		Origin:      OriginExternalUnmanaged,
	}
}

// RecordExternalConflict explicitly quarantines a single path (for example on
// a RemoteFS optimistic-version conflict) without poisoning sibling paths.
func (t *WriteConflictTracker) RecordExternalConflict(workspaceID, relPath, expectedVersion, observedVersion, detail string) ConflictRecord {
	norm, ok := normalizeWorkspacePath(relPath)
	if !ok {
		norm = strings.TrimSpace(relPath)
	}
	key := t.key(workspaceID, norm)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if detail == "" {
		detail = "authority version conflict caused by unmanaged writer"
	}
	return t.quarantineLocked(key, workspaceID, norm, OriginExternalUnmanaged, "version_conflict", expectedVersion, observedVersion, detail, now)
}

// IsQuarantined reports whether only this specific path is currently quarantined.
func (t *WriteConflictTracker) IsQuarantined(workspaceID, relPath string) (ConflictRecord, bool) {
	return t.InspectConflict(workspaceID, relPath)
}

// InspectConflict returns the conflict quarantine record for one path.
func (t *WriteConflictTracker) InspectConflict(workspaceID, relPath string) (ConflictRecord, bool) {
	norm, ok := normalizeWorkspacePath(relPath)
	if !ok {
		norm = strings.TrimSpace(relPath)
	}
	key := t.key(workspaceID, norm)
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, found := t.conflicts[key]
	if !found || !rec.Quarantined {
		return ConflictRecord{}, false
	}
	return *rec, true
}

// ListConflicts returns all quarantined paths (filtered by workspaceID if non-empty).
func (t *WriteConflictTracker) ListConflicts(workspaceID string) []ConflictRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]ConflictRecord, 0, len(t.conflicts))
	for _, rec := range t.conflicts {
		if !rec.Quarantined {
			continue
		}
		if workspaceID != "" && rec.WorkspaceID != workspaceID {
			continue
		}
		out = append(out, *rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].WorkspaceID != out[j].WorkspaceID {
			return out[i].WorkspaceID < out[j].WorkspaceID
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// ClearConflict clears quarantine state for one reconciled path.
func (t *WriteConflictTracker) ClearConflict(workspaceID, relPath string) bool {
	norm, ok := normalizeWorkspacePath(relPath)
	if !ok {
		norm = strings.TrimSpace(relPath)
	}
	key := t.key(workspaceID, norm)
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, found := t.conflicts[key]; !found {
		return false
	}
	delete(t.conflicts, key)
	return true
}

// ClearWorkspaceConflicts clears all quarantined paths in a workspace and
// returns the number of records removed.
func (t *WriteConflictTracker) ClearWorkspaceConflicts(workspaceID string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	removed := 0
	for k := range t.conflicts {
		if workspaceID == "" || k.workspaceID == workspaceID {
			delete(t.conflicts, k)
			removed++
		}
	}
	return removed
}

func (t *WriteConflictTracker) key(workspaceID, normalizedPath string) conflictKey {
	pk := normalizedPath
	if t.caseInsensitive {
		pk = strings.ToLower(pk)
	}
	return conflictKey{workspaceID: workspaceID, pathKey: pk}
}

func (t *WriteConflictTracker) quarantineLocked(key conflictKey, workspaceID, normPath string, origin WriteOrigin, eventKind, expectedVersion, observedVersion, detail string, now time.Time) ConflictRecord {
	if existing, ok := t.conflicts[key]; ok {
		existing.Origin = origin
		existing.EventKind = eventKind
		if expectedVersion != "" {
			existing.ExpectedVersion = expectedVersion
		}
		if observedVersion != "" {
			existing.ObservedVersion = observedVersion
		}
		if detail != "" {
			existing.Detail = detail
		}
		existing.Quarantined = true
		existing.Occurrences++
		existing.LastSeenAt = now
		return *existing
	}
	rec := &ConflictRecord{
		WorkspaceID:     workspaceID,
		Path:            normPath,
		Origin:          origin,
		EventKind:       eventKind,
		ExpectedVersion: expectedVersion,
		ObservedVersion: observedVersion,
		Detail:          detail,
		Quarantined:     true,
		Occurrences:     1,
		FirstSeenAt:     now,
		LastSeenAt:      now,
	}
	t.conflicts[key] = rec
	return *rec
}

func (t *WriteConflictTracker) matchExecWindowLocked(workspaceID, normPath string) *ExecWindow {
	var best *ExecWindow
	for _, w := range t.windows {
		if w.WorkspaceID != workspaceID {
			continue
		}
		if !t.windowCoversPath(w.Cwd, normPath) {
			continue
		}
		if best == nil || w.StartedAt.After(best.StartedAt) {
			best = w
		}
	}
	return best
}

func (t *WriteConflictTracker) windowCoversPath(cwd, target string) bool {
	if cwd == "" || cwd == "." {
		return true
	}
	if t.caseInsensitive {
		lc, lt := strings.ToLower(cwd), strings.ToLower(target)
		return lt == lc || strings.HasPrefix(lt, lc+"/")
	}
	return target == cwd || strings.HasPrefix(target, cwd+"/")
}

func (t *WriteConflictTracker) pruneLocked(now time.Time) {
	for id, w := range t.windows {
		if !w.EndedAt.IsZero() && now.Sub(w.EndedAt) > t.execGrace {
			delete(t.windows, id)
		}
	}
	for k, list := range t.mutations {
		kept := list[:0]
		for _, m := range list {
			if now.Sub(m.recordedAt) <= t.remoteFSEchoTTL {
				kept = append(kept, m)
			}
		}
		if len(kept) == 0 {
			delete(t.mutations, k)
		} else {
			t.mutations[k] = kept
		}
	}
	if len(t.lastVersion) > maxTrackedLastVersions {
		t.evictOldestVersionsLocked(maxTrackedLastVersions)
	}
}

func (t *WriteConflictTracker) setLastVersionLocked(key conflictKey, version string, now time.Time) {
	t.lastVersion[key] = trackedVersion{version: version, updatedAt: now}
	if len(t.lastVersion) > maxTrackedLastVersions {
		t.evictOldestVersionsLocked(maxTrackedLastVersions)
	}
}

func (t *WriteConflictTracker) evictOldestVersionsLocked(limit int) {
	for len(t.lastVersion) > limit {
		var oldestKey conflictKey
		var oldestTime time.Time
		first := true
		for k, v := range t.lastVersion {
			if _, hasOpen := t.openWrites[k]; hasOpen {
				continue
			}
			if first || v.updatedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.updatedAt
				first = false
			}
		}
		if first {
			return
		}
		delete(t.lastVersion, oldestKey)
	}
}

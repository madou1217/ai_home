// Package todolist provides a shared, atomic, cross-process TodoList store
// backed by <aiHome>/run/todolist/store.json.
//
// Both the WebUI Markdown Editor TodoList (via HTTP + SSE bidirectional sync)
// and the `aih todolist` / `aih todo` CLI read and write the exact same store,
// keeping groups, tasks, completion state, notes, and priorities synchronized
// across browser windows and terminal sessions.
package todolist

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultWorkspace matches web/src/features/markdown-editor/markdown-workspaces.ts.
	DefaultWorkspace = "personal"
	storeVersion     = 1
)

// Group mirrors MarkdownTaskGroup in WebUI markdown-editor.
type Group struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
	DeletedAt int64  `json:"deletedAt,omitempty"`
}

// Task mirrors MarkdownTask in WebUI markdown-editor, extended with optional
// CLI-friendly note and priority metadata (preserved transparently by IndexedDB).
type Task struct {
	ID                   string   `json:"id"`
	Workspace            string   `json:"workspace"`
	GroupID              string   `json:"groupId,omitempty"`
	Title                string   `json:"title"`
	Done                 bool     `json:"done"`
	Note                 string   `json:"note,omitempty"`
	Priority             string   `json:"priority,omitempty"` // "", "p0", "p1", "p2"
	DocumentKeys         []string `json:"documentKeys"`
	ExplicitDocumentKeys []string `json:"explicitDocumentKeys,omitempty"`
	InlineDocumentKeys   []string `json:"inlineDocumentKeys,omitempty"`
	CreatedAt            int64    `json:"createdAt"`
	UpdatedAt            int64    `json:"updatedAt"`
	BatchPosition        int      `json:"batchPosition"`
	DeletedAt            int64    `json:"deletedAt,omitempty"`
}

// Snapshot represents an immutable read of all active groups, tasks, and tombstones.
type Snapshot struct {
	Version         int              `json:"version"`
	UpdatedAtMs     int64            `json:"updatedAtMs"`
	Groups          []Group          `json:"groups"`
	Tasks           []Task           `json:"tasks"`
	DeletedGroupIDs map[string]int64 `json:"deletedGroupIds,omitempty"`
	DeletedTaskIDs  map[string]int64 `json:"deletedTaskIds,omitempty"`
}

// SyncPayload is sent by clients (such as WebUI IndexedDB) for LWW bidirectional merge.
type SyncPayload struct {
	Workspace       string           `json:"workspace,omitempty"`
	Groups          []Group          `json:"groups,omitempty"`
	Tasks           []Task           `json:"tasks,omitempty"`
	DeletedGroupIDs map[string]int64 `json:"deletedGroupIds,omitempty"`
	DeletedTaskIDs  map[string]int64 `json:"deletedTaskIds,omitempty"`
}

// NewTaskInput describes one task to create.
type NewTaskInput struct {
	ID        string `json:"id,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	GroupID   string `json:"groupId,omitempty"`
	Title     string `json:"title"`
	Done      bool   `json:"done,omitempty"`
	Note      string `json:"note,omitempty"`
	Priority  string `json:"priority,omitempty"`
}

// TaskPatch updates selected fields of an existing task.
type TaskPatch struct {
	Title    *string `json:"title,omitempty"`
	Done     *bool   `json:"done,omitempty"`
	GroupID  *string `json:"groupId,omitempty"`
	Note     *string `json:"note,omitempty"`
	Priority *string `json:"priority,omitempty"`
}

// ChangeEvent is emitted over SSE whenever the store changes (via API or CLI file write).
type ChangeEvent struct {
	Type        string `json:"type"`
	UpdatedAtMs int64  `json:"updatedAtMs"`
}

type persistedDoc struct {
	Version         int              `json:"version"`
	UpdatedAtMs     int64            `json:"updatedAtMs"`
	Groups          map[string]Group `json:"groups"`
	Tasks           map[string]Task  `json:"tasks"`
	DeletedGroupIDs map[string]int64 `json:"deletedGroupIds,omitempty"`
	DeletedTaskIDs  map[string]int64 `json:"deletedTaskIds,omitempty"`
}

// Store manages atomic persistence and live change subscriptions.
type Store struct {
	path string

	mu          sync.RWMutex
	doc         persistedDoc
	lastModTime time.Time

	subMu       sync.Mutex
	subs        map[chan ChangeEvent]struct{}
	watcherOnce sync.Once
	stopWatch   chan struct{}
}

// New opens or initializes the TodoList store under <aiHomeDir>/run/todolist/store.json.
func New(aiHomeDir string) (*Store, error) {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return nil, errors.New("aiHomeDir 不能为空")
	}
	s := &Store{
		path: filepath.Join(home, "run", "todolist", "store.json"),
		doc: persistedDoc{
			Version:         storeVersion,
			Groups:          map[string]Group{},
			Tasks:           map[string]Task{},
			DeletedGroupIDs: map[string]int64{},
			DeletedTaskIDs:  map[string]int64{},
		},
		subs:      map[chan ChangeEvent]struct{}{},
		stopWatch: make(chan struct{}),
	}
	_ = s.reloadLocked()
	return s, nil
}

// Close stops the optional background file watcher.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.subMu.Lock()
	select {
	case <-s.stopWatch:
	default:
		close(s.stopWatch)
	}
	for ch := range s.subs {
		close(ch)
		delete(s.subs, ch)
	}
	s.subMu.Unlock()
	return nil
}

// Subscribe registers a live change listener (and starts polling file mtime so
// direct CLI edits from `aih todo` are broadcast immediately to WebUI clients).
func (s *Store) Subscribe() (<-chan ChangeEvent, func()) {
	ch := make(chan ChangeEvent, 32)
	s.subMu.Lock()
	s.subs[ch] = struct{}{}
	s.subMu.Unlock()

	s.watcherOnce.Do(func() {
		go s.watchFileLoop()
	})

	return ch, func() {
		s.subMu.Lock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
		s.subMu.Unlock()
	}
}

func (s *Store) watchFileLoop() {
	ticker := time.NewTicker(1200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopWatch:
			return
		case <-ticker.C:
			s.subMu.Lock()
			hasSubs := len(s.subs) > 0
			s.subMu.Unlock()
			if !hasSubs {
				continue
			}
			s.mu.Lock()
			changed, updatedAt := s.reloadIfChangedLocked()
			s.mu.Unlock()
			if changed {
				s.broadcast(ChangeEvent{Type: "changed", UpdatedAtMs: updatedAt})
			}
		}
	}
}

func (s *Store) broadcast(evt ChangeEvent) {
	s.subMu.Lock()
	for ch := range s.subs {
		select {
		case ch <- evt:
		default:
		}
	}
	s.subMu.Unlock()
}

func (s *Store) reloadIfChangedLocked() (bool, int64) {
	info, err := os.Stat(s.path)
	if err != nil {
		return false, s.doc.UpdatedAtMs
	}
	if !s.lastModTime.IsZero() && !info.ModTime().After(s.lastModTime) {
		return false, s.doc.UpdatedAtMs
	}
	prevUpdated := s.doc.UpdatedAtMs
	if err := s.reloadLocked(); err != nil {
		return false, prevUpdated
	}
	return s.doc.UpdatedAtMs != prevUpdated || info.ModTime().After(s.lastModTime), s.doc.UpdatedAtMs
}

func (s *Store) reloadLocked() error {
	info, err := os.Stat(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var loaded persistedDoc
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return err
	}
	if loaded.Groups == nil {
		loaded.Groups = map[string]Group{}
	}
	if loaded.Tasks == nil {
		loaded.Tasks = map[string]Task{}
	}
	if loaded.DeletedGroupIDs == nil {
		loaded.DeletedGroupIDs = map[string]int64{}
	}
	if loaded.DeletedTaskIDs == nil {
		loaded.DeletedTaskIDs = map[string]int64{}
	}
	if loaded.Version == 0 {
		loaded.Version = storeVersion
	}
	s.doc = loaded
	s.lastModTime = info.ModTime()
	return nil
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	s.doc.Version = storeVersion
	now := time.Now().UnixMilli()
	if now <= s.doc.UpdatedAtMs {
		now = s.doc.UpdatedAtMs + 1
	}
	s.doc.UpdatedAtMs = now

	encoded, err := json.MarshalIndent(s.doc, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp." + randomHex(6)
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if info, statErr := os.Stat(s.path); statErr == nil {
		s.lastModTime = info.ModTime()
	}
	return nil
}

// Snapshot returns active groups and tasks (optionally filtered to one workspace).
func (s *Store) Snapshot(workspace string) Snapshot {
	s.mu.Lock()
	_, _ = s.reloadIfChangedLocked()
	snap := s.buildSnapshotLocked(strings.TrimSpace(workspace))
	s.mu.Unlock()
	return snap
}

func (s *Store) buildSnapshotLocked(workspace string) Snapshot {
	groups := make([]Group, 0, len(s.doc.Groups))
	for _, g := range s.doc.Groups {
		if g.DeletedAt > 0 {
			continue
		}
		if workspace != "" && g.Workspace != workspace {
			continue
		}
		groups = append(groups, g)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].CreatedAt != groups[j].CreatedAt {
			return groups[i].CreatedAt < groups[j].CreatedAt
		}
		return groups[i].ID < groups[j].ID
	})

	tasks := make([]Task, 0, len(s.doc.Tasks))
	for _, t := range s.doc.Tasks {
		if t.DeletedAt > 0 {
			continue
		}
		if workspace != "" && t.Workspace != workspace {
			continue
		}
		if t.DocumentKeys == nil {
			t.DocumentKeys = []string{}
		}
		tasks = append(tasks, t)
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].CreatedAt != tasks[j].CreatedAt {
			return tasks[i].CreatedAt > tasks[j].CreatedAt
		}
		if tasks[i].BatchPosition != tasks[j].BatchPosition {
			return tasks[i].BatchPosition < tasks[j].BatchPosition
		}
		return tasks[i].ID < tasks[j].ID
	})

	delGroups := make(map[string]int64, len(s.doc.DeletedGroupIDs))
	for k, v := range s.doc.DeletedGroupIDs {
		delGroups[k] = v
	}
	delTasks := make(map[string]int64, len(s.doc.DeletedTaskIDs))
	for k, v := range s.doc.DeletedTaskIDs {
		delTasks[k] = v
	}

	return Snapshot{
		Version:         storeVersion,
		UpdatedAtMs:     s.doc.UpdatedAtMs,
		Groups:          groups,
		Tasks:           tasks,
		DeletedGroupIDs: delGroups,
		DeletedTaskIDs:  delTasks,
	}
}

// UpsertGroup creates or renames a group in a workspace.
func (s *Store) UpsertGroup(id, workspace, name string) (Group, error) {
	ws := normalizeWorkspace(workspace)
	clean := strings.TrimSpace(name)
	if clean == "" {
		return Group{}, errors.New("请输入分组名称")
	}
	if len([]rune(clean)) > 120 {
		return Group{}, errors.New("分组名称最多 120 个字符")
	}
	if clean == "未分组" || clean == "全部待办" {
		return Group{}, errors.New("此名称为系统视图保留，请使用其他名称")
	}

	s.mu.Lock()
	_, _ = s.reloadIfChangedLocked()
	now := time.Now().UnixMilli()
	targetID := strings.TrimSpace(id)
	for _, g := range s.doc.Groups {
		if g.Workspace == ws && g.ID != targetID && strings.EqualFold(g.Name, clean) {
			s.mu.Unlock()
			return g, nil
		}
	}
	var out Group
	if targetID != "" {
		if existing, ok := s.doc.Groups[targetID]; ok {
			existing.Name = clean
			existing.UpdatedAt = now
			existing.DeletedAt = 0
			out = existing
		} else {
			out = Group{ID: targetID, Workspace: ws, Name: clean, CreatedAt: now, UpdatedAt: now}
		}
	} else {
		out = Group{ID: newUUID(), Workspace: ws, Name: clean, CreatedAt: now, UpdatedAt: now}
	}
	delete(s.doc.DeletedGroupIDs, out.ID)
	s.doc.Groups[out.ID] = out
	err := s.saveLocked()
	updated := s.doc.UpdatedAtMs
	s.mu.Unlock()
	if err != nil {
		return Group{}, err
	}
	s.broadcast(ChangeEvent{Type: "changed", UpdatedAtMs: updated})
	return out, nil
}

// DeleteGroup tombstones a group and clears groupId on its tasks.
func (s *Store) DeleteGroup(id string) error {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return errors.New("缺少分组 ID")
	}
	s.mu.Lock()
	_, _ = s.reloadIfChangedLocked()
	now := time.Now().UnixMilli()
	delete(s.doc.Groups, cleanID)
	s.doc.DeletedGroupIDs[cleanID] = now
	for tid, t := range s.doc.Tasks {
		if t.GroupID == cleanID {
			t.GroupID = ""
			t.UpdatedAt = now
			s.doc.Tasks[tid] = t
		}
	}
	err := s.saveLocked()
	updated := s.doc.UpdatedAtMs
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.broadcast(ChangeEvent{Type: "changed", UpdatedAtMs: updated})
	return nil
}

// CreateTasks inserts one or more tasks atomically.
func (s *Store) CreateTasks(inputs []NewTaskInput) ([]Task, error) {
	if len(inputs) == 0 {
		return nil, errors.New("请至少添加一项待办")
	}
	s.mu.Lock()
	_, _ = s.reloadIfChangedLocked()
	now := time.Now().UnixMilli()
	created := make([]Task, 0, len(inputs))
	for idx, in := range inputs {
		title := strings.TrimSpace(in.Title)
		if title == "" {
			s.mu.Unlock()
			return nil, errors.New("请输入待办名称")
		}
		ws := normalizeWorkspace(in.Workspace)
		tid := strings.TrimSpace(in.ID)
		if tid == "" {
			tid = newUUID()
		}
		row := Task{
			ID:                   tid,
			Workspace:            ws,
			GroupID:              strings.TrimSpace(in.GroupID),
			Title:                title,
			Done:                 in.Done,
			Note:                 strings.TrimSpace(in.Note),
			Priority:             normalizePriority(in.Priority),
			DocumentKeys:         []string{},
			ExplicitDocumentKeys: []string{},
			CreatedAt:            now,
			UpdatedAt:            now,
			BatchPosition:        idx,
		}
		delete(s.doc.DeletedTaskIDs, row.ID)
		s.doc.Tasks[row.ID] = row
		created = append(created, row)
	}
	err := s.saveLocked()
	updated := s.doc.UpdatedAtMs
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.broadcast(ChangeEvent{Type: "changed", UpdatedAtMs: updated})
	return created, nil
}

// UpdateTask mutates an existing task's fields.
func (s *Store) UpdateTask(id string, patch TaskPatch) (Task, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return Task{}, errors.New("缺少待办 ID")
	}
	s.mu.Lock()
	_, _ = s.reloadIfChangedLocked()
	cur, ok := s.doc.Tasks[cleanID]
	if !ok {
		s.mu.Unlock()
		return Task{}, fmt.Errorf("未找到待办 %s", cleanID)
	}
	changed := false
	if patch.Title != nil {
		title := strings.TrimSpace(*patch.Title)
		if title == "" {
			s.mu.Unlock()
			return Task{}, errors.New("待办名称不能为空")
		}
		if cur.Title != title {
			cur.Title = title
			changed = true
		}
	}
	if patch.Done != nil && cur.Done != *patch.Done {
		cur.Done = *patch.Done
		changed = true
	}
	if patch.GroupID != nil {
		gid := strings.TrimSpace(*patch.GroupID)
		if cur.GroupID != gid {
			cur.GroupID = gid
			changed = true
		}
	}
	if patch.Note != nil {
		note := strings.TrimSpace(*patch.Note)
		if cur.Note != note {
			cur.Note = note
			changed = true
		}
	}
	if patch.Priority != nil {
		prio := normalizePriority(*patch.Priority)
		if cur.Priority != prio {
			cur.Priority = prio
			changed = true
		}
	}
	if !changed {
		s.mu.Unlock()
		return cur, nil
	}
	cur.UpdatedAt = time.Now().UnixMilli()
	s.doc.Tasks[cleanID] = cur
	err := s.saveLocked()
	updated := s.doc.UpdatedAtMs
	s.mu.Unlock()
	if err != nil {
		return Task{}, err
	}
	s.broadcast(ChangeEvent{Type: "changed", UpdatedAtMs: updated})
	return cur, nil
}

// DeleteTask removes a task and records a tombstone so sync never resurrects it.
func (s *Store) DeleteTask(id string) error {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return errors.New("缺少待办 ID")
	}
	s.mu.Lock()
	_, _ = s.reloadIfChangedLocked()
	now := time.Now().UnixMilli()
	delete(s.doc.Tasks, cleanID)
	s.doc.DeletedTaskIDs[cleanID] = now
	err := s.saveLocked()
	updated := s.doc.UpdatedAtMs
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.broadcast(ChangeEvent{Type: "changed", UpdatedAtMs: updated})
	return nil
}

// Merge performs a deterministic Last-Write-Wins merge between incoming client
// state (such as WebUI IndexedDB) and the server store, returning the merged view.
func (s *Store) Merge(in SyncPayload) (Snapshot, error) {
	s.mu.Lock()
	_, _ = s.reloadIfChangedLocked()
	dirty := false

	// 1. Merge deleted tombstones first.
	for gid, ts := range in.DeletedGroupIDs {
		if gid == "" || ts <= 0 {
			continue
		}
		if ts > s.doc.DeletedGroupIDs[gid] {
			s.doc.DeletedGroupIDs[gid] = ts
			dirty = true
		}
		if existing, ok := s.doc.Groups[gid]; ok && ts >= existing.UpdatedAt {
			delete(s.doc.Groups, gid)
			dirty = true
		}
	}
	for tid, ts := range in.DeletedTaskIDs {
		if tid == "" || ts <= 0 {
			continue
		}
		if ts > s.doc.DeletedTaskIDs[tid] {
			s.doc.DeletedTaskIDs[tid] = ts
			dirty = true
		}
		if existing, ok := s.doc.Tasks[tid]; ok && ts >= existing.UpdatedAt {
			delete(s.doc.Tasks, tid)
			dirty = true
		}
	}

	// 2. Merge groups by ID (LWW by UpdatedAt, respecting tombstones).
	for _, g := range in.Groups {
		if strings.TrimSpace(g.ID) == "" || strings.TrimSpace(g.Name) == "" {
			continue
		}
		g.Workspace = normalizeWorkspace(g.Workspace)
		if delTS := s.doc.DeletedGroupIDs[g.ID]; delTS > 0 && delTS >= g.UpdatedAt {
			continue
		}
		existing, ok := s.doc.Groups[g.ID]
		if !ok || g.UpdatedAt > existing.UpdatedAt {
			s.doc.Groups[g.ID] = g
			dirty = true
		}
	}

	// 3. Merge tasks by ID (LWW by UpdatedAt, preserving non-empty CLI fields when client didn't know about them).
	for _, t := range in.Tasks {
		if strings.TrimSpace(t.ID) == "" || strings.TrimSpace(t.Title) == "" {
			continue
		}
		t.Workspace = normalizeWorkspace(t.Workspace)
		if t.DocumentKeys == nil {
			t.DocumentKeys = []string{}
		}
		if delTS := s.doc.DeletedTaskIDs[t.ID]; delTS > 0 && delTS >= t.UpdatedAt {
			continue
		}
		existing, ok := s.doc.Tasks[t.ID]
		if !ok {
			s.doc.Tasks[t.ID] = t
			dirty = true
			continue
		}
		if t.UpdatedAt > existing.UpdatedAt {
			if t.Note == "" && existing.Note != "" {
				t.Note = existing.Note
			}
			if t.Priority == "" && existing.Priority != "" {
				t.Priority = existing.Priority
			}
			s.doc.Tasks[t.ID] = t
			dirty = true
		}
	}

	if dirty {
		if err := s.saveLocked(); err != nil {
			s.mu.Unlock()
			return Snapshot{}, err
		}
	}
	updated := s.doc.UpdatedAtMs
	snap := s.buildSnapshotLocked(strings.TrimSpace(in.Workspace))
	s.mu.Unlock()

	if dirty {
		s.broadcast(ChangeEvent{Type: "changed", UpdatedAtMs: updated})
	}
	return snap, nil
}

func normalizeWorkspace(ws string) string {
	clean := strings.TrimSpace(ws)
	if clean == "" {
		return DefaultWorkspace
	}
	return clean
}

func normalizePriority(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "p0", "high", "urgent", "高":
		return "p0"
	case "p1", "medium", "normal", "中":
		return "p1"
	case "p2", "low", "低":
		return "p2"
	default:
		return ""
	}
}

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func newUUID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16])
}

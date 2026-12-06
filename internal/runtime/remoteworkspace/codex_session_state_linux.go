//go:build linux

package remoteworkspace

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"golang.org/x/sys/unix"
)

const codexHistoryLimit = 64 * 1024 * 1024

type codexThreadState struct {
	ID, Cwd, Path, HistoryMode, ModelProvider, CLIVersion string
	Ephemeral                                             bool
	Environments                                          json.RawMessage
	Status                                                struct{ Type string }
	ParentThreadID, ForkedFromID, AttachedToThreadID      *string
}
type codexSessionRecord struct {
	Scope                                                execOwnerScope
	ID, Root, Account, Executable, Model, ToolsDigest    string
	Thread, Rollout, HistoryDigest, LastTurn, CLIVersion string
	RuntimeIdentity                                      string
	Bytes                                                int64
	Turns                                                uint64
	Dirty                                                bool
	ResumeSettings                                       *codexResumeSettingsReceipt `json:",omitempty"`
}
type codexSessionStore struct {
	owner             *diskExecOwnership
	profile           *os.Root
	lock              *os.File
	profilePath, name string
	record            codexSessionRecord
}

func openCodexSessionStore(w *NativeWorkspace, c NativeCodexConfig, home, binary string) (*codexSessionStore, error) {
	if !validLaunchID(c.SessionID) {
		return nil, errors.New("canonical Codex session UUID required")
	}
	owner, ok := w.Terminals().ownership.(*diskExecOwnership)
	if !ok {
		return nil, errors.New("durable execution ownership required")
	}
	path := filepath.Join(home, providerroot.ConfigDir("codex"))
	profile, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defs, err := json.Marshal(codexDynamicTools())
	if err != nil {
		profile.Close()
		return nil, err
	}
	s := &codexSessionStore{owner: owner, profile: profile, profilePath: path, name: "native-codex-session-" + c.SessionID + ".json", record: codexSessionRecord{Scope: owner.scope, ID: c.SessionID, Root: w.Root(), Account: home, Executable: binary, Model: c.Model, ToolsDigest: codexDigest(defs)}}
	fail := func(e error) (*codexSessionStore, error) { return nil, errors.Join(e, s.Close()) }
	d, err := profile.Open(".")
	if err != nil {
		return fail(err)
	}
	var st unix.Stat_t
	var fs unix.Statfs_t
	err = errors.Join(unix.Fstat(int(d.Fd()), &st), unix.Fstatfs(int(d.Fd()), &fs), d.Close())
	if err != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 || fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC || fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
		return fail(errors.New("private local Codex profile required"))
	}
	if err = s.checkProfile(); err != nil {
		return fail(err)
	}
	// The owner record and native rollout must both reside on local
	// storage that supports the requested durability barriers.
	state, err := owner.root.Open(".")
	if err != nil {
		return fail(err)
	}
	err = errors.Join(unix.Fstatfs(int(state.Fd()), &fs), state.Close())
	if err != nil || fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC || fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
		return fail(errors.New("local Codex checkpoint storage required"))
	}
	s.lock, err = profile.OpenFile("aih-native-session.lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return fail(err)
	}
	if err = checkPrivateOwnerFile(s.lock); err != nil {
		return fail(err)
	}
	if err = unix.Flock(int(s.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fail(errors.New("another persistent Codex controller owns this profile"))
	}
	if c.ResumeSession {
		var r codexSessionRecord
		if err = owner.read(s.name, &r); err != nil {
			return fail(err)
		}
		x := s.record
		if r.Scope != x.Scope || r.ID != x.ID || r.Root != x.Root || r.Account != x.Account || r.Executable != x.Executable || r.Model != x.Model || r.ToolsDigest != x.ToolsDigest || r.Dirty || r.Turns == 0 || !validLaunchID(r.Thread) || !validLaunchID(r.LastTurn) || r.CLIVersion == "" || r.RuntimeIdentity == "" || r.Bytes <= 0 || !validTranscriptDigest(r.HistoryDigest) {
			return fail(errors.New("Codex session differs or prior turn unresolved"))
		}
		s.record = r
		if err = s.verify(); err != nil {
			return fail(err)
		}
		r.Dirty = true
		if err = s.save(r, false); err != nil {
			return fail(err)
		}
	} else {
		r := s.record
		r.Dirty = true
		if err = s.save(r, true); err != nil {
			return fail(err)
		}
	}
	return s, nil
}
func (s *codexSessionStore) checkProfile() error {
	a, err := s.profile.Stat(".")
	if err != nil {
		return err
	}
	b, err := os.Lstat(s.profilePath)
	if err != nil || !b.IsDir() || b.Mode().Perm()&0077 != 0 || !os.SameFile(a, b) {
		return errors.New("Codex profile identity changed")
	}
	return nil
}
func (s *codexSessionStore) save(r codexSessionRecord, initial bool) error {
	if err := s.checkProfile(); err != nil {
		return err
	}
	name := s.name
	if !initial {
		name = ".codex-session-" + uuid.NewString() + ".pending"
	}
	if err := s.owner.publish(name, r); err != nil {
		return err
	}
	if !initial {
		if err := s.owner.root.Rename(name, s.name); err != nil {
			return err
		}
		if err := s.owner.sync(); err != nil {
			return err
		}
	}
	s.record = r
	return nil
}
func (s *codexSessionStore) Close() error {
	var err error
	if s.lock != nil {
		err = s.lock.Close()
	}
	return errors.Join(err, s.profile.Close())
}
func (s *codexSessionStore) markDirty() error {
	if s.record.Dirty {
		return nil
	}
	r := s.record
	r.Dirty = true
	return s.save(r, false)
}
func (s *codexSessionStore) begin() error {
	if s.record.Dirty {
		return errors.New("Codex session already unresolved")
	}
	if s.record.Turns > 0 {
		if err := s.verify(); err != nil {
			return err
		}
	}
	return s.markDirty()
}
func (s *codexSessionStore) relativeRollout(path, thread string) (string, error) {
	if !filepath.IsAbs(path) || !validLaunchID(thread) {
		return "", errors.New("missing exact Codex rollout identity")
	}
	rel, err := filepath.Rel(s.profilePath, path)
	if err != nil || !strings.HasPrefix(rel, "sessions/") || !strings.HasSuffix(filepath.Base(rel), "-"+thread+".jsonl") || filepath.Clean(path) != path {
		return "", errors.New("Codex rollout outside active private sessions")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return "", errors.New("Codex rollout path not canonical")
	}
	return rel, nil
}

// The on-disk dynamic catalog is checked rather than passing unsupported
// dynamicTools to thread/resume. Both observed core naming conventions
// are accepted, but unknown namespaces or changed definitions are not.
func codexSavedToolsMatch(raw json.RawMessage) bool {
	var tools []map[string]json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		return false
	}
	defs := codexDynamicTools()
	if len(tools) != len(defs) {
		return false
	}
	expected := map[string]map[string]any{}
	for _, d := range defs {
		expected[d["name"].(string)] = d
	}
	for _, t := range tools {
		for k := range t {
			switch k {
			case "name", "description", "type", "namespace", "defer_loading", "deferLoading", "input_schema", "inputSchema":
			default:
				return false
			}
		}
		var name, description, kind string
		if json.Unmarshal(t["name"], &name) != nil || json.Unmarshal(t["description"], &description) != nil {
			return false
		}
		d, ok := expected[name]
		if !ok || description != d["description"] {
			return false
		}
		delete(expected, name)
		if v, ok := t["type"]; ok && (json.Unmarshal(v, &kind) != nil || kind != "function") {
			return false
		}
		if v, ok := t["namespace"]; ok && string(v) != "null" {
			return false
		}
		for _, k := range []string{"defer_loading", "deferLoading"} {
			if v, ok := t[k]; ok && string(v) != "false" {
				return false
			}
		}
		if len(t["input_schema"]) != 0 && len(t["inputSchema"]) != 0 {
			return false
		}
		schema := t["input_schema"]
		if len(schema) == 0 {
			schema = t["inputSchema"]
		}
		var got any
		if json.Unmarshal(schema, &got) != nil {
			return false
		}
		a, e := json.Marshal(got)
		b, e2 := json.Marshal(d["inputSchema"])
		if e != nil || e2 != nil || string(a) != string(b) {
			return false
		}
	}
	return len(expected) == 0
}
func (s *codexSessionStore) snapshot(r codexSessionRecord) (string, int64, error) {
	if err := s.checkProfile(); err != nil {
		return "", 0, err
	}
	rel, err := s.relativeRollout(r.Rollout, r.Thread)
	if err != nil {
		return "", 0, err
	}
	f, err := s.profile.OpenFile(rel, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	var st unix.Stat_t
	if err != nil || unix.Fstat(int(f.Fd()), &st) != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > codexHistoryLimit || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || info.Mode().Perm()&0022 != 0 {
		return "", 0, errors.New("unsafe or oversized Codex rollout")
	}
	if err = f.Chmod(0600); err != nil {
		return "", 0, err
	}
	last := []byte{0}
	if _, err = f.ReadAt(last, info.Size()-1); err != nil || last[0] != '\n' {
		return "", 0, errors.New("incomplete Codex rollout")
	}
	hash := sha256.New()
	scan := bufio.NewScanner(io.TeeReader(io.LimitReader(f, codexHistoryLimit+1), hash))
	scan.Buffer(make([]byte, 64*1024), 8*1024*1024)
	if !scan.Scan() {
		return "", 0, errors.New("Codex rollout header missing")
	}
	var header struct {
		Type    string
		Payload struct {
			ID, Cwd       string
			SessionID     string          `json:"session_id"`
			CLIVersion    string          `json:"cli_version"`
			ModelProvider string          `json:"model_provider"`
			DynamicTools  json.RawMessage `json:"dynamic_tools"`
		}
	}
	if json.Unmarshal(scan.Bytes(), &header) != nil || header.Type != "session_meta" || header.Payload.Cwd != r.Root || header.Payload.CLIVersion != r.CLIVersion || header.Payload.ModelProvider != "openai" || (!((header.Payload.ID == r.Thread || header.Payload.ID == "") && (header.Payload.SessionID == r.Thread || header.Payload.SessionID == "") && (header.Payload.ID != "" || header.Payload.SessionID != ""))) || !codexSavedToolsMatch(header.Payload.DynamicTools) {
		return "", 0, errors.New("Codex rollout metadata or saved tools differ")
	}
	lastTurn, lastType := "", ""
	for scan.Scan() {
		var row struct {
			Type    string
			Payload struct {
				Type   string
				TurnID string `json:"turn_id"`
				Error  json.RawMessage
			}
		}
		if json.Unmarshal(scan.Bytes(), &row) != nil || row.Type == "" {
			return "", 0, errors.New("invalid Codex rollout record")
		}
		if row.Type == "dynamic_tools_updated" || row.Type == "session_meta" {
			return "", 0, errors.New("Codex rollout catalog or session metadata changed")
		}
		if row.Type == "event_msg" {
			switch row.Payload.Type {
			case "task_started", "task_complete", "turn_aborted":
				lastType, lastTurn = row.Payload.Type, row.Payload.TurnID
				if lastType == "task_complete" && len(row.Payload.Error) > 0 && string(row.Payload.Error) != "null" {
					lastType = "failed"
				}
			}
		}
	}
	if err = scan.Err(); err != nil {
		return "", 0, err
	}
	if lastType != "task_complete" || lastTurn != r.LastTurn {
		return "", 0, errors.New("exact successful Codex turn not present in rollout")
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return "", 0, errors.New("Codex rollout changed during verification")
	}
	if err = f.Sync(); err != nil {
		return "", 0, err
	}
	current, err := s.profile.Lstat(rel)
	if err != nil || !os.SameFile(after, current) || after.Size() != current.Size() || !after.ModTime().Equal(current.ModTime()) {
		return "", 0, errors.New("Codex rollout identity changed")
	}
	// Sync every containing directory up to the profile root; the native
	// rollout may have created its date hierarchy during the first turn.
	for dir := filepath.Dir(rel); ; dir = filepath.Dir(dir) {
		d, err := s.profile.Open(dir)
		if err != nil {
			return "", 0, err
		}
		if err = errors.Join(d.Sync(), d.Close()); err != nil {
			return "", 0, err
		}
		if dir == "." {
			break
		}
	}
	if err = s.checkProfile(); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), after.Size(), nil
}
func (s *codexSessionStore) verify() error {
	digest, size, err := s.snapshot(s.record)
	if err != nil {
		return err
	}
	if digest != s.record.HistoryDigest || size != s.record.Bytes {
		return errors.New("Codex rollout differs from committed checkpoint")
	}
	return nil
}
func (s *codexSessionStore) matches(t codexThreadState) bool {
	return s.matchesIdentity(t) && string(t.Environments) == "[]"
}
func (s *codexSessionStore) matchesIdentity(t codexThreadState) bool {
	return validLaunchID(t.ID) && t.Cwd == s.record.Root && !t.Ephemeral && t.HistoryMode == "legacy" && t.ModelProvider == "openai" && t.CLIVersion != "" && t.ParentThreadID == nil && t.ForkedFromID == nil && t.AttachedToThreadID == nil
}
func (s *codexSessionStore) boot(t codexThreadState, runtime string) error {
	if runtime == "" || len(runtime) > 1024 || strings.ContainsAny(runtime, "\x00\r\n") {
		return errors.New("invalid Codex runtime identity")
	}
	if !s.matches(t) || t.Status.Type != "idle" {
		return errors.New("Codex persistent thread identity or idle state differs")
	}
	r := s.record
	if r.Turns > 0 {
		if t.ID != r.Thread || t.Path != r.Rollout || t.CLIVersion != r.CLIVersion || runtime != r.RuntimeIdentity {
			return errors.New("Codex resumed thread differs")
		}
		if err := s.verify(); err != nil {
			return err
		}
	} else {
		r.Thread = t.ID
		r.CLIVersion = t.CLIVersion
		r.RuntimeIdentity = runtime
		if t.Path != "" {
			r.Rollout = t.Path
		}
	}
	r.Dirty = false
	return s.save(r, false)
}
func (s *codexNativeSession) persistentThread(ctx context.Context, turn string) error {
	store := s.persistence
	r := store.record
	var state struct{ Thread codexThreadState }
	if err := s.request(ctx, "thread/read", map[string]any{"threadId": s.thread, "includeTurns": false}, &state); err != nil {
		return err
	}
	t := state.Thread
	if !store.matches(t) || t.ID != r.Thread || t.CLIVersion != r.CLIVersion || t.Status.Type != "idle" || (r.Rollout != "" && t.Path != r.Rollout) {
		return errors.New("Codex durable thread state differs")
	}
	var latest struct{ Data []codexTurnRef }
	if err := s.request(ctx, "thread/turns/list", map[string]any{"threadId": s.thread, "limit": 1, "sortDirection": "desc", "itemsView": "notLoaded"}, &latest); err != nil {
		return err
	}
	if len(latest.Data) != 1 || latest.Data[0].ID != turn || latest.Data[0].Status != "completed" {
		return errors.New("Codex last persisted turn not confirmed")
	}
	if turn == r.LastTurn {
		return store.verify()
	}
	if !r.Dirty || r.Turns == ^uint64(0) {
		return errors.New("Codex turn was not durably admitted")
	}
	r.Rollout = t.Path
	r.LastTurn = turn
	digest, size, err := store.snapshot(r)
	if err != nil {
		return err
	}
	r.HistoryDigest, r.Bytes = digest, size
	r.Turns++
	r.Dirty = false
	return store.save(r, false)
}

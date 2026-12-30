//go:build linux

package remoteworkspace

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"golang.org/x/sys/unix"
)

const claudeHistoryLimit = 64 * 1024 * 1024
const claudePersistencePolicy = "restricted-mcp-v1"

type claudeSessionRecord struct {
	Scope                                                          execOwnerScope
	ID, Root, Account, Executable, Helper, Model                   string
	Policy                                                         string
	RuntimeVersion, ResolvedModel, Transcript, Digest, LastMessage string
	Bytes                                                          int64
	Turns                                                          uint64
	Dirty                                                          bool
	// Appended optional fields leave legacy empty-effort JSON unchanged.
	Effort       string `json:"Effort,omitempty"`
	ConfigDigest string `json:"ConfigDigest,omitempty"`
}

// This nonsecret binding covers launch selection only, not credentials,
// endpoint rotation, binary bytes or a persisted authentication snapshot.
// Existing scope/path/transcript checks remain independent requirements.
func claudeLaunchConfigDigest(model, effort string) string {
	// Do not synthesize a digest for historical/default-effort sessions.
	if effort == "" {
		return ""
	}
	raw, _ := json.Marshal(struct {
		Schema, Model, Effort, Policy string
	}{"claude-launch-selection-v1", model, effort, claudePersistencePolicy})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

type claudeSessionStore struct {
	owner             *diskExecOwnership
	profile           *os.Root
	lock              *os.File
	profilePath, name string
	record            claudeSessionRecord
}

func openClaudeSessionStore(w *NativeWorkspace, c NativeClaudeConfig, home, binary, helper string) (*claudeSessionStore, error) {
	if !validLaunchID(c.SessionID) {
		return nil, errors.New("canonical Claude session UUID required")
	}
	owner, ok := w.Terminals().ownership.(*diskExecOwnership)
	if !ok {
		return nil, errors.New("durable execution owner required for Claude")
	}
	path := filepath.Join(home, providerroot.ConfigDir("claude"))
	profile, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	s := &claudeSessionStore{owner: owner, profile: profile, profilePath: path, name: "native-claude-session-" + c.SessionID + ".json", record: claudeSessionRecord{Scope: owner.scope, ID: c.SessionID, Root: w.Root(), Account: home, Executable: binary, Helper: helper, Model: c.Model, Policy: claudePersistencePolicy, Effort: c.Effort, ConfigDigest: claudeLaunchConfigDigest(c.Model, c.Effort)}}
	fail := func(e error) (*claudeSessionStore, error) { return nil, errors.Join(e, s.Close()) }
	if err = s.checkProfile(); err != nil {
		return fail(err)
	}
	for _, root := range []*os.Root{profile, owner.root} {
		d, err := root.Open(".")
		if err != nil {
			return fail(err)
		}
		var st unix.Stat_t
		var fs unix.Statfs_t
		err = errors.Join(unix.Fstat(int(d.Fd()), &st), unix.Fstatfs(int(d.Fd()), &fs), d.Close())
		if err != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 || fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC || fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
			return fail(errors.New("local private Claude state and profile required"))
		}
	}
	s.lock, err = profile.OpenFile("aih-native-session.lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return fail(err)
	}
	if err = checkPrivateOwnerFile(s.lock); err != nil {
		return fail(err)
	}
	if err = unix.Flock(int(s.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fail(errors.New("another persistent Claude controller owns this profile"))
	}
	if c.ResumeSession {
		var r claudeSessionRecord
		if err = owner.read(s.name, &r); err != nil {
			return fail(err)
		}
		x := s.record
		// Both empty preserves legacy sessions; an explicit selection requires
		// its exact digest. Never upgrade, downgrade or rewrite the old record.
		if r.Effort != x.Effort || r.ConfigDigest != x.ConfigDigest {
			return fail(errors.New("Claude launch selection binding differs or is unresolved"))
		}
		if r.Scope != x.Scope || r.ID != x.ID || r.Root != x.Root || r.Account != x.Account || r.Executable != x.Executable || r.Helper != x.Helper || r.Model != x.Model || r.Policy != x.Policy || r.Dirty || r.Turns == 0 || r.RuntimeVersion == "" || r.ResolvedModel == "" || r.Bytes <= 0 || !validTranscriptDigest(r.Digest) || !validCodexID(r.LastMessage) {
			return fail(errors.New("Claude session identity differs or prior turn unresolved"))
		}
		s.record = r
		if err = s.verify(); err != nil {
			return fail(err)
		}
	} else {
		// UUID must be new in the dedicated profile, not imported history.
		if _, found, err := s.findTranscript(); err != nil || found {
			return fail(errors.New("Claude session UUID already exists or absence unconfirmed"))
		}
		if err = s.save(s.record, true); err != nil {
			return fail(err)
		}
	}
	return s, nil
}
func (s *claudeSessionStore) checkProfile() error {
	a, err := s.profile.Stat(".")
	if err != nil {
		return err
	}
	b, err := os.Lstat(s.profilePath)
	if err != nil || !b.IsDir() || b.Mode().Perm()&0077 != 0 || !os.SameFile(a, b) {
		return errors.New("Claude profile identity changed")
	}
	return nil
}
func (s *claudeSessionStore) Close() error {
	var err error
	if s.lock != nil {
		err = s.lock.Close()
	}
	return errors.Join(err, s.profile.Close())
}
func (s *claudeSessionStore) save(r claudeSessionRecord, initial bool) error {
	if err := s.checkProfile(); err != nil {
		return err
	}
	name := s.name
	if !initial {
		name = ".claude-session-" + uuid.NewString() + ".pending"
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

// Look only for the exact UUID in the dedicated profile's project
// directories. Never search session content, other accounts, or titles.
// Fail closed on ambiguous paths or unbounded directory inventories.
func (s *claudeSessionStore) findTranscript() (string, bool, error) {
	if err := s.checkProfile(); err != nil {
		return "", false, err
	}
	f, err := s.profile.OpenFile("projects", os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	entries, err := f.ReadDir(4097)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", false, err
	}
	if len(entries) > 4096 {
		return "", false, errors.New("Claude project directory scan limit")
	}
	found := ""
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 {
			return "", false, errors.New("symlink in Claude projects directory")
		}
		if !e.IsDir() {
			continue
		}
		name := filepath.Join("projects", e.Name(), s.record.ID+".jsonl")
		info, err := s.profile.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		if !info.Mode().IsRegular() || found != "" {
			return "", false, errors.New("ambiguous Claude transcript identity")
		}
		full := filepath.Join(s.profilePath, name)
		real, err := filepath.EvalSymlinks(full)
		if err != nil || real != full {
			return "", false, errors.New("Claude transcript path not canonical")
		}
		found = name
	}
	return found, found != "", nil
}
func (s *claudeSessionStore) snapshot(name, lastMessage, version string, priorBytes int64, priorDigest, prompt string) (string, int64, error) {
	if err := s.checkProfile(); err != nil {
		return "", 0, err
	}
	found, ok, err := s.findTranscript()
	if err != nil || !ok || name != found {
		return "", 0, errors.New("exact Claude transcript not found")
	}
	f, err := s.profile.OpenFile(name, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	before, err := f.Stat()
	var st unix.Stat_t
	if err != nil || unix.Fstat(int(f.Fd()), &st) != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > claudeHistoryLimit || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || before.Mode().Perm()&0022 != 0 {
		return "", 0, errors.New("unsafe or oversized Claude transcript")
	}
	if err = f.Chmod(0600); err != nil {
		return "", 0, err
	}
	if priorBytes > 0 {
		if priorBytes >= before.Size() {
			return "", 0, errors.New("Claude transcript did not append a new turn")
		}
		h := sha256.New()
		if _, err = io.CopyN(h, f, priorBytes); err != nil || hex.EncodeToString(h.Sum(nil)) != priorDigest {
			return "", 0, errors.New("Claude committed transcript prefix changed")
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return "", 0, err
		}
	}
	last := []byte{0}
	if _, err = f.ReadAt(last, before.Size()-1); err != nil || last[0] != '\n' {
		return "", 0, errors.New("incomplete Claude transcript")
	}
	hash := sha256.New()
	scan := bufio.NewScanner(io.TeeReader(io.LimitReader(f, claudeHistoryLimit+1), hash))
	scan.Buffer(make([]byte, 64*1024), 8*1024*1024)
	var lastID, lastRole string
	var lastTool bool
	userSeen, newPromptSeen := false, false
	var position int64
	for scan.Scan() {
		start := position
		position += int64(len(scan.Bytes())) + 1
		if start < priorBytes && position > priorBytes {
			return "", 0, errors.New("Claude prior checkpoint is not a record boundary")
		}
		var r struct {
			Type, SessionID, Cwd, Version string
			IsSidechain                   bool
			Message                       struct {
				ID, Role string
				Content  json.RawMessage
			}
		}
		if json.Unmarshal(scan.Bytes(), &r) != nil || r.Type == "" {
			return "", 0, errors.New("invalid Claude transcript row")
		}
		if r.SessionID != "" && r.SessionID != s.record.ID {
			return "", 0, errors.New("Claude transcript session differs")
		}
		if r.Type != "user" && r.Type != "assistant" {
			continue
		}
		if r.IsSidechain || r.SessionID != s.record.ID || r.Cwd != s.record.Root || r.Version != version || r.Message.Role != r.Type {
			return "", 0, errors.New("Claude transcript conversation identity differs")
		}
		lastRole = r.Type
		if r.Type == "user" {
			userSeen = true
			if start >= priorBytes && prompt != "" && claudePromptMatches(r.Message.Content, prompt) {
				newPromptSeen = true
			}
			continue
		}
		if !validCodexID(r.Message.ID) {
			return "", 0, errors.New("Claude assistant message identity missing")
		}
		var content []struct{ Type string }
		if json.Unmarshal(r.Message.Content, &content) != nil {
			return "", 0, errors.New("Claude assistant content shape differs")
		}
		lastID = r.Message.ID
		lastTool = false
		for _, part := range content {
			if part.Type == "tool_use" {
				lastTool = true
			}
		}
	}
	if err = scan.Err(); err != nil {
		return "", 0, err
	}
	if position != before.Size() || !userSeen || (prompt != "" && !newPromptSeen) || lastRole != "assistant" || lastTool || lastID != lastMessage {
		return "", 0, errors.New("final Claude assistant message not confirmed in native transcript")
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", 0, errors.New("Claude transcript changed during verification")
	}
	if err = f.Sync(); err != nil {
		return "", 0, err
	}
	current, err := s.profile.Lstat(name)
	if err != nil || !os.SameFile(after, current) || after.Size() != current.Size() || !after.ModTime().Equal(current.ModTime()) {
		return "", 0, errors.New("Claude transcript path changed")
	}
	for dir := filepath.Dir(name); ; dir = filepath.Dir(dir) {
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
func (s *claudeSessionStore) verify() error {
	r := s.record
	if r.Turns == 0 {
		_, found, err := s.findTranscript()
		if err != nil || found {
			return errors.New("unexpected existing Claude transcript")
		}
		return nil
	}
	digest, size, err := s.snapshot(r.Transcript, r.LastMessage, r.RuntimeVersion, 0, "", "")
	if err != nil {
		return err
	}
	if digest != r.Digest || size != r.Bytes {
		return errors.New("Claude transcript differs from committed checkpoint")
	}
	return nil
}
func (s *claudeSessionStore) begin() error {
	if s.record.Dirty {
		return errors.New("Claude session already unresolved")
	}
	if err := s.verify(); err != nil {
		return err
	}
	r := s.record
	r.Dirty = true
	return s.save(r, false)
}
func (s *claudeSessionStore) settle(version, model, message, prompt string) error {
	r := s.record
	if !r.Dirty || !validCodexID(version) || !validCodexID(model) || !validCodexID(message) || message == r.LastMessage || r.Turns == ^uint64(0) {
		return errors.New("Claude completed turn identity unavailable")
	}
	if r.Turns > 0 && (version != r.RuntimeVersion || model != r.ResolvedModel) {
		return errors.New("Claude runtime or resolved model changed")
	}
	name, found, err := s.findTranscript()
	if err != nil || !found || (r.Transcript != "" && r.Transcript != name) {
		return errors.New("Claude transcript identity differs")
	}
	digest, size, err := s.snapshot(name, message, version, r.Bytes, r.Digest, prompt)
	if err != nil {
		return err
	}
	r.RuntimeVersion, r.ResolvedModel, r.LastMessage = version, model, message
	r.Transcript, r.Digest, r.Bytes = name, digest, size
	r.Turns++
	r.Dirty = false
	return s.save(r, false)
}

// CLI print input may be represented as a string or one text block.
// Do not treat a tool_result, old prompt, or synthetic metadata as
// proof that the current input actually entered the native history.
func claudePromptMatches(raw json.RawMessage, prompt string) bool {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text == prompt
	}
	var content []struct{ Type, Text string }
	if json.Unmarshal(raw, &content) != nil || len(content) != 1 {
		return false
	}
	return content[0].Type == "text" && content[0].Text == prompt
}

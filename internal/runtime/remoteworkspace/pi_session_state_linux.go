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
	"strings"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

const piSessionManifest = "session-state-v1.json"
const piTranscriptLimit = 64 * 1024 * 1024

type piSessionRecord struct {
	Scope                                          execOwnerScope
	ID, Root, Account, Executable, Provider, Model string
	File, Digest                                   string
	Bytes                                          int64
	Turns                                          uint64
	MessageCount                                   int
	Dirty                                          bool
}
type piSessionStore struct {
	root   *os.Root
	dir    string
	record piSessionRecord
}
type piIdleState struct {
	Model                     *struct{ ID, Provider string }
	IsStreaming, IsCompacting *bool
	PendingMessageCount       *int
	SessionID, SessionFile    string
	MessageCount              *int
}

func (s piIdleState) idle(provider, model string) bool {
	return s.Model != nil && s.Model.ID == model && s.Model.Provider == provider && s.IsStreaming != nil && !*s.IsStreaming && s.IsCompacting != nil && !*s.IsCompacting && s.PendingMessageCount != nil && *s.PendingMessageCount == 0
}

func openPiSessionStore(w *NativeWorkspace, cfg NativePiConfig, home, binary string) (*piSessionStore, error) {
	if !validLaunchID(cfg.SessionID) {
		return nil, errors.New("canonical Pi session UUID required")
	}
	owner, ok := w.Terminals().ownership.(*diskExecOwnership)
	if !ok {
		return nil, errors.New("durable native execution owner required for Pi sessions")
	}
	// The common execution state flock stays held through adapter Close.
	name := "native-pi-session-" + cfg.SessionID
	dir := filepath.Join(cfg.ExecStateDir, name)
	if !cfg.ResumeSession {
		if err := owner.root.Mkdir(name, 0700); err != nil {
			return nil, err
		}
		if err := owner.sync(); err != nil {
			return nil, err
		}
	}
	info, err := owner.root.Lstat(name)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("private Pi session directory unavailable")
	}
	root, err := owner.root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	s := &piSessionStore{root: root, dir: dir, record: piSessionRecord{Scope: owner.scope, ID: cfg.SessionID, Root: w.Root(), Account: home, Executable: binary, Provider: cfg.Provider, Model: cfg.Model}}
	fail := func(err error) (*piSessionStore, error) { return nil, errors.Join(err, root.Close()) }
	if err = s.identity(); err != nil {
		return fail(err)
	}
	d, err := root.Open(".")
	if err != nil {
		return fail(err)
	}
	var st unix.Stat_t
	var fs unix.Statfs_t
	err = errors.Join(unix.Fstat(int(d.Fd()), &st), unix.Fstatfs(int(d.Fd()), &fs), d.Close())
	if err != nil || st.Uid != uint32(os.Geteuid()) || fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC || fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
		return fail(errors.New("local private Pi session storage required"))
	}
	if cfg.ResumeSession {
		f, err := root.OpenFile(piSessionManifest, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return fail(err)
		}
		if err = checkPrivateOwnerFile(f); err != nil {
			f.Close()
			return fail(err)
		}
		raw, err := io.ReadAll(io.LimitReader(f, 64*1024+1))
		err = errors.Join(err, f.Close())
		var r piSessionRecord
		if err != nil || len(raw) > 64*1024 || strictClaudeJSON(raw, &r) != nil {
			return fail(errors.New("invalid Pi session record"))
		}
		expected := s.record
		if r.Scope != expected.Scope || r.ID != expected.ID || r.Root != expected.Root || r.Account != expected.Account || r.Executable != expected.Executable || r.Provider != expected.Provider || r.Model != expected.Model || r.Dirty {
			return fail(errors.New("Pi session identity differs or prior turn unresolved; preserve history for explicit operator review"))
		}
		if r.Turns == 0 || r.File == "" || r.Bytes <= 0 || !validTranscriptDigest(r.Digest) || r.MessageCount <= 0 {
			return fail(errors.New("no completed persistent Pi turn to resume"))
		}
		s.record = r
		if err = s.verify(); err != nil {
			return fail(err)
		}
		// Persist the startup intent before invoking Pi. It may rewrite
		// its native history while opening; an interrupted startup is dirty.
		r.Dirty = true
		if err = s.write(r, false); err != nil {
			return fail(err)
		}
	} else {
		r := s.record
		r.Dirty = true
		if err = s.write(r, true); err != nil {
			return fail(err)
		}
	}
	return s, nil
}
func validTranscriptDigest(v string) bool {
	if len(v) != 64 || strings.ToLower(v) != v {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}
func (s *piSessionStore) identity() error {
	a, err := s.root.Stat(".")
	if err != nil {
		return err
	}
	b, err := os.Lstat(s.dir)
	if err != nil || !b.IsDir() || b.Mode().Perm()&0077 != 0 || !os.SameFile(a, b) {
		return errors.New("Pi session directory identity changed")
	}
	return nil
}
func (s *piSessionStore) sync() error {
	d, err := s.root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
func (s *piSessionStore) write(r piSessionRecord, initial bool) error {
	if err := s.identity(); err != nil {
		return err
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > 64*1024 {
		return errors.New("Pi session record too large")
	}
	name := piSessionManifest
	if !initial {
		name = ".pi-session-" + uuid.NewString() + ".pending"
	}
	f, err := s.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	n, err := f.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if !initial {
		if err = s.identity(); err != nil {
			return err
		}
		if err = s.root.Rename(name, piSessionManifest); err != nil {
			return err
		}
	}
	if err = errors.Join(s.sync(), s.identity()); err != nil {
		return err
	}
	s.record = r
	return nil
}
func (s *piSessionStore) validFile(name string) bool {
	return name == filepath.Base(name) && len(name) <= 255 && strings.HasSuffix(name, "_"+s.record.ID+".jsonl") && !strings.ContainsAny(name, "/\\\x00\r\n")
}

// Check the actual Pi JSONL, including its session header and complete
// record boundaries, without logging any conversation text.
func (s *piSessionStore) snapshot(name string) (string, int64, error) {
	if !s.validFile(name) {
		return "", 0, errors.New("invalid Pi transcript basename")
	}
	if err := s.identity(); err != nil {
		return "", 0, err
	}
	f, err := s.root.OpenFile(name, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	before, err := f.Stat()
	var st unix.Stat_t
	if err != nil || unix.Fstat(int(f.Fd()), &st) != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > piTranscriptLimit || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
		return "", 0, errors.New("unsafe or oversized Pi transcript")
	}
	// Pi creates a brand-new transcript under the process umask inside our 0700
	// session directory; Ubuntu/Debian user-private-group umask 0002 sets 0020
	// with Gid == egid before we harden the file to 0600 below. World-writable,
	// foreign-group-writable, or already-committed non-private files are rejected.
	perm := before.Mode().Perm()
	unsafeMode := perm&0002 != 0 || (perm&0020 != 0 && (s.record.Turns > 0 || st.Gid != uint32(os.Getegid())))
	if unsafeMode || (s.record.Turns > 0 && perm&0077 != 0) {
		return "", 0, errors.New("unsafe or oversized Pi transcript")
	}
	// Pi uses the process umask on initial creation. Its containing
	// directory is private; also make the transcript itself private.
	if err = f.Chmod(0600); err != nil {
		return "", 0, err
	}
	last := make([]byte, 1)
	if _, err = f.ReadAt(last, before.Size()-1); err != nil || last[0] != '\n' {
		return "", 0, errors.New("incomplete Pi transcript")
	}
	hash := sha256.New()
	scan := bufio.NewScanner(io.TeeReader(io.LimitReader(f, piTranscriptLimit+1), hash))
	scan.Buffer(make([]byte, 64*1024), 8*1024*1024)
	if !scan.Scan() {
		return "", 0, errors.New("missing Pi session header")
	}
	var header struct {
		Type, ID, Cwd, ParentSession string
		Version                      int
	}
	if json.Unmarshal(scan.Bytes(), &header) != nil || header.Type != "session" || header.Version != 3 || header.ID != s.record.ID || header.Cwd != s.record.Root || header.ParentSession != "" {
		return "", 0, errors.New("Pi transcript header differs")
	}
	for scan.Scan() {
		if !json.Valid(scan.Bytes()) {
			return "", 0, errors.New("invalid Pi transcript entry")
		}
	}
	if err = scan.Err(); err != nil {
		return "", 0, err
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", 0, errors.New("Pi transcript changed while checking")
	}
	if err = f.Sync(); err != nil {
		return "", 0, err
	}
	current, err := s.root.Lstat(name)
	if err != nil || !os.SameFile(after, current) || after.Size() != current.Size() || !after.ModTime().Equal(current.ModTime()) {
		return "", 0, errors.New("Pi transcript path changed")
	}
	if err = s.sync(); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), after.Size(), nil
}
func (s *piSessionStore) verify() error {
	r := s.record
	if r.Turns == 0 {
		if r.File == "" {
			return nil
		}
		if _, err := s.root.Lstat(r.File); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("unexpected transcript before first completed turn")
	}
	digest, size, err := s.snapshot(r.File)
	if err != nil {
		return err
	}
	if digest != r.Digest || size != r.Bytes {
		return errors.New("Pi transcript differs from committed checkpoint")
	}
	return nil
}
func (s *piSessionStore) begin() error {
	if s.record.Dirty {
		return errors.New("Pi session already unresolved")
	}
	if err := s.verify(); err != nil {
		return err
	}
	r := s.record
	r.Dirty = true
	return s.write(r, false)
}
func (s *piSessionStore) settle(state piIdleState, turn bool) error {
	r := s.record
	if !r.Dirty || !state.idle(r.Provider, r.Model) || state.SessionID != r.ID || state.MessageCount == nil || *state.MessageCount < 0 || !filepath.IsAbs(state.SessionFile) || filepath.Dir(state.SessionFile) != s.dir {
		return errors.New("Pi idle session identity not confirmed")
	}
	name := filepath.Base(state.SessionFile)
	if !s.validFile(name) || (r.File != "" && r.File != name) {
		return errors.New("Pi session file changed")
	}
	r.File = name
	if turn || r.Turns > 0 {
		digest, size, err := s.snapshot(name)
		if err != nil {
			return err
		}
		// A resumed session must not rewrite the committed conversation
		// during boot. A completed turn may legitimately append/compact.
		if !turn && (digest != r.Digest || size != r.Bytes || *state.MessageCount != r.MessageCount) {
			return errors.New("Pi startup modified committed history; preserve for review")
		}
		r.Digest, r.Bytes = digest, size
		if turn {
			if r.Turns == ^uint64(0) || *state.MessageCount == 0 {
				return errors.New("invalid completed Pi turn")
			}
			r.Turns++
			r.MessageCount = *state.MessageCount
		}
	} else {
		if _, err := s.root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return errors.New("unexpected Pi startup transcript")
		}
	}
	// Checkpoint publication is the only transition back to clean.
	r.Dirty = false
	return s.write(r, false)
}
func (s *piSessionStore) args() []string {
	if s.record.Turns > 0 {
		return []string{"--session-dir", s.dir, "--session", filepath.Join(s.dir, s.record.File)}
	}
	return []string{"--session-dir", s.dir, "--session-id", s.record.ID}
}

// A shutdown without direct-child termination confirmation cannot leave
// a clean resumable checkpoint. Preserve the transcript and its digest.
func (s *piSessionStore) markUnresolved() error {
	if s.record.Dirty {
		return nil
	}
	r := s.record
	r.Dirty = true
	return s.write(r, false)
}

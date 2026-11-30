//go:build linux

package remoteworkspace

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	"golang.org/x/sys/unix"
)

const ptyCheckpointFile = "pty-checkpoint-v1.json"
const ptyCheckpointLock = "pty-checkpoint.lock"
const ptyCheckpointLimit = 64 * 1024

// PTYCheckpointStore is an explicit standalone Linux controller state
// directory, not an existing native harness ownership directory. Hold
// its exclusive lock until the attachment has detached. This coordinates
// cooperating controllers sharing this directory, not arbitrary management
// clients or malicious same-UID processes.
type PTYCheckpointStore struct {
	root           *os.Root
	dir            string
	lock           *os.File
	mu             sync.Mutex
	current        *PTYCheckpoint
	closed, failed bool
}

func OpenPTYCheckpointStore(dir string) (*PTYCheckpointStore, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, errors.New("absolute private local PTY checkpoint directory required")
	}
	if err := journal.ValidatePrivateDirectory(dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	s := &PTYCheckpointStore{root: root, dir: dir}
	fail := func(e error) (*PTYCheckpointStore, error) { return nil, errors.Join(e, s.Close()) }
	d, err := root.Open(".")
	if err != nil {
		return fail(err)
	}
	var st unix.Stat_t
	var fs unix.Statfs_t
	err = errors.Join(unix.Fstat(int(d.Fd()), &st), unix.Fstatfs(int(d.Fd()), &fs), d.Close())
	if err != nil {
		return fail(err)
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 || fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC || fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
		return fail(errors.New("local private non-network checkpoint directory required"))
	}
	if err = s.identity(); err != nil {
		return fail(err)
	}
	s.lock, err = root.OpenFile(ptyCheckpointLock, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return fail(err)
	}
	if err = checkPrivateOwnerFile(s.lock); err != nil {
		return fail(err)
	}
	if err = unix.Flock(int(s.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fail(errors.New("another controller owns PTY checkpoint"))
	}
	// Bind only this dedicated state. Never adopt a native harness's
	// ownership directory whose recovery path may terminate the PTY.
	if _, err = root.Lstat("native-exec.lock"); !errors.Is(err, os.ErrNotExist) {
		return fail(errors.New("standalone PTY state must not share native execution ownership directory"))
	}
	if err = errors.Join(s.lock.Sync(), s.sync()); err != nil {
		return fail(err)
	}
	f, err := root.OpenFile(ptyCheckpointFile, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return fail(err)
	}
	if err = checkPrivateOwnerFile(f); err != nil {
		f.Close()
		return fail(err)
	}
	raw, err := io.ReadAll(io.LimitReader(f, ptyCheckpointLimit+1))
	err = errors.Join(err, f.Close())
	if err != nil {
		return fail(err)
	}
	var c PTYCheckpoint
	if len(raw) > ptyCheckpointLimit || strictClaudeJSON(raw, &c) != nil || !validPTYCheckpoint(c) {
		return fail(errors.New("invalid PTY checkpoint; preserve for operator"))
	}
	s.current = &c
	return s, nil
}
func (s *PTYCheckpointStore) identity() error {
	a, err := s.root.Stat(".")
	if err != nil {
		return err
	}
	b, err := os.Lstat(s.dir)
	if err != nil || !b.IsDir() || !os.SameFile(a, b) {
		return errors.New("PTY checkpoint directory identity changed")
	}
	return journal.ValidatePrivateDirectory(s.dir)
}
func (s *PTYCheckpointStore) sync() error {
	d, err := s.root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
func (s *PTYCheckpointStore) Load() (PTYCheckpoint, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.failed {
		return PTYCheckpoint{}, false, errors.New("PTY checkpoint store unavailable")
	}
	if s.current == nil {
		return PTYCheckpoint{}, false, nil
	}
	return *s.current, true, nil
}
func (s *PTYCheckpointStore) Save(c PTYCheckpoint) (retErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.failed || !validPTYCheckpoint(c) {
		return errors.New("invalid or unavailable PTY checkpoint store")
	}
	if old := s.current; old != nil {
		if c.Workspace != old.Workspace || c.ID != old.ID || c.Journal != old.Journal || c.RootIdentity != old.RootIdentity || c.Offset < old.Offset || c.Sequence < old.Sequence || c.Sequence-old.Sequence > 1 {
			return errors.New("PTY checkpoint identity or cursor regression")
		}
		if c.Sequence == old.Sequence && (c.InputSHA256 != old.InputSHA256 || (old.PendingInputSHA256 != "" && c.PendingInputSHA256 != old.PendingInputSHA256)) {
			return errors.New("PTY checkpoint input transition differs")
		}
		if c.Sequence != old.Sequence && (old.PendingInputSHA256 == "" || c.InputSHA256 != old.PendingInputSHA256 || c.PendingInputSHA256 != "") {
			return errors.New("PTY checkpoint lacks exact pending input proof")
		}
	} else if c.Sequence != 0 || c.Offset != 0 || c.PendingInputSHA256 != "" {
		return errors.New("initial checkpoint must describe a pristine terminal")
	}
	// Any write failure makes this store unusable for further dispatch.
	defer func() {
		if retErr != nil {
			s.failed = true
		}
	}()
	if err := s.identity(); err != nil {
		return err
	}
	raw, err := json.Marshal(c)
	if err != nil || len(raw) > ptyCheckpointLimit {
		return errors.New("PTY checkpoint exceeds limit")
	}
	name := ptyCheckpointFile
	if s.current != nil {
		name = ".pty-checkpoint-" + uuid.NewString() + ".pending"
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
	if s.current != nil {
		// Keep the old checkpoint until the replacement has been synced.
		old, err := s.root.OpenFile(ptyCheckpointFile, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		if err = errors.Join(checkPrivateOwnerFile(old), old.Close()); err != nil {
			return err
		}
		if err = s.identity(); err != nil {
			return err
		}
		if err = s.root.Rename(name, ptyCheckpointFile); err != nil {
			return err
		}
	}
	if err = errors.Join(s.sync(), s.identity()); err != nil {
		return err
	}
	s.current = &c
	return nil
}
func (s *PTYCheckpointStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var err error
	if s.lock != nil {
		err = s.lock.Close()
	}
	return errors.Join(err, s.root.Close())
}

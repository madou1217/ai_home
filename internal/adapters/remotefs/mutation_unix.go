//go:build darwin || linux

package remotefs

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// Mutator is an opt-in authority-local write plane. It has no transport or
// writable FUSE registration. Its private journal must be outside the root.
// It serializes its own mutations, not independent Mac processes.
type Mutator struct {
	mu               sync.Mutex
	root             *os.Root
	rootInfo         os.FileInfo
	mountGuard       writeMountGuard
	statePath        string
	stateInfo        os.FileInfo
	lease            *authorityLease
	binding          string
	dbInfo           os.FileInfo
	quarantine       *os.Root
	quarantineInfo   os.FileInfo
	log              *journal.Journal
	poisoned         bool
	recoveryRequired bool
	// afterApplyForTest is an unexported crash-injection seam. It is nil in
	// production and is only set by package tests to stop before journal Finish.
	afterApplyForTest func()
	writers           map[string]*writeDescriptor
}

func NewMutator(ctx context.Context, rootPath, stateDir, workspaceID string) (*Mutator, error) {
	return newMutator(ctx, rootPath, stateDir, workspaceID, nil)
}
func newMutator(ctx context.Context, rootPath, stateDir, workspaceID string, review *bindingReview) (*Mutator, error) {
	rootPath, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		return nil, err
	}
	rootPath, err = filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(stateDir) {
		return nil, fs.ErrInvalid
	}
	// Require a pre-created private state directory; resolve aliases before
	// opening the database, and never store a journal in the exported tree.
	info, err := os.Lstat(stateDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fs.ErrPermission
	}
	stateDir, err = filepath.EvalSymlinks(stateDir)
	if err != nil {
		return nil, err
	}
	stateInfo, err := os.Lstat(stateDir)
	if err != nil || !stateInfo.IsDir() || !os.SameFile(info, stateInfo) || stateInfo.Mode().Perm()&0077 != 0 {
		return nil, fs.ErrPermission
	}
	rel, err := filepath.Rel(rootPath, stateDir)
	if err != nil {
		return nil, err
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))) {
		return nil, fs.ErrPermission
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	// APFS commonly uses case-insensitive names. Lexical Rel alone is
	// insufficient: an alternate spelling of the root can hide an ancestor.
	for ancestor := stateDir; ; ancestor = filepath.Dir(ancestor) {
		ancestorInfo, statErr := os.Stat(ancestor)
		if statErr != nil {
			root.Close()
			return nil, statErr
		}
		if os.SameFile(rootInfo, ancestorInfo) {
			root.Close()
			return nil, fs.ErrPermission
		}
		if filepath.Dir(ancestor) == ancestor {
			break
		}
	}
	rstat, rok := rootInfo.Sys().(*syscall.Stat_t)
	sstat, sok := stateInfo.Sys().(*syscall.Stat_t)
	if !rok || !sok || rstat.Dev != sstat.Dev {
		root.Close()
		return nil, errors.New("journal and retained namespace must share the authority volume")
	}
	mountGuard, err := newWriteMountGuard(rootPath, stateDir)
	if err != nil {
		root.Close()
		return nil, err
	}
	identity := fileIdentity(rootInfo)
	if identity == "" {
		root.Close()
		return nil, fs.ErrInvalid
	}
	lease, err := acquireAuthorityLease(root, rootInfo)
	if err != nil {
		root.Close()
		return nil, err
	}
	binding, err := readRootBinding(lease.root)
	if err != nil {
		lease.Close()
		root.Close()
		return nil, err
	}
	dbPath := filepath.Join(stateDir, "operations.sqlite3")
	if err = reviewAuthorityBinding(ctx, review, identity, fileIdentity(stateInfo), workspaceID, binding, stateDir, unixBindingIdentity); err != nil {
		lease.Close()
		root.Close()
		return nil, err
	}
	log, err := journal.Open(ctx, stateDir, workspaceID, identity)
	if err != nil {
		lease.Close()
		root.Close()
		return nil, err
	}
	q, qInfo, err := openQuarantine(stateDir)
	if err != nil {
		log.Close()
		lease.Close()
		root.Close()
		return nil, err
	}
	m := &Mutator{root: root, rootInfo: rootInfo, mountGuard: mountGuard, statePath: stateDir, stateInfo: stateInfo, lease: lease, quarantine: q, quarantineInfo: qInfo, log: log, writers: make(map[string]*writeDescriptor)}
	dbInfo, err := os.Lstat(dbPath)
	if err != nil || !dbInfo.Mode().IsRegular() || fileIdentity(dbInfo) == "" {
		_ = m.Close()
		return nil, errors.New("authority journal identity unavailable")
	}
	m.dbInfo = dbInfo
	m.binding = authorityBinding(identity, fileIdentity(stateInfo), workspaceID, log.Instance(), fileIdentity(dbInfo), fileIdentity(qInfo))
	if binding != "" && binding != m.binding {
		_ = m.Close()
		return nil, ErrAuthorityBinding
	}
	if review != nil {
		if err = log.RecordBindingAdoption(ctx, review.digest, review.note, m.binding); err != nil {
			_ = m.Close()
			return nil, err
		}
	}
	// Persist the state directory before publishing the root marker. No
	// mutation may be admitted until the marker and directory are durable.
	if err = syncBindingState(stateDir, dbPath); err != nil {
		_ = m.Close()
		return nil, err
	}
	if binding == "" {
		if err = installRootBinding(lease.root, m.binding); err != nil {
			_ = m.Close()
			return nil, errors.Join(ErrAuthorityBinding, err)
		}
	} else if err = lease.root.Sync(); err != nil {
		_ = m.Close()
		return nil, errors.Join(ErrAuthorityBinding, err)
	}
	if !m.rootValid() || !m.quarantineValid() {
		_ = m.Close()
		return nil, stale()
	}
	m.recoveryRequired, err = m.log.HasWriterGuards(ctx)
	if err != nil {
		_ = m.Close()
		return nil, err
	}
	return m, nil
}
func (m *Mutator) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root == nil {
		return nil
	}
	err := m.closeAllWritersLocked()
	m.writers = nil
	err = errors.Join(err, m.root.Close(), m.quarantine.Close(), m.log.Close(), m.lease.Close())
	m.root = nil
	return err
}
func (m *Mutator) rootValid() bool {
	if m.root == nil || !m.mountGuard.valid() {
		return false
	}
	info, err := os.Lstat(m.root.Name())
	if err != nil || !info.IsDir() || !os.SameFile(info, m.rootInfo) {
		return false
	}
	state, err := os.Lstat(m.statePath)
	if err != nil || !state.IsDir() || state.Mode().Perm()&0077 != 0 || !os.SameFile(state, m.stateInfo) || !m.lease.valid() {
		return false
	}
	db, err := os.Lstat(filepath.Join(m.statePath, "operations.sqlite3"))
	if err != nil || !db.Mode().IsRegular() || db.Mode().Perm()&0077 != 0 || !os.SameFile(db, m.dbInfo) {
		return false
	}
	current, err := readRootBinding(m.lease.root)
	return err == nil && current == m.binding && m.quarantineValid()
}
func rejectionCode(err error) string {
	var protocol *p.ProtocolError
	if errors.As(err, &protocol) {
		return protocol.Code
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return p.CodePathNotFound
	case errors.Is(err, fs.ErrExist):
		return p.CodeVersionConflict
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.ELOOP):
		return p.CodePermissionDenied
	case errors.Is(err, syscall.ENOTDIR):
		return p.CodeNotADirectory
	default:
		return p.CodeInternal
	}
}

func (m *Mutator) apply(ctx context.Context, r p.MutationRequest) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	ambiguous := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	if ctx.Err() != nil {
		return reject(p.CodeRequestTimeout)
	}
	if !m.rootValid() {
		return reject(p.CodeStaleHandle)
	}
	parent, err := m.root.OpenRoot(path.Dir(r.Path))
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer parent.Close()
	info, err := parent.Stat(".")
	if err != nil {
		return reject(rejectionCode(err))
	}
	if fileIdentity(info) != r.ParentIdentity {
		return reject(p.CodeStaleHandle)
	}
	// Before and after barriers, detect a parent moved/replaced by a local
	// process. No path-based protocol can exclude all same-user local races.
	parentStillCurrent := func() bool {
		now, err := m.root.Stat(path.Dir(r.Path))
		return m.rootValid() && err == nil && os.SameFile(info, now)
	}
	if !parentStillCurrent() {
		return reject(p.CodeStaleHandle)
	}
	name := path.Base(r.Path)
	if r.Operation == p.MutationSymlink {
		return m.createSymlink(ctx, r, parent, name, parentStillCurrent)
	}
	if r.Operation == p.MutationRename || r.Operation == p.MutationUnlink || r.Operation == p.MutationRmdir {
		return m.namespace(ctx, r, parent, name, parentStillCurrent)
	}
	if r.Operation == p.MutationCreate || r.Operation == p.MutationMkdir {
		if r.CreatePermissionMode != "" {
			return reject(p.CodeUnsupportedOperation)
		}
		return m.create(r, parent, name, parentStillCurrent)
	}
	if r.Operation == p.MutationTimes {
		return m.changeTimes(ctx, r, parent, name, parentStillCurrent)
	}
	if r.Operation == p.MutationChmod {
		return m.chmod(r, parent, name, parentStillCurrent)
	}
	if r.Operation == p.MutationPrivateACL {
		return reject(p.CodeUnsupportedOperation)
	}
	before, err := parent.Lstat(name)
	if err != nil {
		return reject(rejectionCode(err))
	}
	if !before.Mode().IsRegular() {
		return reject(p.CodeNotAFile)
	}
	if mountMetadata(before) != *r.Expected {
		return reject(p.CodeVersionConflict)
	}
	// Reject hardlinks on the initial write plane: an alias outside the
	// enrolled tree could otherwise receive the same byte changes.
	stat, ok := before.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return reject(p.CodePermissionDenied)
	}
	f, err := parent.OpenFile(name, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return reject(rejectionCode(err))
	}
	actualStat, ok := actual.Sys().(*syscall.Stat_t)
	if !actual.Mode().IsRegular() || !os.SameFile(before, actual) || mountMetadata(actual) != *r.Expected || !ok || actualStat.Nlink != 1 || !parentStillCurrent() {
		return reject(p.CodeVersionConflict)
	}
	out := result(r, journal.Committed, "")
	switch r.Operation {
	case p.MutationWrite:
		n, err := f.WriteAt(r.Data, r.Offset)
		if err != nil || n != len(r.Data) {
			return ambiguous()
		}
		out.Written = n
	case p.MutationTruncate:
		if err = f.Truncate(r.Size); err != nil {
			return ambiguous()
		}
	case p.MutationFsync:
	}
	if err = f.Sync(); err != nil {
		return ambiguous()
	}
	after, err := f.Stat()
	if err != nil {
		return ambiguous()
	}
	current, err := parent.Lstat(name)
	if err != nil || !os.SameFile(after, current) || !parentStillCurrent() {
		return ambiguous()
	}
	if r.Operation == p.MutationTruncate && after.Size() != r.Size {
		return ambiguous()
	}
	if r.Operation == p.MutationWrite {
		buf := make([]byte, len(r.Data))
		n, err := f.ReadAt(buf, r.Offset)
		if (err != nil && !errors.Is(err, io.EOF)) || n != len(buf) || sha256.Sum256(buf) != sha256.Sum256(r.Data) {
			return ambiguous()
		}
	}
	md := mountAttributes(after)
	out.Metadata = &md
	if err = f.Close(); err != nil {
		return ambiguous()
	}
	return out
}
func (m *Mutator) create(r p.MutationRequest, parent *os.Root, name string, parentStillCurrent func() bool) p.MutationResult {
	ambiguous := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	var f *os.File
	var err error
	if r.Operation == p.MutationMkdir {
		err = parent.Mkdir(name, os.FileMode(r.Mode))
		if errors.Is(err, fs.ErrExist) {
			return reject(p.CodeVersionConflict)
		}
		if err != nil {
			return ambiguous()
		}
		f, err = parent.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_DIRECTORY, 0)
		if err != nil {
			return ambiguous()
		}
	} else {
		f, err = parent.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, os.FileMode(r.Mode))
		if errors.Is(err, fs.ErrExist) {
			return reject(p.CodeVersionConflict)
		}
		if err != nil {
			return ambiguous()
		}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ambiguous()
	}
	if (r.Operation == p.MutationMkdir && !info.IsDir()) || (r.Operation == p.MutationCreate && !info.Mode().IsRegular()) {
		return ambiguous()
	}
	if err = f.Sync(); err != nil {
		return ambiguous()
	}
	dir, err := parent.Open(".")
	if err != nil {
		return ambiguous()
	}
	err = errors.Join(dir.Sync(), dir.Close())
	if err != nil {
		return ambiguous()
	}
	current, err := parent.Lstat(name)
	if err != nil || !os.SameFile(info, current) || !parentStillCurrent() {
		return ambiguous()
	}
	if err = f.Close(); err != nil {
		return ambiguous()
	}
	md := mountAttributes(current)
	out := result(r, journal.Committed, "")
	out.Metadata = &md
	return out
}

// ValidateAuthority checks the pinned mutation root against the separately
// negotiated read authority. This does not reopen an unresolved write gate.
func (m *Mutator) ValidateAuthority(identity string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if identity == "" || !m.rootValid() || !m.quarantineValid() || fileIdentity(m.rootInfo) != identity {
		return stale()
	}
	return nil
}

// ResetSession invalidates all remote write descriptors at a transport
// boundary without releasing the authority lease or losing journal state.
func (m *Mutator) ResetSession() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root == nil {
		return fs.ErrClosed
	}
	err := m.closeAllWritersLocked()
	m.writers = make(map[string]*writeDescriptor)
	if err != nil {
		m.poisoned = true
	}
	return err
}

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
	"syscall"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type writeDescriptor struct {
	file           *os.File
	path           string
	parentIdentity string
	scope          string
	expected       p.MountMetadata
	failed         bool
	appendMode     bool
}

// OpenWritableWithScope opens a writable descriptor bound to an explicit
// authenticated caller scope (for example, a mount lease ID).
func (m *Mutator) OpenWritableWithScope(ctx context.Context, r p.MountWriteOpenRequest, scope string) (p.MountOpenResult, error) {
	return m.OpenWritable(WithWriteScope(ctx, scope), r)
}

func (m *Mutator) OpenWritable(ctx context.Context, r p.MountWriteOpenRequest) (p.MountOpenResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out p.MountOpenResult
	r.Expected = r.Expected.Version()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if !m.rootValid() {
		return out, stale()
	}
	if m.poisoned || m.recoveryRequired {
		return out, journal.ErrUnresolved
	}
	pending, err := m.log.Pending(ctx)
	if err != nil {
		return out, err
	}
	if len(pending) > 0 {
		return out, journal.ErrUnresolved
	}
	if len(m.writers) >= maxMountHandles {
		return out, p.NewProtocolError(p.CodeMountLimit, "too many write descriptors")
	}
	if !validPath(r.Path) || r.Path == "." || r.ParentIdentity == "" || r.Identity == "" || r.Expected.Identity != r.Identity || r.Expected.Kind != "file" {
		return out, fs.ErrInvalid
	}
	parent, err := m.root.OpenRoot(path.Dir(r.Path))
	if err != nil {
		return out, err
	}
	defer parent.Close()
	info, err := parent.Stat(".")
	if err != nil {
		return out, err
	}
	if fileIdentity(info) != r.ParentIdentity {
		return out, stale()
	}
	before, err := parent.Lstat(path.Base(r.Path))
	if err != nil {
		return out, err
	}
	if !before.Mode().IsRegular() || mountMetadata(before) != r.Expected {
		return out, p.NewProtocolError(p.CodeVersionConflict, "open version changed")
	}
	flags := os.O_RDWR | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if r.Append {
		flags |= os.O_APPEND
	}
	f, err := parent.OpenFile(path.Base(r.Path), flags, 0)
	if err != nil {
		return out, err
	}
	scope := WriteScope(ctx)
	if scope == "" {
		scope = "local"
	}
	w := &writeDescriptor{file: f, path: r.Path, parentIdentity: r.ParentIdentity, scope: scope, expected: r.Expected, appendMode: r.Append}
	if _, err = m.checkWriter(w); err != nil {
		f.Close()
		return out, err
	}
	id := uuid.NewString()
	if err = m.registerWriterGuard(ctx, id, r); err != nil {
		return out, errors.Join(err, w.file.Close())
	}
	m.writers[id] = w
	return p.MountOpenResult{Handle: id, Metadata: mountAttributes(before)}, nil
}
func (m *Mutator) checkWriter(w *writeDescriptor) (os.FileInfo, error) {
	if w == nil || w.failed || !m.rootValid() {
		return nil, stale()
	}
	parent, err := m.root.OpenRoot(path.Dir(w.path))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	info, err := parent.Stat(".")
	if err != nil {
		return nil, err
	}
	if fileIdentity(info) != w.parentIdentity {
		return nil, stale()
	}
	actual, err := w.file.Stat()
	if err != nil {
		return nil, err
	}
	current, err := parent.Lstat(path.Base(w.path))
	if err != nil {
		return nil, err
	}
	stat, ok := actual.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 || !actual.Mode().IsRegular() || !os.SameFile(actual, current) || mountMetadata(actual) != mountMetadata(current) {
		return nil, p.NewProtocolError(p.CodeVersionConflict, "write descriptor no longer matches path")
	}
	if mountMetadata(actual) != w.expected {
		return nil, p.NewProtocolError(p.CodeVersionConflict, "write descriptor version changed")
	}
	return actual, nil
}
func (m *Mutator) WriteHandle(ctx context.Context, in p.MountWriteHandleRequest) (p.MutationResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() {
		return p.MutationResult{}, stale()
	}
	if m.poisoned || m.recoveryRequired {
		return p.MutationResult{}, journal.ErrUnresolved
	}
	w := m.writers[in.Handle]
	if w == nil {
		return p.MutationResult{}, stale()
	}
	if in.Operation != p.MutationWrite && in.Operation != p.MutationTruncate && in.Operation != p.MutationFsync && in.Operation != p.MutationChmod && in.Operation != p.MutationTimes && in.Operation != p.MutationAppend {
		return p.MutationResult{}, fs.ErrInvalid
	}
	if (in.Operation == p.MutationAppend && (!w.appendMode || in.Offset != 0)) || (in.Operation == p.MutationWrite && w.appendMode) {
		return p.MutationResult{}, fs.ErrInvalid
	}
	r := p.MutationRequest{ID: in.ID, Operation: in.Operation, Path: w.path, ParentIdentity: w.parentIdentity, Expected: &w.expected, Offset: in.Offset, Size: in.Size, Data: in.Data, Mode: in.Mode, Times: in.Times}
	if in.Operation == p.MutationAppend {
		r.Offset = w.expected.Size
	}
	if err := validateMutation(r); err != nil {
		return p.MutationResult{}, err
	}
	// Capture the exact preimage before the journal admits the operation.
	// Only an append applied by this call (not an outcome replay) may
	// advance cooperating descriptors after durable completion.
	previous := w.expected
	appliedAppend := false
	out, err := m.runMutation(ctx, r, in, evidence(r), func() p.MutationResult {
		reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
		ambiguous := func() p.MutationResult {
			w.failed = true
			return result(r, journal.Ambiguous, p.CodeMutationUnresolved)
		}
		if ctx.Err() != nil {
			return reject(p.CodeRequestTimeout)
		}
		if _, err := m.checkWriter(w); err != nil {
			w.failed = true
			return reject(p.CodeVersionConflict)
		}
		out := result(r, journal.Committed, "")
		switch in.Operation {
		case p.MutationWrite:
			n, err := w.file.WriteAt(in.Data, in.Offset)
			if err != nil || n != len(in.Data) {
				return ambiguous()
			}
			out.Written = n
		case p.MutationAppend:
			n, err := w.file.Write(in.Data)
			end, seekErr := w.file.Seek(0, io.SeekCurrent)
			if err != nil || seekErr != nil || n != len(in.Data) || end != r.Offset+int64(n) {
				return ambiguous()
			}
			out.Written = n
		case p.MutationTimes:
			md, attempted, err := setUnixTimes(w.file, r.Times, w.expected)
			if err != nil {
				if attempted {
					return ambiguous()
				}
				return reject(rejectionCode(err))
			}
			w.expected = md.Version()
			current, err := m.checkWriter(w)
			if err != nil || (r.Times.Access != nil && accessTimeNS(current) != md.AccessedNS) {
				return ambiguous()
			}
			out.Metadata = &md
			return out
		case p.MutationChmod:
			if err := w.file.Chmod(os.FileMode(in.Mode)); err != nil {
				return ambiguous()
			}
		case p.MutationTruncate:
			if err := w.file.Truncate(in.Size); err != nil {
				return ambiguous()
			}
		}
		if err := w.file.Sync(); err != nil {
			return ambiguous()
		}
		info, err := w.file.Stat()
		if err != nil {
			return ambiguous()
		}
		if in.Operation == p.MutationTruncate && info.Size() != in.Size {
			return ambiguous()
		}
		if in.Operation == p.MutationAppend && info.Size() != r.Offset+int64(len(in.Data)) {
			return ambiguous()
		}
		if in.Operation == p.MutationChmod && (uint32(info.Mode().Perm()) != in.Mode || info.Size() != w.expected.Size || info.ModTime().UnixNano() != w.expected.ModifiedNS) {
			return ambiguous()
		}
		if in.Operation == p.MutationWrite || in.Operation == p.MutationAppend {
			b := make([]byte, len(in.Data))
			n, err := w.file.ReadAt(b, r.Offset)
			if (err != nil && !errors.Is(err, io.EOF)) || n != len(b) || sha256.Sum256(b) != sha256.Sum256(in.Data) {
				return ambiguous()
			}
		}
		w.expected = mountMetadata(info)
		if _, err = m.checkWriter(w); err != nil {
			return ambiguous()
		}
		md := mountAttributes(info)
		out.Metadata = &md
		appliedAppend = in.Operation == p.MutationAppend
		if appliedAppend {
			out.AppendPrevious = &previous
		}
		return out
	})
	if err != nil {
		return p.MutationResult{}, err
	}
	if appliedAppend && out.State == string(journal.Committed) {
		m.advanceAppendPeers(w, previous)
	}
	return out, nil
}

// advanceAppendPeers runs with m.mu held, after the original append's
// verified bytes and terminal journal outcome are durable. It advances only
// live append descriptors for the identical path, parent and preimage. A
// noncooperating edit, replaced inode, stale peer or non-append writer must
// never be rebased onto the current version. Session recovery still requires
// the original strict version witness; this is not cross-session recovery.
func (m *Mutator) advanceAppendPeers(w *writeDescriptor, previous p.MountMetadata) {
	if w.scope == "" {
		return
	}
	for _, peer := range m.writers {
		if peer == w || peer.failed || !peer.appendMode || peer.scope != w.scope || peer.path != w.path || peer.parentIdentity != w.parentIdentity || peer.expected != previous {
			continue
		}
		peer.expected = w.expected
		if _, err := m.checkWriter(peer); err != nil {
			peer.failed = true
		}
	}
}

// advanceMetadataPeers runs with m.mu held after a committed same-scope
// metadata-only mutation (chmod / times) so a path-based chmod on an open
// lockfile (e.g. git's fchmodat(".git/config.lock", mode) before write) does
// not spuriously invalidate the same lease's open write descriptor. External
// edits, cross-lease callers, and any identity/size change are never rebased.
func (m *Mutator) advanceMetadataPeers(ctx context.Context, path, parentIdentity string, previous, next p.MountMetadata) {
	if next.Identity == "" || next.Identity != previous.Identity || next.Size != previous.Size || next == previous {
		return
	}
	scope := WriteScope(ctx)
	if scope == "" {
		scope = "local"
	}
	for _, peer := range m.writers {
		if peer == nil || peer.failed || peer.scope != scope || peer.path != path || peer.parentIdentity != parentIdentity || peer.expected != previous {
			continue
		}
		peer.expected = next
		if _, err := m.checkWriter(peer); err != nil {
			peer.failed = true
		}
	}
}
func (m *Mutator) ReadWriteHandle(ctx context.Context, r p.MountReadRequest) (p.RemoteFSReadResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out p.RemoteFSReadResult
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if r.Offset < 0 || r.Length <= 0 || r.Length > p.RemoteFSMaxRead {
		return out, fs.ErrInvalid
	}
	w := m.writers[r.Handle]
	info, err := m.checkWriter(w)
	if err != nil {
		if w != nil && p.ErrorCode(err) == p.CodeVersionConflict {
			w.failed = true
		}
		return out, err
	}
	b := make([]byte, r.Length)
	n, err := w.file.ReadAt(b, r.Offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return out, err
	}
	if _, err = m.checkWriter(w); err != nil {
		if p.ErrorCode(err) == p.CodeVersionConflict {
			w.failed = true
		}
		return out, err
	}
	return p.RemoteFSReadResult{Data: b[:n], EOF: n < r.Length || r.Offset >= info.Size() || int64(n) >= info.Size()-r.Offset, Metadata: metadata(info)}, nil
}
func (m *Mutator) StatWriteHandle(ctx context.Context, r p.MountHandleRequest) (p.MountMetadata, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return p.MountMetadata{}, err
	}
	w := m.writers[r.Handle]
	info, err := m.checkWriter(w)
	if err != nil {
		if w != nil && p.ErrorCode(err) == p.CodeVersionConflict {
			w.failed = true
		}
		return p.MountMetadata{}, err
	}
	return mountAttributes(info), nil
}
func (m *Mutator) ReleaseWriteHandle(r p.MountHandleRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.writers[r.Handle]
	if w == nil {
		return stale()
	}
	delete(m.writers, r.Handle)
	return m.finishWriterClose(r.Handle, w.file.Close())
}

func (m *Mutator) WriteReady(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() {
		return stale()
	}
	if m.poisoned || m.recoveryRequired {
		return journal.ErrUnresolved
	}
	pending, err := m.log.Pending(ctx)
	if err != nil {
		return err
	}
	if len(pending) != 0 {
		return journal.ErrUnresolved
	}
	return nil
}

func (m *Mutator) WriteFeatures() []string {
	features := []string{p.WriteFeatureAppend, p.WriteFeatureChmod, p.WriteFeatureSymlink, p.WriteFeatureTimes, p.WriteFeatureReplaceAtomicDestination}
	if nativePartialTimes {
		features = append(features, p.WriteFeatureTimesPartial)
	}
	return append(features, m.mountGuard.features()...)
}

// closeAllWritersLocked is used by final close and transport session reset.
// Each durable guard is cleared only after its own native close succeeds.
func (m *Mutator) closeAllWritersLocked() error {
	var err error
	clean := make([]string, 0, len(m.writers))
	for id, w := range m.writers {
		if closeErr := w.file.Close(); closeErr != nil {
			m.poisoned = true
			err = errors.Join(err, journal.ErrUnresolved, closeErr)
		} else {
			clean = append(clean, id)
		}
		delete(m.writers, id)
	}
	// One bounded FULL-synchronous transaction for the clean subset.
	return errors.Join(err, m.finishWriterGuards(clean))
}

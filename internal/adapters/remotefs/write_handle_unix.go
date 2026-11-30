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
	expected       p.MountMetadata
	failed         bool
}

func (m *Mutator) OpenWritable(ctx context.Context, r p.MountWriteOpenRequest) (p.MountOpenResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out p.MountOpenResult
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if !m.rootValid() {
		return out, stale()
	}
	if m.poisoned {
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
	f, err := parent.OpenFile(path.Base(r.Path), os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return out, err
	}
	w := &writeDescriptor{file: f, path: r.Path, parentIdentity: r.ParentIdentity, expected: r.Expected}
	if _, err = m.checkWriter(w); err != nil {
		f.Close()
		return out, err
	}
	id := uuid.NewString()
	m.writers[id] = w
	return p.MountOpenResult{Handle: id, Metadata: r.Expected}, nil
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
	if m.poisoned {
		return p.MutationResult{}, journal.ErrUnresolved
	}
	w := m.writers[in.Handle]
	if w == nil {
		return p.MutationResult{}, stale()
	}
	if in.Operation != p.MutationWrite && in.Operation != p.MutationTruncate && in.Operation != p.MutationFsync {
		return p.MutationResult{}, fs.ErrInvalid
	}
	r := p.MutationRequest{ID: in.ID, Operation: in.Operation, Path: w.path, ParentIdentity: w.parentIdentity, Expected: &w.expected, Offset: in.Offset, Size: in.Size, Data: in.Data}
	if err := validateMutation(r); err != nil {
		return p.MutationResult{}, err
	}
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
		if in.Operation == p.MutationWrite {
			b := make([]byte, len(in.Data))
			n, err := w.file.ReadAt(b, in.Offset)
			if (err != nil && !errors.Is(err, io.EOF)) || n != len(b) || sha256.Sum256(b) != sha256.Sum256(in.Data) {
				return ambiguous()
			}
		}
		w.expected = mountMetadata(info)
		if _, err = m.checkWriter(w); err != nil {
			return ambiguous()
		}
		md := w.expected
		out.Metadata = &md
		return out
	})
	if err != nil {
		return p.MutationResult{}, err
	}
	return out, nil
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
		return out, err
	}
	b := make([]byte, r.Length)
	n, err := w.file.ReadAt(b, r.Offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return out, err
	}
	if _, err = m.checkWriter(w); err != nil {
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
	info, err := m.checkWriter(m.writers[r.Handle])
	if err != nil {
		return p.MountMetadata{}, err
	}
	return mountMetadata(info), nil
}
func (m *Mutator) ReleaseWriteHandle(r p.MountHandleRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.writers[r.Handle]
	if w == nil {
		return stale()
	}
	delete(m.writers, r.Handle)
	return w.file.Close()
}

func (m *Mutator) WriteReady(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() {
		return stale()
	}
	if m.poisoned {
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

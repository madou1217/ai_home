//go:build windows

package remotefs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

type writeDescriptor struct {
	file                 *os.File
	parents              *winParents
	path, parentIdentity string
	expected             p.MountMetadata
	failed               bool
	appendMode           bool
}

func (w *writeDescriptor) close() error { e := w.file.Close(); w.parents.close(); return e }
func (m *Mutator) readyLocked(ctx context.Context) error {
	if !m.rootValid() {
		return stale()
	}
	if m.poisoned {
		return journal.ErrUnresolved
	}
	pending, e := m.log.Pending(ctx)
	if e != nil {
		return e
	}
	if len(pending) != 0 {
		return journal.ErrUnresolved
	}
	return nil
}
func (m *Mutator) WriteReady(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.readyLocked(ctx)
}
func (m *Mutator) OpenWritable(ctx context.Context, r p.MountWriteOpenRequest) (p.MountOpenResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out p.MountOpenResult
	r.Expected = r.Expected.Version()
	if e := ctx.Err(); e != nil {
		return out, e
	}
	if e := m.readyLocked(ctx); e != nil {
		return out, e
	}
	if len(m.writers) >= maxMountHandles {
		return out, p.NewProtocolError(p.CodeMountLimit, "write descriptor limit")
	}
	if !validPath(r.Path) || r.Path == "." || r.ParentIdentity == "" || r.Identity == "" || r.Expected.Identity != r.Identity || r.Expected.Kind != "file" {
		return out, fs.ErrInvalid
	}
	parent, e := m.parent(r.Path, r.ParentIdentity)
	if e != nil {
		return out, e
	}
	f, e := winOpenAt(parent.parent, path.Base(r.Path), windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH)
	if e != nil {
		parent.close()
		return out, e
	}
	w := &writeDescriptor{file: f, parents: parent, path: r.Path, parentIdentity: r.ParentIdentity, expected: r.Expected, appendMode: r.Append}
	if _, e = m.checkWriter(w); e != nil {
		w.close()
		return out, e
	}
	md, e := winMountAttributes(f, r.Expected)
	if e != nil {
		w.close()
		return out, e
	}
	id := uuid.NewString()
	m.writers[id] = w
	return p.MountOpenResult{Handle: id, Metadata: md}, nil
}
func (m *Mutator) checkWriter(w *writeDescriptor) (p.MountMetadata, error) {
	if w == nil || w.failed || !m.rootValid() {
		return p.MountMetadata{}, stale()
	}
	parent, _, e := winMeta(w.parents.parent)
	if e != nil || parent.Identity != w.parentIdentity {
		return p.MountMetadata{}, stale()
	}
	actual, n, e := winMeta(w.file)
	if e != nil || n != 1 || actual != w.expected {
		return p.MountMetadata{}, p.NewProtocolError(p.CodeVersionConflict, "NTFS write descriptor version changed")
	}
	current, e := winLookupAt(w.parents.parent, path.Base(w.path))
	if e != nil || current != actual {
		return p.MountMetadata{}, p.NewProtocolError(p.CodeVersionConflict, "NTFS write descriptor no longer matches path")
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
	if in.Operation != p.MutationWrite && in.Operation != p.MutationTruncate && in.Operation != p.MutationFsync && in.Operation != p.MutationAppend && in.Operation != p.MutationTimes {
		return p.MutationResult{}, fs.ErrInvalid
	}
	if (in.Operation == p.MutationAppend && (!w.appendMode || in.Offset != 0)) || (in.Operation == p.MutationWrite && w.appendMode) {
		return p.MutationResult{}, fs.ErrInvalid
	}
	r := p.MutationRequest{ID: in.ID, Operation: in.Operation, Path: w.path, ParentIdentity: w.parentIdentity, Expected: &w.expected, Offset: in.Offset, Size: in.Size, Data: in.Data, Mode: in.Mode, Times: in.Times}
	if in.Operation == p.MutationAppend {
		r.Offset = w.expected.Size
	}
	if e := validateMutation(r); e != nil {
		return p.MutationResult{}, e
	}
	return m.runMutation(ctx, r, in, evidence(r), func() p.MutationResult {
		if ctx.Err() != nil {
			return result(r, journal.Rejected, p.CodeRequestTimeout)
		}
		if _, e := m.checkWriter(w); e != nil {
			w.failed = true
			return result(r, journal.Rejected, p.CodeVersionConflict)
		}
		if r.Operation == p.MutationTimes {
			md, attempted, err := setWinTimes(w.file, r.Times, w.expected)
			if err != nil {
				if attempted {
					w.failed = true
					return result(r, journal.Ambiguous, p.CodeMutationUnresolved)
				}
				return result(r, journal.Rejected, rejectionCode(err))
			}
			w.expected = md.Version()
			current, err := m.checkWriter(w)
			if err == nil {
				current, err = winMountAttributes(w.file, current)
			}
			if err != nil || (r.Times.Access != nil && (!current.AccessTimeKnown || current.AccessedNS != md.AccessedNS)) {
				w.failed = true
				return result(r, journal.Ambiguous, p.CodeMutationUnresolved)
			}
			out := result(r, journal.Committed, "")
			out.Metadata = &md
			return out
		}
		out := applyWinBytes(r, w.file)
		if out.State != "committed" || out.Metadata == nil {
			w.failed = true
			return out
		}
		w.expected = out.Metadata.Version()
		current, e := m.checkWriter(w)
		if e == nil {
			current, e = winMountAttributes(w.file, current)
		}
		if e != nil {
			w.failed = true
			return result(r, journal.Ambiguous, p.CodeMutationUnresolved)
		}
		out.Metadata = &current
		return out
	})
}
func (m *Mutator) ReadWriteHandle(ctx context.Context, r p.MountReadRequest) (p.RemoteFSReadResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out p.RemoteFSReadResult
	if e := ctx.Err(); e != nil {
		return out, e
	}
	if r.Offset < 0 || r.Length <= 0 || r.Length > p.RemoteFSMaxRead {
		return out, fs.ErrInvalid
	}
	w := m.writers[r.Handle]
	md, e := m.checkWriter(w)
	if e != nil {
		return out, e
	}
	b := make([]byte, r.Length)
	n, e := w.file.ReadAt(b, r.Offset)
	if e != nil && !errors.Is(e, io.EOF) {
		return out, e
	}
	if _, e = m.checkWriter(w); e != nil {
		return out, e
	}
	return p.RemoteFSReadResult{Data: b[:n], EOF: n < r.Length || r.Offset >= md.Size || int64(n) >= md.Size-r.Offset, Metadata: md.RemoteFSMetadata}, nil
}
func (m *Mutator) StatWriteHandle(ctx context.Context, r p.MountHandleRequest) (p.MountMetadata, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return p.MountMetadata{}, e
	}
	w := m.writers[r.Handle]
	md, e := m.checkWriter(w)
	if e != nil {
		return md, e
	}
	return winMountAttributes(w.file, md)
}
func (m *Mutator) ReleaseWriteHandle(r p.MountHandleRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.writers[r.Handle]
	if w == nil {
		return stale()
	}
	delete(m.writers, r.Handle)
	return w.close()
}

func (m *Mutator) WriteFeatures() []string {
	return []string{p.WriteFeatureAppend, p.WriteFeatureTimes, p.WriteFeatureTimesPartial}
}

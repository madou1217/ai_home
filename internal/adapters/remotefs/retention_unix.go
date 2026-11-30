//go:build darwin || linux

package remotefs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

func (m *Mutator) retainedNames() ([]string, error) {
	d, err := m.quarantine.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(maxRetainedInspectionEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(names) > maxRetainedInspectionEntries {
		return nil, errors.New("retained inventory exceeds limit; independent inspection required")
	}
	sort.Strings(names)
	return names, nil
}
func (m *Mutator) openRetained(id string) (*os.File, p.MountMetadata, error) {
	var md p.MountMetadata
	if !validUUID(id) || !m.quarantineValid() {
		return nil, md, fs.ErrInvalid
	}
	before, err := m.quarantine.Lstat(id)
	if err != nil {
		return nil, md, err
	}
	if !before.IsDir() && !before.Mode().IsRegular() {
		return nil, md, fs.ErrInvalid
	}
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if before.IsDir() {
		flags |= syscall.O_DIRECTORY
	}
	f, err := m.quarantine.OpenFile(id, flags, 0)
	if err != nil {
		return nil, md, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(before, actual) || mountMetadata(before) != mountMetadata(actual) {
		f.Close()
		return nil, md, stale()
	}
	st, ok := actual.Sys().(*syscall.Stat_t)
	if !ok || (actual.Mode().IsRegular() && st.Nlink != 1) {
		f.Close()
		return nil, md, fs.ErrPermission
	}
	return f, mountMetadata(actual), nil
}
func (m *Mutator) retainedCurrent(id string, f *os.File, md p.MountMetadata) bool {
	if !m.quarantineValid() || !m.rootValid() {
		return false
	}
	before, err := f.Stat()
	if err != nil || mountMetadata(before) != md {
		return false
	}
	st, ok := before.Sys().(*syscall.Stat_t)
	if !ok || (before.Mode().IsRegular() && st.Nlink != 1) {
		return false
	}
	current, err := m.quarantine.Lstat(id)
	return err == nil && os.SameFile(before, current) && mountMetadata(current) == md
}
func (m *Mutator) readRetained(ctx context.Context, id string) (p.MountMetadata, string, error) {
	if err := ctx.Err(); err != nil {
		return p.MountMetadata{}, "", err
	}
	if !validUUID(id) || !m.quarantineValid() {
		return p.MountMetadata{}, "", fs.ErrInvalid
	}
	if i, e := m.quarantine.Lstat(id); e == nil && i.Mode()&os.ModeSymlink != 0 {
		actual, _, digest, e := snapshotLink(m.quarantine, id)
		if e != nil || !m.rootValid() || !m.quarantineValid() {
			return p.MountMetadata{}, "", stale()
		}
		return mountMetadata(actual), digest, nil
	}
	f, md, err := m.openRetained(id)
	if err != nil {
		return md, "", err
	}
	defer f.Close()
	sum, err := retainedContent(ctx, f, md)
	if err != nil {
		return md, "", err
	}
	if !m.retainedCurrent(id, f, md) {
		return md, "", stale()
	}
	return md, sum, nil
}
func (m *Mutator) retainedDestination(name string) (string, error) {
	parent, err := m.root.OpenRoot(path.Dir(name))
	if err != nil {
		return "", err
	}
	defer parent.Close()
	info, err := parent.Stat(".")
	if err != nil {
		return "", err
	}
	if _, err = parent.Lstat(path.Base(name)); !errors.Is(err, fs.ErrNotExist) {
		return "", errors.New("restore destination must not exist")
	}
	now, err := m.root.Stat(path.Dir(name))
	if err != nil || !os.SameFile(info, now) || !m.rootValid() {
		return "", stale()
	}
	return fileIdentity(info), nil
}
func (m *Mutator) applyRetained(ctx context.Context, plan RetainedPlan) (journal.State, string) {
	if plan.Metadata.Kind == "symlink" {
		return m.applyRetainedLink(ctx, plan)
	}
	reject := func(code string) (journal.State, string) { return journal.Rejected, code }
	unknown := func() (journal.State, string) { return journal.Ambiguous, p.CodeMutationUnresolved }
	f, md, err := m.openRetained(plan.ID)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer f.Close()
	sum, err := retainedContent(ctx, f, md)
	if err != nil || md != plan.Metadata || sum != plan.ContentSHA256 || !m.retainedCurrent(plan.ID, f, md) {
		return reject(p.CodeVersionConflict)
	}
	q, err := m.quarantine.Open(".")
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer q.Close()
	qi, err := q.Stat()
	if err != nil || !os.SameFile(qi, m.quarantineInfo) {
		return reject(p.CodeStaleHandle)
	}
	if err = q.Sync(); err != nil {
		return reject(p.CodePermissionDenied)
	}
	if plan.Destination != "" {
		parent, err := m.root.OpenRoot(path.Dir(plan.Destination))
		if err != nil {
			return reject(rejectionCode(err))
		}
		defer parent.Close()
		pi, err := parent.Stat(".")
		if err != nil || fileIdentity(pi) != plan.DestinationParentIdentity {
			return reject(p.CodeStaleHandle)
		}
		d, err := parent.Open(".")
		if err != nil {
			return reject(rejectionCode(err))
		}
		defer d.Close()
		if err = d.Sync(); err != nil {
			return reject(p.CodePermissionDenied)
		}
		id, err := m.retainedDestination(plan.Destination)
		if err != nil || id != plan.DestinationParentIdentity || !m.retainedCurrent(plan.ID, f, md) || ctx.Err() != nil {
			return reject(p.CodeVersionConflict)
		}
		err = renameExclusive(int(q.Fd()), plan.ID, int(d.Fd()), path.Base(plan.Destination))
		if errors.Is(err, fs.ErrExist) {
			return reject(p.CodeVersionConflict)
		}
		if err != nil {
			return unknown()
		}
		if err = errors.Join(q.Sync(), d.Sync()); err != nil {
			return unknown()
		}
		got, err := parent.Lstat(path.Base(plan.Destination))
		now, e := m.root.Stat(path.Dir(plan.Destination))
		if err != nil || e != nil || !os.SameFile(pi, now) || fileIdentity(got) != md.Identity || metadata(got) != md.RemoteFSMetadata {
			return unknown()
		}
	} else {
		// Only an explicitly confirmed UUID in the private quarantine can be
		// removed. Typed unlink, never recursive. Unix has no inode-CAS
		// unlink against unrelated same-UID processes; private state must
		// not be concurrently edited by the operator.
		if !m.retainedCurrent(plan.ID, f, md) || ctx.Err() != nil {
			return reject(p.CodeVersionConflict)
		}
		flags := 0
		if md.Kind == "directory" {
			flags = unix.AT_REMOVEDIR
		}
		if err = unix.Unlinkat(int(q.Fd()), plan.ID, flags); err != nil {
			return unknown()
		}
		if err = q.Sync(); err != nil {
			return unknown()
		}
		post, e := f.Stat()
		if e != nil {
			return unknown()
		}
		st, ok := post.Sys().(*syscall.Stat_t)
		if !ok || st.Nlink != 0 {
			return unknown()
		}
	}
	if _, err = m.quarantine.Lstat(plan.ID); !errors.Is(err, fs.ErrNotExist) || !m.quarantineValid() || !m.rootValid() {
		return unknown()
	}
	return journal.Committed, ""
}

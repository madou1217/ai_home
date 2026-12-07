//go:build darwin || linux

package remotefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

// Never open or follow the target. Read the link bytes between two identity
// checks; a competing pathname substitution remains a possible ambiguity.
func snapshotLink(root *os.Root, name string) (os.FileInfo, string, string, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, "", "", err
	}
	st, ok := before.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink != 1 || before.Mode()&os.ModeSymlink == 0 {
		return nil, "", "", fs.ErrPermission
	}
	target, err := root.Readlink(name)
	if err != nil {
		return nil, "", "", err
	}
	if len(target) > 4096 {
		return nil, "", "", fs.ErrInvalid
	}
	after, err := root.Lstat(name)
	if err != nil || !os.SameFile(before, after) || mountMetadata(before) != mountMetadata(after) {
		return nil, "", "", stale()
	}
	h := sha256.Sum256([]byte(target))
	return after, target, hex.EncodeToString(h[:]), nil
}
func (m *Mutator) createSymlink(ctx context.Context, r p.MutationRequest, parent *os.Root, name string, parentCurrent func() bool) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	unknown := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	if !p.SafeRelativeLinkTarget(r.Path, r.LinkTarget) {
		return reject(p.CodePathOutsideWorkspace)
	}
	dir, err := parent.Open(".")
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer dir.Close()
	if err = dir.Sync(); err != nil {
		return reject(p.CodePermissionDenied)
	}
	if ctx.Err() != nil || !parentCurrent() {
		return reject(p.CodeVersionConflict)
	}
	if err = parent.Symlink(r.LinkTarget, name); errors.Is(err, fs.ErrExist) {
		return reject(p.CodeVersionConflict)
	} else if err != nil {
		return unknown()
	}
	info, target, _, err := snapshotLink(parent, name)
	if err != nil || target != r.LinkTarget {
		return unknown()
	}
	if err = dir.Sync(); err != nil {
		return unknown()
	}
	after, got, _, err := snapshotLink(parent, name)
	if err != nil || !os.SameFile(info, after) || mountMetadata(info) != mountMetadata(after) || got != target || !parentCurrent() {
		return unknown()
	}
	md := mountMetadata(after)
	out := result(r, journal.Committed, "")
	out.Metadata = &md
	return out
}
func (m *Mutator) symlinkNamespace(ctx context.Context, r p.MutationRequest, parent *os.Root, name string, expected os.FileInfo, parentCurrent func() bool) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	unknown := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	if (r.Operation != p.MutationUnlink && r.Operation != p.MutationRename) || r.DestinationExpected != nil {
		return reject(p.CodeUnsupportedOperation)
	}
	info, target, digest, err := snapshotLink(parent, name)
	if err != nil || !os.SameFile(expected, info) || mountMetadata(info) != *r.Expected {
		return reject(p.CodeVersionConflict)
	}
	src, err := parent.Open(".")
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer src.Close()
	sourceCurrent := func() bool {
		i, _, h, e := snapshotLink(parent, name)
		return e == nil && os.SameFile(info, i) && mountMetadata(i) == *r.Expected && h == digest && parentCurrent()
	}
	if err = src.Sync(); err != nil {
		return reject(p.CodePermissionDenied)
	}
	if r.Operation == p.MutationUnlink {
		q, e := m.reserveQuarantine(ctx, r.ID, info)
		if e != nil {
			return reject(rejectionCode(e))
		}
		defer q.Close()
		if e = q.Sync(); e != nil {
			return reject(p.CodePermissionDenied)
		}
		if !sourceCurrent() {
			return reject(p.CodeVersionConflict)
		}
		if e = m.holdQuarantine(r.ID, src, name, q, info); e != nil {
			return unknown()
		}
		retained, _, h, e := snapshotLink(m.quarantine, r.ID)
		_, missing := parent.Lstat(name)
		if e != nil || !os.SameFile(info, retained) || h != digest || !errors.Is(missing, fs.ErrNotExist) || !parentCurrent() || !m.quarantineValid() {
			return unknown()
		}
		return result(r, journal.Committed, "")
	}
	if !p.SafeRelativeLinkTarget(r.Destination, target) {
		return reject(p.CodePathOutsideWorkspace)
	}
	dest, err := m.root.OpenRoot(path.Dir(r.Destination))
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer dest.Close()
	di, err := dest.Stat(".")
	if err != nil || fileIdentity(di) != r.DestinationParentIdentity {
		return reject(p.CodeStaleHandle)
	}
	dst, err := dest.Open(".")
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer dst.Close()
	if err = dst.Sync(); err != nil {
		return reject(p.CodePermissionDenied)
	}
	destCurrent := func() bool {
		i, e := m.root.Stat(path.Dir(r.Destination))
		return e == nil && os.SameFile(i, di) && m.rootValid()
	}
	if !sourceCurrent() || !destCurrent() {
		return reject(p.CodeVersionConflict)
	}
	dn := path.Base(r.Destination)
	caseOnlyRename := false
	if existingDest, err := dest.Lstat(dn); err == nil {
		srcInfo, sErr := src.Stat()
		if sErr == nil && r.ParentIdentity == r.DestinationParentIdentity && os.SameFile(srcInfo, di) &&
			name != dn && strings.EqualFold(name, dn) && os.SameFile(info, existingDest) {
			hasSrc, hasDst, scanErr := dirExactEntryPresence(parent, name, dn)
			if scanErr == nil && hasSrc && !hasDst {
				caseOnlyRename = true
			}
		}
		if !caseOnlyRename {
			return reject(p.CodeVersionConflict)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return reject(rejectionCode(err))
	}
	err = renameExclusive(int(src.Fd()), name, int(dst.Fd()), dn)
	if errors.Is(err, fs.ErrExist) {
		return reject(p.CodeVersionConflict)
	}
	if err != nil {
		return unknown()
	}
	if err = errors.Join(src.Sync(), dst.Sync()); err != nil {
		return unknown()
	}
	moved, _, h, err := snapshotLink(dest, dn)
	oldGone := false
	if caseOnlyRename {
		hasSrc, hasDst, scanErr := dirExactEntryPresence(parent, name, dn)
		oldGone = scanErr == nil && !hasSrc && hasDst
	} else {
		_, missing := parent.Lstat(name)
		oldGone = errors.Is(missing, fs.ErrNotExist)
	}
	if err != nil || !os.SameFile(moved, info) || metadata(moved) != metadata(info) || h != digest || !oldGone || !parentCurrent() || !destCurrent() {
		return unknown()
	}
	md := mountMetadata(moved)
	out := result(r, journal.Committed, "")
	out.Metadata = &md
	return out
}

// Retained links remain uninterpreted bytes. Restore only into an absent
// destination where the relative target remains confined; purge uses
// non-recursive unlink in the private state namespace.
func (m *Mutator) applyRetainedLink(ctx context.Context, plan RetainedPlan) (journal.State, string) {
	reject := func(code string) (journal.State, string) { return journal.Rejected, code }
	unknown := func() (journal.State, string) { return journal.Ambiguous, p.CodeMutationUnresolved }
	current := func() (string, bool) {
		if !m.rootValid() || !m.quarantineValid() {
			return "", false
		}
		i, t, h, e := snapshotLink(m.quarantine, plan.ID)
		return t, e == nil && mountMetadata(i) == plan.Metadata && h == plan.ContentSHA256
	}
	target, ok := current()
	if !ok {
		return reject(p.CodeVersionConflict)
	}
	q, err := m.quarantine.Open(".")
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer q.Close()
	if err = q.Sync(); err != nil {
		return reject(p.CodePermissionDenied)
	}
	if plan.Destination != "" {
		if !p.SafeRelativeLinkTarget(plan.Destination, target) {
			return reject(p.CodePathOutsideWorkspace)
		}
		parent, e := m.root.OpenRoot(path.Dir(plan.Destination))
		if e != nil {
			return reject(rejectionCode(e))
		}
		defer parent.Close()
		pi, e := parent.Stat(".")
		if e != nil || fileIdentity(pi) != plan.DestinationParentIdentity {
			return reject(p.CodeStaleHandle)
		}
		d, e := parent.Open(".")
		if e != nil {
			return reject(rejectionCode(e))
		}
		defer d.Close()
		if e = d.Sync(); e != nil {
			return reject(p.CodePermissionDenied)
		}
		id, e := m.retainedDestination(plan.Destination)
		_, ok = current()
		if e != nil || id != plan.DestinationParentIdentity || !ok || ctx.Err() != nil {
			return reject(p.CodeVersionConflict)
		}
		e = renameExclusive(int(q.Fd()), plan.ID, int(d.Fd()), path.Base(plan.Destination))
		if errors.Is(e, fs.ErrExist) {
			return reject(p.CodeVersionConflict)
		}
		if e != nil {
			return unknown()
		}
		if e = errors.Join(q.Sync(), d.Sync()); e != nil {
			return unknown()
		}
		got, _, h, e := snapshotLink(parent, path.Base(plan.Destination))
		now, pe := m.root.Stat(path.Dir(plan.Destination))
		if e != nil || pe != nil || !os.SameFile(pi, now) || fileIdentity(got) != plan.Metadata.Identity || metadata(got) != plan.Metadata.RemoteFSMetadata || h != plan.ContentSHA256 {
			return unknown()
		}
	} else {
		_, ok = current()
		if !ok || ctx.Err() != nil {
			return reject(p.CodeVersionConflict)
		}
		if err = unix.Unlinkat(int(q.Fd()), plan.ID, 0); err != nil {
			return unknown()
		}
		if err = q.Sync(); err != nil {
			return unknown()
		}
	}
	if _, err = m.quarantine.Lstat(plan.ID); !errors.Is(err, fs.ErrNotExist) || !m.rootValid() || !m.quarantineValid() {
		return unknown()
	}
	return journal.Committed, ""
}

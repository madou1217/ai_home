//go:build darwin || linux

package remotefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"io"
	"io/fs"
	"os"
	"path"
	"syscall"
)

func (m *Mutator) observe(name, parentIdentity string, offset int64, length int, observeTimes bool) Observation {
	out := Observation{Path: name, Status: "unavailable"}
	if !validPath(name) || name == "." || parentIdentity == "" || offset < 0 || length < 0 || length > p.MaxMutationData || offset > p.MaxMutationFileSize-int64(length) {
		out.Status = "invalid_evidence"
		return out
	}
	parent, err := m.root.OpenRoot(path.Dir(name))
	if err != nil {
		out.Status = "parent_unavailable"
		return out
	}
	defer parent.Close()
	parentInfo, err := parent.Stat(".")
	if err != nil {
		return out
	}
	out.ParentMatches = fileIdentity(parentInfo) == parentIdentity
	if !out.ParentMatches {
		out.Status = "parent_changed"
		return out
	}
	base := path.Base(name)
	info, err := parent.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		out.Status = "missing"
		return out
	}
	if err != nil {
		return out
	}
	md := mountMetadata(info)
	out.Metadata = &md
	out.Status = "present"
	if info.Mode()&os.ModeSymlink != 0 {
		actual, _, digest, e := snapshotLink(parent, base)
		now, pe := m.root.Stat(path.Dir(name))
		if e != nil || pe != nil || mountMetadata(actual) != md || !os.SameFile(parentInfo, now) || !m.rootValid() {
			out.Status = "changed"
			return out
		}
		out.LinkTargetSHA256 = digest
		return out
	}
	if length == 0 {
		if observeTimes {
			current, err := parent.Lstat(base)
			now, pe := m.root.Stat(path.Dir(name))
			if err != nil || pe != nil || !os.SameFile(info, current) || mountMetadata(current) != md || !os.SameFile(parentInfo, now) || !m.rootValid() {
				out.Status = "changed"
				return out
			}
			access := accessTimeNS(current)
			out.AccessedNS = &access
		}
		return out
	}
	if !info.Mode().IsRegular() {
		out.Status = "not_regular"
		return out
	}
	f, err := parent.OpenFile(base, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		out.Status = "unavailable"
		return out
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !os.SameFile(info, before) || mountMetadata(before) != md {
		out.Status = "changed"
		return out
	}
	buf := make([]byte, length)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		out.Status = "unavailable"
		return out
	}
	after, err := f.Stat()
	if err != nil || mountMetadata(after) != md {
		out.Status = "changed"
		return out
	}
	current, err := parent.Lstat(base)
	if err != nil || !os.SameFile(info, current) || mountMetadata(current) != md {
		out.Status = "changed"
		return out
	}
	currentParent, err := m.root.Stat(path.Dir(name))
	if err != nil || !os.SameFile(parentInfo, currentParent) || !m.rootValid() {
		out.Status = "changed"
		return out
	}
	sum := sha256.Sum256(buf[:n])
	out.RangeSHA256 = hex.EncodeToString(sum[:])
	out.RangeBytes = n
	return out
}

func (m *Mutator) observeRetained(id string) Observation {
	q := Observation{Path: id, Status: "unavailable"}
	if m.quarantineValid() {
		if info, err := m.quarantine.Lstat(id); err == nil {
			md := mountMetadata(info)
			q.Metadata = &md
			q.Status = "present"
			if info.Mode()&os.ModeSymlink != 0 {
				actual, _, h, e := snapshotLink(m.quarantine, id)
				if e != nil || mountMetadata(actual) != md {
					q.Status = "changed"
				} else {
					q.LinkTargetSHA256 = h
				}
			}
		} else if errors.Is(err, fs.ErrNotExist) {
			q.Status = "missing"
		}
	}
	return q
}

// DiscardAtomicBackup is Windows/NTFS-specific. Unix rename exchange does not
// create a retained hard-link backup and therefore has nothing to discard.
func (m *Mutator) DiscardAtomicBackup(ctx context.Context, id, digest, note string, accept bool) (PendingMutation, error) {
	return PendingMutation{}, p.NewProtocolError(p.CodeUnsupportedOperation, "atomic NTFS backup discard is Windows-only")
}

func (m *Mutator) ackAtomicReplacementLocked(ctx context.Context, item PendingMutation, facts recoveryEvidence, note string) error {
	return p.NewProtocolError(p.CodeUnsupportedOperation, "NTFS replacement reconciliation is Windows-only")
}

func (m *Mutator) withAtomicRecoveryLayoutLocked(ctx context.Context, item PendingMutation, facts recoveryEvidence, apply func() error) error {
	return p.NewProtocolError(p.CodeUnsupportedOperation, "NTFS replacement reconciliation is Windows-only")
}

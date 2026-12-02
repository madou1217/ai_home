//go:build windows

package remotefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
	"unsafe"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

// Recovery metadata must retain the same single-link boundary as mutation
// admission. Recheck actual handles rather than trusting path metadata alone.
func (m *Mutator) winRecoveryLookupAt(parent *os.File, name string) (p.MountMetadata, uint32, error) {
	f, err := winOpenAt(parent, name, winAttrAccess, winShareAll, windows.FILE_OPEN, 0)
	if err != nil {
		return p.MountMetadata{}, 0, err
	}
	md, links, err := winMeta(f)
	err = errors.Join(err, f.Close())
	if err == nil && md.Kind == "file" && links != 1 && !(links == 2 && winQuarantineLinkMatches(m.quarantine, md.Identity)) {
		err = stale()
	}
	return md, links, err
}

func (m *Mutator) observeRetained(id string) Observation {
	out := Observation{Path: id, Status: "unavailable"}
	if m.quarantineValid() {
		md, links, e := m.winRecoveryLookupAt(m.quarantine.file, id)
		if e == nil && m.quarantineValid() {
			out.Metadata = &md
			out.LinkCount = links
			out.Status = "present"
		} else if errors.Is(e, fs.ErrNotExist) && m.quarantineValid() {
			out.Status = "missing"
		}
	}
	return out
}
func (m *Mutator) observe(name, parentIdentity string, offset int64, length int, observeTimes bool) Observation {
	out := Observation{Path: name, Status: "unavailable"}
	if !validPath(name) || name == "." || parentIdentity == "" || offset < 0 || length < 0 || length > p.MaxMutationData || offset > p.MaxMutationFileSize-int64(length) {
		out.Status = "invalid_evidence"
		return out
	}
	parent, e := m.root.parent(name)
	if e != nil {
		out.Status = "parent_unavailable"
		return out
	}
	defer parent.close()
	pm, _, e := winMeta(parent.parent)
	if e != nil {
		return out
	}
	out.ParentMatches = pm.Identity == parentIdentity
	if !out.ParentMatches {
		out.Status = "parent_changed"
		return out
	}
	base := path.Base(name)
	current := func(expected p.MountMetadata) bool {
		latest, _, err := m.winRecoveryLookupAt(parent.parent, base)
		pinned, _, parentErr := winMeta(parent.parent)
		return err == nil && latest == expected && parentErr == nil && pinned.Identity == parentIdentity && m.rootValid()
	}
	md, links, e := m.winRecoveryLookupAt(parent.parent, base)
	if errors.Is(e, fs.ErrNotExist) {
		_, _, again := m.winRecoveryLookupAt(parent.parent, base)
		pinned, _, parentErr := winMeta(parent.parent)
		if errors.Is(again, fs.ErrNotExist) && parentErr == nil && pinned.Identity == parentIdentity && m.rootValid() {
			out.Status = "missing"
		} else {
			out.Status = "changed"
		}
		return out
	}
	if e != nil {
		return out
	}
	out.Metadata = &md
	out.LinkCount = links
	out.Status = "present"
	if length == 0 {
		if observeTimes {
			attr, err := winLookupAttributesAt(parent.parent, path.Base(name))
			if err != nil || attr.Version() != md || !m.rootValid() {
				out.Status = "changed"
				return out
			}
			if attr.AccessTimeKnown {
				access := attr.AccessedNS
				out.AccessedNS = &access
			} else {
				out.Status = "access_time_unavailable"
			}
		}
		if !current(md) {
			out.Status = "changed"
		}
		return out
	}
	if md.Kind != "file" {
		out.Status = "not_regular"
		return out
	}
	f, e := winOpenAt(parent.parent, path.Base(name), windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if e != nil {
		out.Status = "unavailable"
		return out
	}
	defer f.Close()
	before, links, e := winMeta(f)
	if e != nil || links != 1 || before != md {
		out.Status = "changed"
		return out
	}
	b := make([]byte, length)
	n, e := f.ReadAt(b, offset)
	if e != nil && !errors.Is(e, io.EOF) {
		out.Status = "unavailable"
		return out
	}
	after, afterLinks, e := winMeta(f)
	closeErr := f.Close()
	if e != nil || after != before || afterLinks != 1 || closeErr != nil || !current(md) {
		out.Status = "changed"
		return out
	}
	hash := sha256.Sum256(b[:n])
	out.RangeSHA256 = hex.EncodeToString(hash[:])
	out.RangeBytes = n
	return out
}

// DiscardAtomicBackup removes only the private second hard link created before
// an atomic NTFS publication. The original destination must still be the same
// file, the source must remain untouched, and the live observation must match
// the operator-reviewed digest. It then records an explicit acknowledgement
// against the post-cleanup observation; it never replays or publishes the rename.
func (m *Mutator) DiscardAtomicBackup(ctx context.Context, id, digest, note string, accept bool) (PendingMutation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out PendingMutation
	if !accept || !validUUID(id) || strings.TrimSpace(note) == "" || len(strings.TrimSpace(note)) > 1024 || strings.ContainsRune(note, 0) {
		return out, fs.ErrInvalid
	}
	if err := m.retainedReady(); err != nil {
		return out, err
	}
	if m.poisoned || m.recoveryRequired {
		return out, journal.ErrUnresolved
	}
	items, err := m.inspectUnresolvedLocked(ctx)
	if err != nil {
		return out, err
	}
	var before *PendingMutation
	for i := range items {
		if items[i].Outcome.ID == id {
			before = &items[i]
			break
		}
	}
	if before == nil || before.AtomicReplacement != "backup_linked_destination_present" || before.ObservationSHA256 != digest || before.Quarantine == nil || before.Quarantine.LinkCount != 2 || before.Destination == nil || before.Destination.LinkCount != 2 {
		return out, errors.New("atomic backup is not in the reviewed pre-publication state; inspect again")
	}
	var evidence recoveryEvidence
	if err = json.Unmarshal(before.Outcome.Evidence, &evidence); err != nil || evidence.ReplaceMode != p.ReplaceAtomicDestination || evidence.Expected == nil || evidence.DestinationExpected == nil {
		return out, errors.New("atomic replacement evidence is incomplete")
	}
	// Pin the untouched source throughout duplicate-link cleanup, and
	// preflight the namespace barriers before the first side effect.
	src, err := m.parent(evidence.Path, evidence.ParentIdentity)
	if err != nil {
		return out, err
	}
	defer src.close()
	dst, err := m.parent(evidence.Destination, evidence.DestinationParentIdentity)
	if err != nil {
		return out, err
	}
	defer dst.close()
	source, err := winOpenAt(src.parent, path.Base(evidence.Path), windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return out, err
	}
	defer source.Close()
	sourceMD, sourceLinks, sourceErr := winMeta(source)
	if sourceErr != nil || sourceLinks != 1 || sourceMD != evidence.Expected.Version() {
		return out, stale()
	}
	if err = errors.Join(flushWinDir(src.parent), flushWinDir(dst.parent), flushWinDir(m.quarantine.file)); err != nil {
		return out, err
	}
	f, err := winOpenAt(m.quarantine.file, id, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.DELETE, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_WRITE_THROUGH|windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return out, err
	}
	md, links, metaErr := winMeta(f)
	if metaErr != nil || links != 2 || !winSameContent(md, *evidence.DestinationExpected) || md.Identity != before.Quarantine.Metadata.Identity || !winQuarantineLinkMatches(m.quarantine, md.Identity) {
		_ = f.Close()
		return out, errors.New("private atomic backup identity or link count changed")
	}
	fresh, err := m.inspectUnresolvedLocked(ctx)
	if err != nil {
		_ = f.Close()
		return out, err
	}
	var confirmed *PendingMutation
	for i := range fresh {
		if fresh[i].Outcome.ID == id {
			confirmed = &fresh[i]
			break
		}
	}
	if confirmed == nil || confirmed.ObservationSHA256 != digest || confirmed.AtomicReplacement != "backup_linked_destination_present" {
		_ = f.Close()
		return out, errors.New("atomic backup observation changed; inspect again")
	}
	if err = ctx.Err(); err != nil {
		_ = f.Close()
		return out, err
	}
	// POSIX disposition removes only the exact opened link on close even
	// with compatible reader handles alive. Never fall back to a delayed
	// delete-pending operation or clear the file's READONLY attribute.
	const fileDispositionDelete = 0x00000001
	const fileDispositionPosixSemantics = 0x00000002
	flags := uint32(fileDispositionDelete | fileDispositionPosixSemantics)
	if !m.rootValid() || !m.quarantineValid() {
		_ = f.Close()
		return out, stale()
	}
	if err = windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags))); err != nil {
		_ = f.Close()
		m.poisoned = true
		return out, errors.Join(journal.ErrUnresolved, err)
	}
	if err = errors.Join(f.Close(), flushWinDir(dst.parent), flushWinDir(m.quarantine.file)); err != nil {
		m.poisoned = true
		return out, err
	}
	// Once the backup link is removed, finish verification and durable
	// acknowledgement even if the caller cancels. Cancellation before the
	// disposition above still prevents the destructive step.
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer finishCancel()
	after, err := m.inspectUnresolvedLocked(finishCtx)
	if err != nil {
		m.poisoned = true
		return out, err
	}
	for i := range after {
		if after[i].Outcome.ID == id {
			out = after[i]
			break
		}
	}
	postDiscardState := out.AtomicReplacement == "backup_discarded_destination_unchanged" ||
		(len(out.Phases) == 1 && out.AtomicReplacement == "pre_backup_observed")
	if out.Outcome.ID != id || !postDiscardState || out.Quarantine == nil || out.Quarantine.Status != "missing" || out.Destination == nil || out.Destination.LinkCount != 1 || out.Source.Status != "present" || out.Source.Metadata == nil || out.Source.Metadata.Version() != evidence.Expected.Version() {
		m.poisoned = true
		return PendingMutation{}, errors.New("backup link was removed but destination/source verification did not converge; offline review required")
	}
	if err = m.ackAtomicReplacementLocked(finishCtx, out, evidence, strings.TrimSpace(note)); err != nil {
		m.poisoned = true
		return out, errors.Join(journal.ErrUnresolved, err)
	}
	return out, nil
}

// A generic acknowledgement must never reopen the authority over a live
// duplicate quarantine link or contradictory publication evidence. Only a
// coherent single-link layout can be acknowledged. This is an operator's
// uncertain-outcome record, NOT an inferred successful rename.
func (m *Mutator) ackAtomicReplacementLocked(ctx context.Context, item PendingMutation, facts recoveryEvidence, note string) error {
	return m.withAtomicRecoveryLayoutLocked(ctx, item, facts, func() error {
		return m.log.AcknowledgeUncertain(ctx, item.Outcome.ID, item.ObservationSHA256, note)
	})
}

// Keep the verified live handles until the durable journal transaction ends.
// The callback is restricted to the original reviewed journal operation.
func (m *Mutator) withAtomicRecoveryLayoutLocked(ctx context.Context, item PendingMutation, facts recoveryEvidence, apply func() error) error {
	if m.recoveryRequired || m.poisoned || len(m.writers) != 0 || !m.rootValid() || !m.quarantineValid() {
		return journal.ErrUnresolved
	}
	switch item.AtomicReplacement {
	case "pre_backup_observed", "backup_discarded_destination_unchanged", "atomic_publication_observed_unconfirmed", "published_receipt_requires_review", atomicPublishedFinalizable:
	default:
		return errors.New("NTFS replacement requires coherent single-link evidence; use discard-atomic-backup for a verified duplicate link")
	}
	src, err := m.parent(facts.Path, facts.ParentIdentity)
	if err != nil {
		return err
	}
	defer src.close()
	dst, err := m.parent(facts.Destination, facts.DestinationParentIdentity)
	if err != nil {
		return err
	}
	defer dst.close()
	// Share-read-only opens pin the existing files against ordinary writes
	// and deletion. The private authority lease excludes another connector.
	var pins []*os.File
	defer func() {
		for _, f := range pins {
			_ = f.Close()
		}
	}()
	pin := func(parent *os.File, name string, ob *Observation) error {
		if ob == nil {
			return journal.ErrUnresolved
		}
		if ob.Status == "missing" && ob.Metadata == nil && ob.LinkCount == 0 {
			if _, err := winLookupAt(parent, name); !errors.Is(err, fs.ErrNotExist) {
				return stale()
			}
			return nil
		}
		if ob.Status != "present" || ob.Metadata == nil || ob.LinkCount != 1 {
			return journal.ErrUnresolved
		}
		f, err := winOpenAt(parent, name, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
		if err != nil {
			return err
		}
		pins = append(pins, f)
		md, links, err := winMeta(f)
		if err != nil || links != 1 || md != ob.Metadata.Version() {
			return stale()
		}
		return nil
	}
	if err = pin(src.parent, path.Base(facts.Path), &item.Source); err != nil {
		return err
	}
	if err = pin(dst.parent, path.Base(facts.Destination), item.Destination); err != nil {
		return err
	}
	if err = pin(m.quarantine.file, item.Outcome.ID, item.Quarantine); err != nil {
		return err
	}
	if err = errors.Join(flushWinDir(src.parent), flushWinDir(dst.parent), flushWinDir(m.quarantine.file)); err != nil {
		return err
	}
	// Reinspect after obtaining all handles and directory durability barriers.
	// An absent name cannot be exclusively locked by this contract; privileged
	// noncooperative local actors are not covered by the authority lease.
	fresh, err := m.inspectUnresolvedLocked(ctx)
	if err != nil {
		return err
	}
	for _, current := range fresh {
		if current.Outcome.ID != item.Outcome.ID {
			continue
		}
		if current.ObservationSHA256 != item.ObservationSHA256 || current.AtomicReplacement != item.AtomicReplacement || !m.rootValid() || !m.quarantineValid() {
			return errors.New("NTFS replacement observation changed; inspect again")
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		return apply()
	}
	return journal.ErrUnresolved
}

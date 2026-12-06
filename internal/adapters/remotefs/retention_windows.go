//go:build windows

package remotefs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"unsafe"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

func (m *Mutator) retainedNames() ([]string, error) {
	f, c, err := m.quarantine.open(".", winDirAccess, winShareAll, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	defer c.close()
	names, err := f.Readdirnames(maxRetainedInspectionEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(names) > maxRetainedInspectionEntries {
		return nil, errors.New("retained inventory exceeds limit; independent inspection required")
	}
	sort.Strings(names)
	return names, nil
}
func (m *Mutator) openRetainedAccess(id string, access, options uint32) (*os.File, p.MountMetadata, error) {
	var md p.MountMetadata
	if !validUUID(id) || !m.quarantineValid() {
		return nil, md, fs.ErrInvalid
	}
	f, err := winOpenAt(m.quarantine.file, id, access, windows.FILE_SHARE_READ, windows.FILE_OPEN, options)
	if err != nil {
		return nil, md, err
	}
	md, n, err := winMeta(f)
	if err != nil || n != 1 || (md.Kind != "file" && md.Kind != "directory") {
		f.Close()
		return nil, md, fs.ErrPermission
	}
	return f, md, nil
}
func (m *Mutator) openRetained(id string, mutate bool) (*os.File, p.MountMetadata, error) {
	access := uint32(windows.FILE_GENERIC_READ)
	options := uint32(0)
	if mutate {
		access |= windows.DELETE | windows.FILE_GENERIC_WRITE
		options = windows.FILE_WRITE_THROUGH
	}
	return m.openRetainedAccess(id, access, options)
}

func winClearReadonlyForDelete(f *os.File) error {
	basic, err := winBasicInfo(f)
	if err != nil {
		return err
	}
	if basic.Attributes&windows.FILE_ATTRIBUTE_READONLY == 0 {
		return nil
	}
	next, err := readonlyAttributes(basic.Attributes, false)
	if err != nil {
		return err
	}
	update := winBasic{Attributes: next}
	return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&update)), uint32(unsafe.Sizeof(update)))
}

// winDeleteHandle marks an already-pinned NTFS handle for deletion using
// FileDispositionInformationEx (DELETE | POSIX_SEMANTICS), allowing safe
// cleanup of readonly retained objects without pathname unlink or recursion.
func winDeleteHandle(f *os.File, regularFile bool) error {
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	err := windows.NtSetInformationFile(
		windows.Handle(f.Fd()),
		&windows.IO_STATUS_BLOCK{},
		(*byte)(unsafe.Pointer(&flags)),
		uint32(unsafe.Sizeof(flags)),
		windows.FileDispositionInformationEx,
	)
	if err == nil {
		return nil
	}
	if errors.Is(err, windows.STATUS_INVALID_PARAMETER) || errors.Is(err, windows.STATUS_NOT_SUPPORTED) ||
		errors.Is(err, windows.STATUS_INVALID_INFO_CLASS) || errors.Is(err, windows.STATUS_CANNOT_DELETE) {
		if regularFile {
			_ = winClearReadonlyForDelete(f)
		}
		flags = windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS
		err2 := windows.NtSetInformationFile(
			windows.Handle(f.Fd()),
			&windows.IO_STATUS_BLOCK{},
			(*byte)(unsafe.Pointer(&flags)),
			uint32(unsafe.Sizeof(flags)),
			windows.FileDispositionInformationEx,
		)
		if err2 == nil {
			return nil
		}
		if errors.Is(err2, windows.STATUS_INVALID_INFO_CLASS) || errors.Is(err2, windows.STATUS_NOT_SUPPORTED) {
			flag := byte(1)
			return windows.NtSetInformationFile(windows.Handle(f.Fd()), &windows.IO_STATUS_BLOCK{}, &flag, 1, windows.FileDispositionInformation)
		}
		return err2
	}
	return err
}

func (m *Mutator) purgeCommittedWinQuarantineEntry(ctx context.Context, entryID string) bool {
	expected, ok := m.retainedCommittedExpected(ctx, entryID)
	if !ok || m.identityUsedByActiveWriter(expected.Identity) {
		return false
	}
	f, md, err := m.openRetainedAccess(entryID, windows.FILE_GENERIC_READ|windows.DELETE|windows.FILE_WRITE_ATTRIBUTES, windows.FILE_WRITE_THROUGH)
	if err != nil {
		return false
	}
	if !retainedMatchesExpected(md, expected) || m.identityUsedByActiveWriter(md.Identity) {
		_ = f.Close()
		return false
	}
	if md.Kind == "directory" {
		names, readErr := f.Readdirnames(1)
		if len(names) != 0 || (readErr != nil && !errors.Is(readErr, io.EOF)) {
			_ = f.Close()
			return false
		}
	}
	if !m.retainedCurrent(f, md) {
		_ = f.Close()
		return false
	}
	if err = winDeleteHandle(f, md.Kind == "file"); err != nil {
		_ = f.Close()
		return false
	}
	if err = f.Close(); err != nil {
		return false
	}
	return true
}
func (m *Mutator) retainedCurrent(f *os.File, md p.MountMetadata) bool {
	actual, n, err := winMeta(f)
	return err == nil && n == 1 && actual == md && m.rootValid() && m.quarantineValid()
}
func (m *Mutator) readRetained(ctx context.Context, id string) (p.MountMetadata, string, error) {
	f, md, err := m.openRetained(id, false)
	if err != nil {
		return md, "", err
	}
	defer f.Close()
	sum, err := retainedContent(ctx, f, md)
	if err != nil {
		return md, "", err
	}
	if !m.retainedCurrent(f, md) {
		return md, "", stale()
	}
	return md, sum, nil
}
func (m *Mutator) retainedDestination(name string) (string, error) {
	c, err := m.root.parent(name)
	if err != nil {
		return "", err
	}
	defer c.close()
	md, _, err := winMeta(c.parent)
	if err != nil {
		return "", err
	}
	if _, err = winLookupAt(c.parent, path.Base(name)); !errors.Is(err, fs.ErrNotExist) {
		return "", errors.New("restore destination must not exist")
	}
	if !m.rootValid() {
		return "", stale()
	}
	return md.Identity, nil
}
func (m *Mutator) applyRetained(ctx context.Context, plan RetainedPlan) (journal.State, string) {
	reject := func(code string) (journal.State, string) { return journal.Rejected, code }
	unknown := func() (journal.State, string) { return journal.Ambiguous, p.CodeMutationUnresolved }
	var f *os.File
	var md p.MountMetadata
	var err error
	writableHandle := false
	if plan.Destination == "" {
		// Purge must succeed even on readonly retained objects without
		// requesting FILE_WRITE_DATA.
		f, md, err = m.openRetainedAccess(plan.ID, windows.FILE_GENERIC_READ|windows.DELETE|windows.FILE_WRITE_ATTRIBUTES, windows.FILE_WRITE_THROUGH)
	} else {
		f, md, err = m.openRetained(plan.ID, true)
		writableHandle = err == nil
		if errors.Is(err, fs.ErrPermission) {
			f, md, err = m.openRetainedAccess(plan.ID, windows.FILE_GENERIC_READ|windows.DELETE, windows.FILE_WRITE_THROUGH)
		}
	}
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer f.Close()
	sum, err := retainedContent(ctx, f, md)
	if err != nil || md != plan.Metadata || sum != plan.ContentSHA256 || !m.retainedCurrent(f, md) {
		return reject(p.CodeVersionConflict)
	}
	if err = flushWinDir(m.quarantine.file); err != nil {
		return reject(p.CodePermissionDenied)
	}
	if ctx.Err() != nil {
		return reject(p.CodeRequestTimeout)
	}
	if plan.Destination != "" {
		c, err := m.parent(plan.Destination, plan.DestinationParentIdentity)
		if err != nil {
			return reject(rejectionCode(err))
		}
		defer c.close()
		if err = flushWinDir(c.parent); err != nil {
			return reject(p.CodePermissionDenied)
		}
		if _, err = winLookupAt(c.parent, path.Base(plan.Destination)); !errors.Is(err, fs.ErrNotExist) {
			return reject(p.CodeVersionConflict)
		}
		if !m.retainedCurrent(f, md) || ctx.Err() != nil {
			return reject(p.CodeVersionConflict)
		}
		if err = winRename(f, c.parent, path.Base(plan.Destination)); errors.Is(err, fs.ErrExist) {
			return reject(p.CodeVersionConflict)
		} else if err != nil {
			return unknown()
		}
		var syncErr error
		if writableHandle {
			syncErr = f.Sync()
		}
		if err = errors.Join(syncErr, f.Close(), flushWinDir(c.parent), flushWinDir(m.quarantine.file)); err != nil {
			return unknown()
		}
		got, err := winLookupAt(c.parent, path.Base(plan.Destination))
		if err != nil || !winSameContent(got, md) {
			return unknown()
		}
	} else {
		if !m.retainedCurrent(f, md) || ctx.Err() != nil {
			return reject(p.CodeVersionConflict)
		}
		// Mark the exact NTFS handle for deletion using FileDispositionInfoEx
		// (DELETE | POSIX_SEMANTICS). No pathname unlink and no recursive
		// removal; an unexpected nonempty directory fails.
		if err = winDeleteHandle(f, md.Kind == "file"); err != nil {
			return unknown()
		}
		if err = errors.Join(f.Close(), flushWinDir(m.quarantine.file)); err != nil {
			return unknown()
		}
	}
	if _, err = winLookupAt(m.quarantine.file, plan.ID); !errors.Is(err, fs.ErrNotExist) || !m.rootValid() || !m.quarantineValid() {
		return unknown()
	}
	return journal.Committed, ""
}

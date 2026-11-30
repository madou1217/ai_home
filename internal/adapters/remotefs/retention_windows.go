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
func (m *Mutator) openRetained(id string, mutate bool) (*os.File, p.MountMetadata, error) {
	var md p.MountMetadata
	if !validUUID(id) || !m.quarantineValid() {
		return nil, md, fs.ErrInvalid
	}
	access := uint32(windows.FILE_GENERIC_READ)
	if mutate {
		access |= windows.DELETE | windows.FILE_GENERIC_WRITE
	}
	options := uint32(0)
	if mutate {
		options = windows.FILE_WRITE_THROUGH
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
	f, md, err := m.openRetained(plan.ID, true)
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
		if err = errors.Join(f.Sync(), f.Close(), flushWinDir(c.parent), flushWinDir(m.quarantine.file)); err != nil {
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
		// Mark the exact NTFS handle for deletion. No pathname unlink and
		// no recursive removal; an unexpected nonempty directory fails.
		flag := byte(1)
		err = windows.NtSetInformationFile(windows.Handle(f.Fd()), &windows.IO_STATUS_BLOCK{}, &flag, 1, windows.FileDispositionInformation)
		if err != nil {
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

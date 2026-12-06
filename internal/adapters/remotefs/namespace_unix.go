//go:build darwin || linux

package remotefs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// dirExactEntryPresence checks exact case-sensitive directory entry spellings
// inside an already-pinned directory root without following symlinks.
func dirExactEntryPresence(parent *os.Root, a, b string) (hasA, hasB bool, err error) {
	d, err := parent.Open(".")
	if err != nil {
		return false, false, err
	}
	defer d.Close()
	for {
		names, readErr := d.Readdirnames(1024)
		for _, n := range names {
			if n == a {
				hasA = true
			}
			if n == b {
				hasB = true
			}
			if hasA && hasB {
				return true, true, nil
			}
		}
		if errors.Is(readErr, io.EOF) {
			return hasA, hasB, nil
		}
		if readErr != nil {
			return false, false, readErr
		}
	}
}

// Namespace operations use pinned parent descriptors, typed unlink and
// atomic no-replace rename. POSIX has no compare-inode-and-unlink syscall;
// checks cannot exclude races with independent local processes. This
// authority-local prototype must not be remotely enabled on that basis.
func (m *Mutator) namespace(ctx context.Context, r p.MutationRequest, parent *os.Root, name string, parentStillCurrent func() bool) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	ambiguous := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	info, err := parent.Lstat(name)
	if err != nil {
		return reject(rejectionCode(err))
	}
	if mountMetadata(info) != *r.Expected {
		return reject(p.CodeVersionConflict)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return m.symlinkNamespace(ctx, r, parent, name, info, parentStillCurrent)
	}
	if (!info.Mode().IsRegular() && !info.IsDir()) || (r.Operation == p.MutationUnlink && !info.Mode().IsRegular()) || (r.Operation == p.MutationRmdir && !info.IsDir()) {
		return reject(p.CodeVersionConflict)
	}
	// The original file descriptor is used for postcondition checks; opening
	// without following the final symlink prevents substitution at open time.
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if info.IsDir() {
		flags |= syscall.O_DIRECTORY
	}
	object, err := parent.OpenFile(name, flags, 0)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer object.Close()
	actual, err := object.Stat()
	if err != nil || !os.SameFile(info, actual) || mountMetadata(actual) != *r.Expected {
		return reject(p.CodeVersionConflict)
	}
	srcDir, err := parent.Open(".")
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer srcDir.Close()
	sourceCurrent := func() bool {
		current, err := parent.Lstat(name)
		return err == nil && os.SameFile(info, current) && mountMetadata(current) == *r.Expected && parentStillCurrent()
	}
	if r.Operation == p.MutationRename {
		destRoot, err := m.root.OpenRoot(path.Dir(r.Destination))
		if err != nil {
			return reject(rejectionCode(err))
		}
		defer destRoot.Close()
		destInfo, err := destRoot.Stat(".")
		if err != nil {
			return reject(rejectionCode(err))
		}
		if fileIdentity(destInfo) != r.DestinationParentIdentity {
			return reject(p.CodeStaleHandle)
		}
		destCurrent := func() bool {
			now, err := m.root.Stat(path.Dir(r.Destination))
			return m.rootValid() && err == nil && os.SameFile(destInfo, now)
		}
		destName := path.Base(r.Destination)
		if r.DestinationExpected != nil {
			if r.ReplaceMode == p.ReplaceRetainedStaged {
				return reject(p.CodeUnsupportedOperation)
			}
			return m.replace(ctx, r, parent, name, srcDir, object, sourceCurrent, destRoot, destName, destCurrent)
		}
		caseOnlyRename := false
		if existingDest, err := destRoot.Lstat(destName); err == nil {
			srcDirInfo, sErr := srcDir.Stat()
			singleLink := info.IsDir()
			if !singleLink {
				st, ok := info.Sys().(*syscall.Stat_t)
				singleLink = ok && st.Nlink == 1
			}
			if sErr == nil && r.ParentIdentity == r.DestinationParentIdentity && os.SameFile(srcDirInfo, destInfo) &&
				name != destName && strings.EqualFold(name, destName) && os.SameFile(info, existingDest) && singleLink {
				hasSrc, hasDst, scanErr := dirExactEntryPresence(parent, name, destName)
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
		dstDir, err := destRoot.Open(".")
		if err != nil {
			return reject(rejectionCode(err))
		}
		defer dstDir.Close()
		if !sourceCurrent() || !destCurrent() {
			return reject(p.CodeVersionConflict)
		}
		err = renameExclusive(int(srcDir.Fd()), name, int(dstDir.Fd()), destName)
		if errors.Is(err, fs.ErrExist) {
			return reject(p.CodeVersionConflict)
		}
		if err != nil {
			return ambiguous()
		}
		if err = errors.Join(srcDir.Sync(), dstDir.Sync()); err != nil {
			return ambiguous()
		}
		if caseOnlyRename {
			hasSrc, hasDst, scanErr := dirExactEntryPresence(parent, name, destName)
			if scanErr != nil || hasSrc || !hasDst {
				return ambiguous()
			}
		} else if _, err := parent.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			return ambiguous()
		}
		moved, err := destRoot.Lstat(destName)
		if err != nil || !os.SameFile(info, moved) || !parentStillCurrent() || !destCurrent() {
			return ambiguous()
		}
		md := mountMetadata(moved)
		out := result(r, journal.Committed, "")
		out.Metadata = &md
		return out
	}
	// Explicitly reject directories with entries before attempting rmdir.
	if r.Operation == p.MutationRmdir {
		names, err := object.Readdirnames(1)
		if len(names) > 0 {
			return reject("directory_not_empty")
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return reject(rejectionCode(err))
		}
	}
	if !sourceCurrent() {
		return reject(p.CodeVersionConflict)
	}
	qDir, err := m.reserveQuarantine(ctx, r.ID, info)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer qDir.Close()
	if !sourceCurrent() {
		return reject(p.CodeVersionConflict)
	}
	if err = m.holdQuarantine(r.ID, srcDir, name, qDir, info); err != nil {
		return ambiguous()
	}
	if _, err := parent.Lstat(name); !errors.Is(err, fs.ErrNotExist) || !parentStillCurrent() {
		return ambiguous()
	}
	if r.Operation == p.MutationRmdir {
		// A local process may have inserted entries since the first check.
		// The directory is preserved in quarantine, never recursively deleted.
		d, err := m.quarantine.Open(r.ID)
		if err != nil {
			return ambiguous()
		}
		names, readErr := d.Readdirnames(1)
		closeErr := d.Close()
		if len(names) > 0 || (!errors.Is(readErr, io.EOF) && readErr != nil) || closeErr != nil {
			return ambiguous()
		}
	}

	return result(r, journal.Committed, "")
}

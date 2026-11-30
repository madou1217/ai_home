//go:build darwin || linux

package remotefs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

// Namespace operations use pinned parent descriptors, typed unlink and
// atomic no-replace rename. POSIX has no compare-inode-and-unlink syscall;
// checks cannot exclude races with independent local processes. This
// authority-local prototype must not be remotely enabled on that basis.
func (m *Mutator) namespace(r p.MutationRequest, parent *os.Root, name string, parentStillCurrent func() bool) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	ambiguous := func() p.MutationResult { return result(r, journal.Ambiguous, "mutation_outcome_uncertain") }
	info, err := parent.Lstat(name)
	if err != nil {
		return reject(rejectionCode(err))
	}
	if mountMetadata(info) != *r.Expected {
		return reject(p.CodeVersionConflict)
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
			return m.replace(r, parent, name, srcDir, object, sourceCurrent, destRoot, destName, destCurrent)
		}
		if _, err := destRoot.Lstat(destName); err == nil {
			return reject(p.CodeVersionConflict)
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
		if _, err := parent.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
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
	unlinkFlags := 0
	if r.Operation == p.MutationRmdir {
		unlinkFlags = unix.AT_REMOVEDIR
	}
	err = unix.Unlinkat(int(srcDir.Fd()), name, unlinkFlags)
	if errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST) {
		return reject("directory_not_empty")
	}
	if err != nil {
		return ambiguous()
	}
	if err = srcDir.Sync(); err != nil {
		return ambiguous()
	}
	if _, err := parent.Lstat(name); !errors.Is(err, fs.ErrNotExist) || !parentStillCurrent() {
		return ambiguous()
	}
	after, err := object.Stat()
	if err != nil || !os.SameFile(info, after) {
		return ambiguous()
	}
	if r.Operation == p.MutationUnlink {
		beforeStat, ok := actual.Sys().(*syscall.Stat_t)
		afterStat, okAfter := after.Sys().(*syscall.Stat_t)
		if !ok || !okAfter || beforeStat.Nlink == 0 || afterStat.Nlink != beforeStat.Nlink-1 {
			return ambiguous()
		}
	}
	return result(r, journal.Committed, "")
}

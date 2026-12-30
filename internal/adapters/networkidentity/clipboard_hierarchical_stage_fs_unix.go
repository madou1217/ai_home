//go:build darwin || linux

package networkidentity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// All child I/O is relative to retained directory descriptors. A path/parent
// replacement must not redirect a create into an unrelated tree. No symlink,
// FIFO, hard-linked file, ambient directory or inherited ACL is accepted.
func hierarchicalStageOpenDir(root *os.File, parts []string, create bool) (result *os.File, err error) {
	fd, e := unix.Openat(int(root.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	current := os.NewFile(uintptr(fd), root.Name())
	defer func() {
		if err != nil {
			err = errors.Join(err, current.Close())
			result = nil
		}
	}()
	if e = hierarchicalStagePrivateDir(current); e != nil {
		return nil, e
	}
	for _, name := range parts {
		if !hierarchicalStageComponent(name) {
			return nil, ErrClipboardHierarchicalStage
		}
		if create {
			e = unix.Mkdirat(int(current.Fd()), name, 0700)
			if e != nil && !errors.Is(e, unix.EEXIST) {
				return nil, e
			}
			if e == nil {
				if e = current.Sync(); e != nil {
					return nil, e
				}
			}
		}
		next, e := unix.Openat(int(current.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if e != nil {
			return nil, e
		}
		f := os.NewFile(uintptr(next), filepath.Join(current.Name(), name))
		e = errors.Join(hierarchicalStagePrivateDir(f), current.Close())
		current = f
		if e != nil {
			return nil, e
		}
	}
	return current, nil
}

func hierarchicalStageComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00\r\n")
}

func hierarchicalStagePrivateDir(f *os.File) error {
	i, e := f.Stat()
	if e != nil {
		return e
	}
	return errors.Join(validatePrivate(f.Name(), i, true), backupPrivateHandle(f, true))
}

func hierarchicalStageOpenFile(dir *os.File, name string, create bool) (*os.File, error) {
	if !hierarchicalStageComponent(name) {
		return nil, ErrClipboardHierarchicalStage
	}
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	if create {
		flags = unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	}
	fd, e := unix.Openat(int(dir.Fd()), name, flags, 0600)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name))
	if e = validateArchiveFileHandle(f); e != nil {
		return nil, errors.Join(e, f.Close())
	}
	return f, nil
}

func hierarchicalStageCreateRoot(path string) (result *archiveDirectory, err error) {
	parentPath := filepath.Dir(path)
	canonical, e := filepath.EvalSymlinks(parentPath)
	if e != nil || canonical != parentPath {
		return nil, ErrClipboardHierarchicalStage
	}
	expected, e := os.Lstat(parentPath)
	if e != nil {
		return nil, e
	}
	parent, e := openArchiveReadHandle(parentPath)
	if e != nil {
		return nil, e
	}
	defer func() {
		err = errors.Join(err, parent.Close())
		if err != nil && result != nil {
			err = errors.Join(err, result.lease.Close())
			result = nil
		}
	}()
	actual, e := parent.Stat()
	if e != nil || !os.SameFile(expected, actual) {
		return nil, ErrClipboardHierarchicalStage
	}
	if e = hierarchicalStagePrivateDir(parent); e != nil {
		return nil, e
	}
	if e = unix.Mkdirat(int(parent.Fd()), filepath.Base(path), 0700); e != nil {
		return nil, e // Fresh-only: even an empty pre-existing root is refused.
	}
	if e = parent.Sync(); e != nil {
		return nil, e
	}
	fd, e := hierarchicalStageOpenDir(parent, []string{filepath.Base(path)}, false)
	if e != nil {
		return nil, e
	}
	info, statErr := fd.Stat()
	if e = errors.Join(statErr, fd.Close()); e != nil {
		return nil, e
	}
	lease, e := acquireLease(path, info)
	if e != nil {
		return nil, e
	}
	result = &archiveDirectory{path: path, info: info, lease: lease}
	if e = errors.Join(result.validate(), backupPrivateHandle(lease, true)); e != nil {
		return result, e
	}
	return result, nil
}

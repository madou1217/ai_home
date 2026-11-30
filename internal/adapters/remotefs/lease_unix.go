//go:build darwin || linux

package remotefs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// The root is exclusively locked; each ancestor is shared-locked. Siblings
// may coexist, but a parent and child cannot both become live authorities.
// Locks are advisory and cover cooperating upgraded local processes only.
var ErrAuthorityBusy = errors.New("remote filesystem authority already has a writer")

type leaseDirectory struct {
	path string
	file *os.File
	info os.FileInfo
}
type authorityLease struct {
	root *os.File
	dirs []leaseDirectory
}

func (l *authorityLease) Close() error {
	var err error
	for i := len(l.dirs) - 1; i >= 0; i-- {
		err = errors.Join(err, l.dirs[i].file.Close())
	}
	l.dirs = nil
	l.root = nil
	return err
}
func (l *authorityLease) valid() bool {
	if l == nil || l.root == nil || len(l.dirs) == 0 {
		return false
	}
	for _, d := range l.dirs {
		current, err := os.Lstat(d.path)
		if err != nil || !current.IsDir() || !os.SameFile(current, d.info) {
			return false
		}
	}
	return true
}
func acquireAuthorityLease(root *os.Root, expected os.FileInfo) (*authorityLease, error) {
	l := &authorityLease{}
	success := false
	defer func() {
		if !success {
			_ = l.Close()
		}
	}()
	// Take locks top-down, never wait while holding a partial chain.
	names := []string{root.Name()}
	for n := filepath.Dir(root.Name()); n != names[len(names)-1]; n = filepath.Dir(n) {
		if len(names) >= 128 {
			return nil, errors.New("authority ancestry too deep")
		}
		names = append(names, n)
	}
	for i := len(names) - 1; i >= 0; i-- {
		n := names[i]
		flags := unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		fd, err := unix.Open(n, flags, 0)
		if err != nil {
			return nil, err
		}
		f := os.NewFile(uintptr(fd), n)
		info, err := f.Stat()
		if err != nil || !info.IsDir() || (i == 0 && !os.SameFile(info, expected)) {
			f.Close()
			return nil, fmt.Errorf("cannot pin authority lease directory")
		}
		lock := unix.LOCK_SH
		if i == 0 {
			lock = unix.LOCK_EX
		}
		if err = unix.Flock(fd, lock|unix.LOCK_NB); err != nil {
			f.Close()
			if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
				return nil, ErrAuthorityBusy
			}
			return nil, fmt.Errorf("acquire authority lease: %w", err)
		}
		l.dirs = append(l.dirs, leaseDirectory{path: n, file: f, info: info})
		if i == 0 {
			l.root = f
		}
	}
	if !l.valid() {
		return nil, stale()
	}
	success = true
	return l, nil
}

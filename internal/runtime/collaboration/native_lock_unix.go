//go:build darwin || linux

package collaboration

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func (s *Store) lockNative(m Member) (*os.File, error) {
	path := filepath.Join(s.room, m.ID+".native.lock")
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		f.Close()
		return nil, errors.New("invalid native session lock")
	}
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, errors.New("membership already has a live native endpoint")
		}
		return nil, err
	}
	return f, nil
}

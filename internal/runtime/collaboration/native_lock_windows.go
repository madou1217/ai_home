//go:build windows

package collaboration

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func (s *Store) lockNative(m Member) (*os.File, error) {
	path := filepath.Join(s.room, m.ID+".native.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("invalid native session lock")
	}
	var overlapped windows.Overlapped
	err = windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		&overlapped,
	)
	if err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, errors.New("membership already has a live native endpoint")
		}
		return nil, err
	}
	return f, nil
}

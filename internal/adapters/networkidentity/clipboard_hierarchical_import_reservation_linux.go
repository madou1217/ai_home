//go:build linux

package networkidentity

import (
	"errors"
	"math"
	"os"

	"golang.org/x/sys/unix"
)

func openHierarchicalImportReservationFile(dir *os.File, name string) (*os.File, error) {
	if !hierarchicalStageComponent(name) {
		return nil, ErrClipboardHierarchicalImportReservation
	}
	fd, e := unix.Openat(int(dir.Fd()), name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0600)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), dir.Name()+"/"+name)
	return f, validateArchiveFileHandle(f)
}
func allocateHierarchicalImportFile(f *os.File, n int64) (hierarchicalImportBacking, error) {
	if e := unix.Fallocate(int(f.Fd()), unix.FALLOC_FL_KEEP_SIZE, 0, n); e != nil {
		return hierarchicalImportBacking{}, e
	}
	return inspectHierarchicalImportBacking(f)
}
func inspectHierarchicalImportBacking(f *os.File) (hierarchicalImportBacking, error) {
	var s unix.Stat_t
	if e := unix.Fstat(int(f.Fd()), &s); e != nil {
		return hierarchicalImportBacking{}, e
	}
	if s.Blocks < 0 || s.Blocks > math.MaxInt64/512 {
		return hierarchicalImportBacking{}, ErrClipboardHierarchicalImportReservation
	}
	return hierarchicalImportBacking{Volume: uint64(s.Dev), FileID: s.Ino, Bytes: s.Blocks * 512, Profile: "linux-fallocate-keep-size-fsync/1"}, nil
}
func syncHierarchicalImportFile(f *os.File) error { return f.Sync() }
func syncHierarchicalImportDirectory(f *os.File) error {
	if e := hierarchicalStagePrivateDir(f); e != nil {
		return e
	}
	return errors.Join(f.Sync(), backupPrivateHandle(f, true))
}

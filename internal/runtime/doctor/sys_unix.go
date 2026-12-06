//go:build !windows

package doctor

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func queryFDLimit() (soft uint64, hard uint64, supported bool, err error) {
	var lim unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &lim); err != nil {
		return 0, 0, true, err
	}
	return lim.Cur, lim.Max, true, nil
}

func queryDiskSpace(path string) (freeBytes uint64, totalBytes uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	bsize := uint64(st.Bsize)
	return uint64(st.Bavail) * bsize, uint64(st.Blocks) * bsize, nil
}

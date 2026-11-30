//go:build darwin || linux

package diskspace

import (
	"golang.org/x/sys/unix"
	"math"
)

func available(path string) (uint64, error) {
	var s unix.Statfs_t
	if e := unix.Statfs(path, &s); e != nil {
		return 0, e
	}
	if s.Bsize <= 0 || uint64(s.Bavail) > math.MaxUint64/uint64(s.Bsize) {
		return 0, ErrInsufficient
	}
	return uint64(s.Bavail) * uint64(s.Bsize), nil
}

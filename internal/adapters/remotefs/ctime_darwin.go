//go:build darwin

package remotefs

import (
	"os"
	"syscall"
)

func changeTimeNS(info os.FileInfo) int64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(stat.Ctimespec.Sec)*1e9 + int64(stat.Ctimespec.Nsec)
	}
	return 0
}

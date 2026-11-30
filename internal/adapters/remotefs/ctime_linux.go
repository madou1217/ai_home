//go:build linux

package remotefs

import (
	"os"
	"syscall"
)

func changeTimeNS(info os.FileInfo) int64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(stat.Ctim.Sec)*1e9 + int64(stat.Ctim.Nsec)
	}
	return 0
}

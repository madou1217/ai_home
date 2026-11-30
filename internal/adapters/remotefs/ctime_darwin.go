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

func accessTimeNS(info os.FileInfo) int64 {
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(s.Atimespec.Sec)*1e9 + int64(s.Atimespec.Nsec)
	}
	return 0
}

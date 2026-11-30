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

func accessTimeNS(info os.FileInfo) int64 {
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(s.Atim.Sec)*1e9 + int64(s.Atim.Nsec)
	}
	return 0
}

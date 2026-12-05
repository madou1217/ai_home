//go:build !windows

package codexruntime

import (
	"os"
	"syscall"
)

func standaloneVolume(path string) (uint64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	return uint64(info.Sys().(*syscall.Stat_t).Dev), nil
}

package codexruntime

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func generationReferencedByKernel(path string) (bool, error) {
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	for _, entry := range procs {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		for _, kind := range []string{"exe", "cwd"} {
			link, err := os.Readlink(filepath.Join(dir, kind))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				// Other users cannot access these user-private generations.
				info, statErr := os.Stat(dir)
				if errors.Is(statErr, os.ErrNotExist) {
					break
				}
				if statErr == nil && info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
					break
				}
				return false, err
			}
			if link == path || strings.HasPrefix(link, path+string(filepath.Separator)) {
				return true, nil
			}
		}
	}
	return false, nil
}

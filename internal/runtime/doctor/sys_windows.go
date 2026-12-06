//go:build windows

package doctor

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func queryFDLimit() (soft uint64, hard uint64, supported bool, err error) {
	return 0, 0, false, nil
}

func queryDiskSpace(path string) (freeBytes uint64, totalBytes uint64, err error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &free, &total, &totalFree); err != nil {
		return 0, 0, fmt.Errorf("GetDiskFreeSpaceEx %s: %w", path, err)
	}
	return free, total, nil
}

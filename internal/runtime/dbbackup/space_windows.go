//go:build windows

package dbbackup

import (
	"syscall"
	"unsafe"
)

func availableDiskBytes(path string) int64 {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getDiskFreeSpaceEx := kernel32.NewProc("GetDiskFreeSpaceExW")
	p := syscall.StringToUTF16Ptr(path)
	var freeBytesAvailable, totalBytes, totalFreeBytes uint64
	r, _, _ := getDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeBytesAvailable)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFreeBytes)),
	)
	if r == 0 {
		return 0
	}
	return int64(freeBytesAvailable)
}

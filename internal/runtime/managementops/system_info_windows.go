//go:build windows

package managementops

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

type winMemoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func detectPlatformFacts() (family, name, version string, memTotal uint64) {
	family = "windows"
	name = "Windows"
	if v := windows.RtlGetVersion(); v != nil {
		version = fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
		switch {
		case v.MajorVersion >= 10 && v.BuildNumber >= 22000:
			name = fmt.Sprintf("Windows 11 (%s)", version)
		case v.MajorVersion >= 10:
			name = fmt.Sprintf("Windows 10 (%s)", version)
		default:
			name = fmt.Sprintf("Windows %s", version)
		}
	}
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	proc := k32.NewProc("GlobalMemoryStatusEx")
	if proc.Find() == nil {
		var st winMemoryStatusEx
		st.Length = uint32(unsafe.Sizeof(st))
		if r1, _, _ := proc.Call(uintptr(unsafe.Pointer(&st))); r1 != 0 {
			memTotal = st.TotalPhys
		}
	}
	return family, name, version, memTotal
}

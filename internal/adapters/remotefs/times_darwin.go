//go:build darwin

package remotefs

import (
	"io/fs"
	"os"
	"runtime"
	"unsafe"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

const nativeTimePrecision = 1
const nativePartialTimes = true

// setDescriptorTimes updates nanosecond access and/or modification timestamps
// atomically on an open descriptor via Darwin's fsetattrlist(2) syscall
// (the same kernel primitive underlying macOS futimens(2)), supporting
// single-field omission without reopening a pathname or read-modify-write.
func setDescriptorTimes(f *os.File, a, m *int64) (bool, error) {
	if a == nil && m == nil {
		return false, fs.ErrInvalid
	}
	var al unix.Attrlist
	al.Bitmapcount = unix.ATTR_BIT_MAP_COUNT
	var buf [2]unix.Timespec
	n := 0
	// In Darwin attrlist order, ATTR_CMN_MODTIME (0x400) precedes ATTR_CMN_ACCTIME (0x1000).
	if m != nil {
		al.Commonattr |= unix.ATTR_CMN_MODTIME
		buf[n] = unix.NsecToTimespec(*m)
		n++
	}
	if a != nil {
		al.Commonattr |= unix.ATTR_CMN_ACCTIME
		buf[n] = unix.NsecToTimespec(*a)
		n++
	}
	_, _, errno := unix.Syscall6(
		unix.SYS_FSETATTRLIST,
		f.Fd(),
		uintptr(unsafe.Pointer(&al)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(n)*unsafe.Sizeof(buf[0]),
		0,
		0,
	)
	runtime.KeepAlive(f)
	if errno != 0 {
		if errno == unix.ENOSYS || errno == unix.ENOTSUP || errno == unix.EOPNOTSUPP || errno == unix.EINVAL {
			return false, p.NewProtocolError(p.CodeUnsupportedOperation, "fd timestamp updates unavailable on authority kernel or filesystem")
		}
		return true, errno
	}
	return true, nil
}

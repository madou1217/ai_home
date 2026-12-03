//go:build darwin

package networkidentity

import (
	"encoding/binary"
	"os"
	"runtime"
	"unsafe"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"golang.org/x/sys/unix"
)

// Read extended security directly from the already-open vnode. Mode bits
// alone do not constrain macOS ACLs. Conservatively reject any returned
// extended security payload, even an ACL that might only restrict access.
func backupPrivateHandle(f *os.File, dir bool) error {
	var st unix.Stat_t
	if e := unix.Fstat(int(f.Fd()), &st); e != nil {
		return e
	}
	if st.Uid != uint32(os.Geteuid()) || (!dir && st.Nlink != 1) {
		return wire.ErrBackupCheckpoint
	}
	a := unix.Attrlist{Bitmapcount: 5, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	var buf [4096]byte
	_, _, errno := unix.Syscall6(unix.SYS_FGETATTRLIST, f.Fd(), uintptr(unsafe.Pointer(&a)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	runtime.KeepAlive(f)
	runtime.KeepAlive(&a)
	runtime.KeepAlive(&buf)
	if errno != 0 {
		return errno
	}
	// getattrlist returns a 4-byte length and one 8-byte attrreference.
	// A length-zero security attribute is the only accepted representation.
	if binary.NativeEndian.Uint32(buf[:4]) != 12 || binary.NativeEndian.Uint32(buf[8:12]) != 0 {
		return wire.ErrBackupCheckpoint
	}
	return nil
}

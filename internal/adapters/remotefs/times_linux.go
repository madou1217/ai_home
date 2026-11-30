//go:build linux

package remotefs

import (
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
	"os"
)

const nativeTimePrecision = 1
const nativePartialTimes = true

func setDescriptorTimes(f *os.File, a, m *int64) (bool, error) {
	ts := []unix.Timespec{{Nsec: unix.UTIME_OMIT}, {Nsec: unix.UTIME_OMIT}}
	if a != nil {
		ts[0] = unix.NsecToTimespec(*a)
	}
	if m != nil {
		ts[1] = unix.NsecToTimespec(*m)
	}
	// Linux >=5.8: operate on the exact fd, never reopen a pathname.
	err := unix.UtimesNanoAt(int(f.Fd()), "", ts, unix.AT_EMPTY_PATH)
	if err == unix.ENOSYS || err == unix.EINVAL || err == unix.EOPNOTSUPP {
		return false, p.NewProtocolError(p.CodeUnsupportedOperation, "fd timestamp updates unavailable on authority kernel or filesystem")
	}
	return true, err
}

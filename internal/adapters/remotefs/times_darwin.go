//go:build darwin

package remotefs

import (
	"os"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

const nativeTimePrecision = 1000
const nativePartialTimes = false

func setDescriptorTimes(f *os.File, a, m *int64) (bool, error) {
	// Darwin's supported Go fd API is futimes (microseconds).
	// It cannot atomically omit one field. Never emulate omission by
	// reading and rewriting another timestamp, even if microsecond-aligned.
	if a == nil || m == nil {
		return false, p.NewProtocolError(p.CodeUnsupportedOperation, "Darwin fd timestamps require an explicit pair")
	}
	return true, unix.Futimes(int(f.Fd()), []unix.Timeval{unix.NsecToTimeval(*a), unix.NsecToTimeval(*m)})
}

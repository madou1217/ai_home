//go:build linux

package networkidentity

import (
	"errors"
	"os"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"golang.org/x/sys/unix"
)

func backupPrivateHandle(f *os.File, dir bool) error {
	var st unix.Stat_t
	if e := unix.Fstat(int(f.Fd()), &st); e != nil {
		return e
	}
	if st.Uid != uint32(os.Geteuid()) || (!dir && st.Nlink != 1) {
		return wire.ErrBackupCheckpoint
	}
	names := []string{"system.posix_acl_access"}
	if dir {
		names = append(names, "system.posix_acl_default")
	}
	for _, name := range names {
		_, e := unix.Fgetxattr(int(f.Fd()), name, nil)
		if !errors.Is(e, unix.ENODATA) {
			if e != nil {
				return e
			}
			return wire.ErrBackupCheckpoint
		}
	}
	return nil
}

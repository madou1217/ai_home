package appsessions

import (
	"errors"
	"time"

	"golang.org/x/sys/unix"
)

// Look up only the registered PID. No ps subprocess, argv scan or helper tree.
func inspectProcess(pid int) (processIdentity, error) {
	rows, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.ENOENT) {
		return processIdentity{}, nil
	}
	if err != nil || len(rows) == 0 {
		return processIdentity{}, err
	}
	p := rows[0].Proc
	if int(p.P_pid) != pid || p.P_stat == 5 { // SZOMB
		return processIdentity{}, nil
	}
	hasTerminal := rows[0].Eproc.Tdev != -1 // NODEV (sys/param.h)
	return processIdentity{
		start:    time.Unix(p.P_starttime.Unix()),
		name:     unix.ByteSliceToString(p.P_comm[:]),
		terminal: &hasTerminal,
	}, nil
}

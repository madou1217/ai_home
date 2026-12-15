package remotedesktop

import (
	"os"

	"golang.org/x/sys/unix"
)

// Status polling needs only the exact process name, not argv or a subprocess.
// Leave the separate stop path on its original checks before signaling anyone.
func moonlightRunningForStatus() bool {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return isLocalMoonlightRunning()
	}
	self, foundSelf := int32(os.Getpid()), false
	for i := range procs {
		p := &procs[i].Proc
		if p.P_pid <= 0 || p.P_stat == 5 { // SZOMB
			continue
		}
		if unix.ByteSliceToString(p.P_comm[:]) == "Moonlight" {
			return true
		}
		foundSelf = foundSelf || p.P_pid == self
	}
	// An empty or incomplete snapshot cannot establish that the client exited.
	if !foundSelf {
		return isLocalMoonlightRunning()
	}
	return false
}

//go:build darwin

package managementops

import (
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
)

func detectPlatformFacts() (family, name, version string, memTotal uint64) {
	family = "macos"
	name = "macOS"
	if out, err := exec.Command("sw_vers", "-productVersion").Output(); err == nil {
		v := strings.TrimSpace(string(out))
		if v != "" {
			version = v
			name = "macOS " + v
		}
	}
	if mem, err := unix.SysctlUint64("hw.memsize"); err == nil {
		memTotal = mem
	}
	return family, name, version, memTotal
}

//go:build !darwin && !linux && !windows

package managementops

import "runtime"

func detectPlatformFacts() (family, name, version string, memTotal uint64) {
	return runtime.GOOS, runtime.GOOS, "", 0
}

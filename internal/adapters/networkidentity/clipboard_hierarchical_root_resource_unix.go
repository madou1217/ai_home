//go:build darwin || linux

package networkidentity

import (
	"math"
	"runtime"

	"golang.org/x/sys/unix"
)

// Peak SELF RSS is deliberately conservative for this offline CLI operation.
// It includes process overhead and earlier work, not only live Go heap bytes.
// This is not a platform durability, task-reservation or OS sandbox proof.
func checkHierarchicalRootResident(limit int64) error {
	if limit <= 0 {
		return ErrClipboardHierarchicalLimit
	}
	var usage unix.Rusage
	if e := unix.Getrusage(unix.RUSAGE_SELF, &usage); e != nil {
		return e
	}
	value := int64(usage.Maxrss)
	if value < 0 {
		return ErrClipboardHierarchicalLimit
	}
	if runtime.GOOS == "linux" {
		if value > math.MaxInt64/1024 {
			return ErrClipboardHierarchicalLimit
		}
		value *= 1024
	}
	if value > limit {
		return ErrClipboardHierarchicalLimit
	}
	return nil
}

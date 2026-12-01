//go:build !darwin && !linux && !windows

package clipboardstore

import "os"

// tryLockStage has no safe advisory-lock implementation on this platform.
// Returning an error avoids an unsafe fallback that would let recovery race a
// live publisher.
func tryLockStage(_ *os.File, _ bool) error {
	return errStageLockUnsupported
}

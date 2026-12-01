//go:build !darwin && !linux && !windows

package clipboardstore

import (
	"fmt"
	"os"
)

// renameStreamNoReplace is unsupported on this platform; there is no verified
// no-replace rename primitive, so no fallback to os.Rename is provided.
func renameStreamNoReplace(from, to string) error {
	return fmt.Errorf("clipboardstore: rename %q to %q without replacement: %w", from, to, errStageLockUnsupported)
}

// streamDirectoryIdentity is unsupported on this platform.
func streamDirectoryIdentity(file *os.File) (string, error) {
	return "", fmt.Errorf("clipboardstore: stream directory identity: %w", errStageLockUnsupported)
}

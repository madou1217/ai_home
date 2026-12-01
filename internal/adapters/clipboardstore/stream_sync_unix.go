//go:build darwin || linux

package clipboardstore

import (
	"errors"
	"fmt"
	"os"
)

// syncStreamDirectory requests persistence of directory entries at path on platforms
// where a directory can be opened and fsynced (darwin, linux).
//
// The path is treated as untrusted input for resolution purposes: it is
// Lstat'ed first, then opened, and the opened file descriptor is required to be
// the same directory that was lstat'ed. This checks for a symlink or a raced
// replacement from redirecting the fsync onto an unrelated directory. The
// opened directory must also be private (owner rwx, no group/other bits), so a
// sync never silently blesses a directory that other users can modify.
//
// Sync and Close errors are both reported; neither masks the other.
func syncStreamDirectory(path string) error {
	linkInfo, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("clipboardstore: lstat stream directory %q: %w", path, err)
	}
	if !linkInfo.IsDir() {
		return fmt.Errorf("clipboardstore: stream directory %q is not a directory", path)
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("clipboardstore: open stream directory %q: %w", path, err)
	}

	openedInfo, statErr := f.Stat()
	if statErr != nil {
		return errors.Join(
			fmt.Errorf("clipboardstore: stat stream directory %q: %w", path, statErr),
			f.Close(),
		)
	}
	if !openedInfo.IsDir() {
		return errors.Join(
			fmt.Errorf("clipboardstore: stream directory %q changed to a non-directory", path),
			f.Close(),
		)
	}
	if !os.SameFile(linkInfo, openedInfo) {
		return errors.Join(
			fmt.Errorf("clipboardstore: stream directory %q changed while opening", path),
			f.Close(),
		)
	}
	if perm := openedInfo.Mode().Perm(); perm&0o077 != 0 || perm&0o700 != 0o700 {
		return errors.Join(
			fmt.Errorf("clipboardstore: stream directory %q is not private (mode %#o)", path, perm),
			f.Close(),
		)
	}

	syncErr := f.Sync()
	if syncErr != nil {
		syncErr = fmt.Errorf("clipboardstore: sync stream directory %q: %w", path, syncErr)
	}
	closeErr := f.Close()
	if closeErr != nil {
		closeErr = fmt.Errorf("clipboardstore: close stream directory %q: %w", path, closeErr)
	}
	return errors.Join(syncErr, closeErr)
}

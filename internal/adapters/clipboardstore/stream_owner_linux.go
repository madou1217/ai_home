//go:build linux

package clipboardstore

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// renameStreamNoReplace atomically renames from to to, failing if to already
// exists. RENAME_NOREPLACE prevents clobbering an existing publication target.
func renameStreamNoReplace(from, to string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE); err != nil {
		return fmt.Errorf("clipboardstore: rename %q to %q without replacement: %w", from, to, err)
	}
	return nil
}

// streamDirectoryIdentity returns a stable identity for the directory open at
// file, derived from its device and inode.
func streamDirectoryIdentity(file *os.File) (string, error) {
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("clipboardstore: stat stream directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("clipboardstore: stream directory identity requires a directory, got %s", info.Mode().Type())
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return "", fmt.Errorf("clipboardstore: unsupported file stat for stream directory identity")
	}
	if stat.Ino == 0 {
		return "", fmt.Errorf("clipboardstore: stream directory has zero inode")
	}
	return fmt.Sprintf("linux:%d:%d", stat.Dev, stat.Ino), nil
}

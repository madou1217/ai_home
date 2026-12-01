//go:build darwin || linux

package clipboardstore

import (
	"os"
	"syscall"
)

// streamSingleLink reports whether info describes a regular file whose
// observed hard link count is exactly one.
//
// This is an observed link count only, not proof that no external references
// exist: hard links created for the same inode are counted, but the count can
// change between the stat and any later use, and it says nothing about
// reflinks, snapshots, open file descriptors, or names outside the observed
// filesystem metadata.
func streamSingleLink(_ string, info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() {
		return false
	}

	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return false
	}

	return stat.Nlink == 1
}

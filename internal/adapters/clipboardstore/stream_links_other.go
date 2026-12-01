//go:build !darwin && !linux

package clipboardstore

import "os"

// streamSingleLink reports whether info describes a regular file whose
// observed hard link count is exactly one.
//
// This is an observed link count only, not proof that no external references
// exist. Platforms without a portable single-link check always report false.
func streamSingleLink(info os.FileInfo) bool {
	return false
}

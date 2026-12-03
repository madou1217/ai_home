//go:build windows

package networkidentity

import "os"

// The Windows private-object validator already checks the owner, protected
// directory DACL, allowed principals, reparse points and file link count.
// The root lease is an owner.lock handle, not the directory handle.
func backupPrivateHandle(_ *os.File, _ bool) error { return nil }

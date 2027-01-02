//go:build !darwin && !linux

package pluginhost

import "os"

// Windows requires an actual owner/private-ACL/reparse-point backend. Unix mode
// bits or os.Root alone must not be presented as that security boundary.
func processBridgeEntryReadSupported() bool            { return false }
func processBridgeEntryOpenFD(*os.File) (int, error)   { return -1, os.ErrPermission }
func processBridgeEntryCloseFD(int) error              { return os.ErrPermission }
func processBridgeEntryPrivate(os.FileInfo, bool) bool { return false }

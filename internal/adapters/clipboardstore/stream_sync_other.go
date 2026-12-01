//go:build !darwin && !linux

package clipboardstore

// Directory fsync is not implemented here. Windows requests write-through
// rename, but this is not a guarantee equivalent to syncing directories.
func syncStreamDirectory(_ string) error { return nil }

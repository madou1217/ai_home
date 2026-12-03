//go:build !darwin && !linux

package attachmentruntime

import "os"

// Retain the original private-directory lifecycle on other platforms until
// crash-recovery locking and file deletion semantics are verified there.
func createSessionDirectory(prefix string) (string, *os.File, error) {
	dir, err := os.MkdirTemp("", prefix)
	return dir, nil, err
}

func releaseSessionDirectory(dir string, _ *os.File) error { return os.RemoveAll(dir) }

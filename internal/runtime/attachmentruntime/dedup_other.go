//go:build !darwin && !linux

package attachmentruntime

import "os"

// The caller compares pathname and handle identity and verifies the digest.
// Unix has a stricter no-follow/nonblocking open; Windows uses ordinary file
// handles inside the private store and does not claim that Unix guarantee.
func openStoredImage(path string) (*os.File, error) { return os.Open(path) }

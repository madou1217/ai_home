package networkidentity

import (
	"errors"
	"os"
	"path/filepath"
)

// ValidatePrivateStorageObject applies the identity-directory privacy policy
// to a sibling cache or spool owned under the installation's existing lease.
// It does not acquire the lease or change existing permissions.
func ValidatePrivateStorageObject(path string, dir bool) error {
	if !filepath.IsAbs(path) {
		return errors.New("private storage path must be absolute")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return validatePrivate(path, info, dir)
}

// CreatePrivateSpool opens a process-owned, ephemeral plaintext spool. The
// caller must own the installation lease and close the returned file.
func CreatePrivateSpool(root string) (*os.File, error) {
	if err := ValidatePrivateStorageObject(root, true); err != nil {
		return nil, err
	}
	return createPrivateSpool(root)
}

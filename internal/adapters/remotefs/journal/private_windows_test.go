//go:build windows

package journal

import (
	"os"
	"path/filepath"
	"testing"
)

// Elevated OpenSSH sessions commonly create NTFS objects with the
// Administrators group as owner. The ACL must still grant this user full
// access and remain limited to the approved principals.
func TestValidatePrivateAcceptsElevatedAdministratorsOwnedObjects(t *testing.T) {
	dir := t.TempDir()
	if err := ValidatePrivateDirectory(dir); err != nil {
		t.Fatalf("private directory rejected: %v", err)
	}
	path := filepath.Join(dir, "journal.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePrivateFile(path); err != nil {
		t.Fatalf("private file rejected: %v", err)
	}
}

//go:build windows

package remotefs

import (
	"os"
	"path/filepath"
	"testing"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

// newWriterRecoveryFixture mirrors the Unix fixture while obtaining native
// NTFS identities and ACL-aware versions from the Windows authority.
func newWriterRecoveryFixture(t *testing.T) (string, string, p.MountWriteOpenRequest) {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "workspace")
	state := filepath.Join(base, "state")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	authority, err := NewAuthority(root)
	if err != nil {
		t.Fatal(err)
	}
	defer authority.Close()
	file, metadata, err := authority.open(
		p.MountPathRequest{Path: "file.txt"},
		windows.FILE_GENERIC_READ,
		windows.FILE_NON_DIRECTORY_FILE,
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	return root, state, p.MountWriteOpenRequest{
		MountPathRequest: p.MountPathRequest{
			Path:           "file.txt",
			ParentIdentity: authority.root.identity,
			Identity:       metadata.Identity,
		},
		Expected: metadata.Version(),
	}
}

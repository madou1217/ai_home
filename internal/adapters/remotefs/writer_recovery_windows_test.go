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
	root := newWinPrivateTestDir(t, base, "workspace")
	state := newWinPrivateTestDir(t, base, "state")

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

// newWinPrivateTestDir creates a fixture directory with an explicit
// current-user owner and protected full-control DACL. GitHub's elevated
// Windows runner does not guarantee that t.TempDir children inherit the
// process TokenUser as owner.
func newWinPrivateTestDir(t *testing.T, base, name string) string {
	t.Helper()
	parent, err := winOpenAbsolute(base, winDirAccess|windows.FILE_GENERIC_WRITE, winShareAll)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	sd, err := winPrivateSecurityDescriptor(true)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := winOpenAtSecurity(parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, winShareAll, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE, sd)
	if err != nil {
		t.Fatal(err)
	}
	if err = dir.Close(); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(base, name)
}

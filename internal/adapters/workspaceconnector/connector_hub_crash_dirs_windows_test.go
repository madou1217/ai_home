//go:build windows

package workspaceconnector

import (
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func newConnectorHubTestDirs(t *testing.T, base string) (string, string) {
	t.Helper()
	return newConnectorHubPrivateDir(t, base, "workspace"), newConnectorHubPrivateDir(t, base, "state")
}

// The Windows CI runner may execute tests elevated. Create the workspace and
// Journal roots with an explicit TokenUser owner and protected DACL rather
// than relying on the inherited owner of t.TempDir children.
func newConnectorHubPrivateDir(t *testing.T, base, name string) string {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, name)
	namePtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	attrs := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	if err = windows.CreateDirectory(namePtr, &attrs); err != nil {
		t.Fatal(err)
	}
	runtime.KeepAlive(sd)
	return path
}

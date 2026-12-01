//go:build windows

package remotefs

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPrivateACLDescriptorShape(t *testing.T) {
	sid, err := privateAuthoritySID()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []bool{false, true} {
		sd, err := winPrivateSecurityDescriptor(dir)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := winPrivateACLShape(sd, sid, dir)
		if err != nil || !ok {
			t.Fatalf("private shape dir=%v ok=%v err=%v", dir, ok, err)
		}
		other, err := winPrivateACLShape(sd, sid, !dir)
		if err != nil || other {
			t.Fatalf("wrong object kind accepted: %v %v", other, err)
		}
	}
	wide, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;;FA;;;" + sid.String() + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := winPrivateACLShape(wide, sid, false); err != nil || ok {
		t.Fatalf("public ACE accepted: %v %v", ok, err)
	}
}

func TestNativePrivateACLAtExclusiveCreate(t *testing.T) {
	root, err := openWinRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.close()
	for _, c := range []struct {
		name    string
		dir     bool
		mode    uint32
		options uint32
	}{
		{"private-file", false, 0600, windows.FILE_NON_DIRECTORY_FILE},
		{"private-directory", true, 0700, windows.FILE_DIRECTORY_FILE},
	} {
		sd, err := winPrivateSecurityDescriptor(c.dir)
		if err != nil {
			t.Fatal(err)
		}
		f, err := winOpenAtSecurity(root.file, c.name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_SHARE_READ, windows.FILE_CREATE, c.options|windows.FILE_WRITE_THROUGH, sd)
		if err != nil {
			t.Fatal(err)
		}
		md, _, err := winMeta(f)
		if err != nil || md.Mode&0777 != c.mode {
			f.Close()
			t.Fatalf("private create mode=%o err=%v", md.Mode, err)
		}
		ok, err := winHasPrivateACL(f, c.dir)
		closeErr := f.Close()
		if err != nil || !ok || closeErr != nil {
			t.Fatalf("private ACL ok=%v err=%v close=%v", ok, err, closeErr)
		}
		fresh, err := winLookupAt(root.file, c.name)
		if err != nil || fresh.Identity != md.Identity || fresh.Mode&0777 != c.mode {
			t.Fatalf("private final metadata=%+v err=%v", fresh, err)
		}
	}
	_ = os.Getuid // keep platform test limited to native handles; no UID mapping.
}

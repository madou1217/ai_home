//go:build windows

package remotefs

import (
	"errors"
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
}

func TestWindowsPrivateACLChangeIsNarrowAndIdempotent(t *testing.T) {
	root, err := openWinRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.close()
	// GitHub's elevated Windows runner may assign new files to
	// BUILTIN\\Administrators rather than the process TokenUser. The ACL
	// mutation contract is intentionally current-user ownership, so make the
	// fixture's owner explicit instead of depending on the runner default.
	sid, err := privateAuthoritySID()
	if err != nil {
		t.Fatal(err)
	}
	ownerSD, err := windows.SecurityDescriptorFromString("O:" + sid.String())
	if err != nil {
		t.Fatal(err)
	}
	file, err := winOpenAtSecurity(root.file, "private-target.txt", windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_SHARE_READ, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH, ownerSD)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte("preserve-me")); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err = errors.Join(file.Sync(), file.Close()); err != nil {
		t.Fatal(err)
	}
	dir, err := winOpenAtSecurity(root.file, "private-target-dir", windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_SHARE_READ, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH, ownerSD)
	if err != nil {
		t.Fatal(err)
	}
	if err = dir.Close(); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		name      string
		directory bool
		mode      uint32
		options   uint32
	}{
		{"private-target.txt", false, 0600, windows.FILE_NON_DIRECTORY_FILE},
		{"private-target-dir", true, 0700, windows.FILE_DIRECTORY_FILE},
	} {
		f, openErr := winOpenAt(root.file, item.name, winAttrAccess|windows.WRITE_DAC|windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ, windows.FILE_OPEN, item.options)
		if openErr != nil {
			t.Fatal(openErr)
		}
		before, links, metaErr := winMeta(f)
		if metaErr != nil || (!item.directory && links != 1) {
			_ = f.Close()
			t.Fatalf("before metadata=%+v links=%d err=%v", before, links, metaErr)
		}
		updated, attempted, applyErr := applyWinPrivateACL(f, item.directory, item.mode, before)
		if applyErr != nil || !attempted || updated.NativeACLModel != "private-protected" || updated.Mode&0777 != item.mode {
			_ = f.Close()
			t.Fatalf("updated=%+v attempted=%v err=%v", updated, attempted, applyErr)
		}
		repeated, attempted, applyErr := applyWinPrivateACL(f, item.directory, item.mode, updated)
		closeErr := f.Close()
		if applyErr != nil || attempted || repeated.NativeACLVersion != updated.NativeACLVersion || closeErr != nil {
			t.Fatalf("idempotent ACL update=%+v attempted=%v err=%v close=%v", repeated, attempted, applyErr, closeErr)
		}
		if !item.directory {
			data, readErr := os.ReadFile(root.name + "\\private-target.txt")
			if readErr != nil || string(data) != "preserve-me" {
				t.Fatalf("file data=%q err=%v", data, readErr)
			}
		}
	}
}

//go:build windows

package remotefs

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestReadonlyAttributeProjection(t *testing.T) {
	for _, c := range []struct {
		name     string
		initial  uint32
		readonly bool
		want     uint32
	}{
		{"normal-to-readonly", windows.FILE_ATTRIBUTE_NORMAL, true, windows.FILE_ATTRIBUTE_READONLY},
		{"readonly-to-normal", windows.FILE_ATTRIBUTE_READONLY, false, windows.FILE_ATTRIBUTE_NORMAL},
		{"preserve-archive-hidden", windows.FILE_ATTRIBUTE_ARCHIVE | windows.FILE_ATTRIBUTE_HIDDEN, true, windows.FILE_ATTRIBUTE_ARCHIVE | windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_READONLY},
		{"clear-only-readonly", windows.FILE_ATTRIBUTE_ARCHIVE | windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_READONLY, false, windows.FILE_ATTRIBUTE_ARCHIVE | windows.FILE_ATTRIBUTE_HIDDEN},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := readonlyAttributes(c.initial, c.readonly)
			if err != nil || got != c.want {
				t.Fatalf("attributes=%#x err=%v, want %#x", got, err, c.want)
			}
		})
	}
	for _, attr := range []uint32{0, windows.FILE_ATTRIBUTE_DIRECTORY, windows.FILE_ATTRIBUTE_REPARSE_POINT, windows.FILE_ATTRIBUTE_SPARSE_FILE, windows.FILE_ATTRIBUTE_COMPRESSED, windows.FILE_ATTRIBUTE_ENCRYPTED} {
		if _, err := readonlyAttributes(attr, true); err == nil {
			t.Fatalf("special attributes %#x admitted", attr)
		}
	}
}

// Native integration specification: the same retained writable descriptor
// toggles the flag in both directions without rewriting the DACL or bytes.
func TestWindowsReadonlyNativeHandlePreservesDACL(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "attribute.txt")
	if err := os.WriteFile(name, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(name, 0600)
	root, err := openWinRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.close()
	f, err := winOpenAt(root.file, "attribute.txt", windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dacl := func() string {
		sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		return sd.String()
	}
	before, links, err := winMeta(f)
	if err != nil || links != 1 || before.Mode != 0666 {
		t.Fatalf("unexpected initial metadata: %+v, links=%d, err=%v", before, links, err)
	}
	originalACL := dacl()
	readonly, attempted, err := setWinReadonly(f, 0444, before)
	if err != nil || !attempted || readonly.Mode != 0444 {
		t.Fatalf("readonly=%+v attempted=%v err=%v", readonly, attempted, err)
	}
	if dacl() != originalACL {
		t.Fatal("readonly operation modified DACL")
	}
	writable, attempted, err := setWinReadonly(f, 0666, readonly)
	if err != nil || !attempted || writable.Mode != 0666 {
		t.Fatalf("writable=%+v attempted=%v err=%v", writable, attempted, err)
	}
	if dacl() != originalACL {
		t.Fatal("readonly clear modified DACL")
	}
	data := make([]byte, len("untouched"))
	if _, err = f.ReadAt(data, 0); err != nil || string(data) != "untouched" {
		t.Fatalf("file data=%q err=%v", data, err)
	}
}

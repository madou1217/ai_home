//go:build windows

package remotefs

import (
	"testing"

	"golang.org/x/sys/windows"
)

// TestWindowsDirectoryFlushAccessMatrix records the native NTFS access/share
// combinations accepted by the current Windows runner. This is diagnostic:
// it never converts an unsuccessful flush into a successful durability claim.
var winReOpenFileProbe = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

func TestWindowsDirectoryFlushAccessMatrix(t *testing.T) {
	base := t.TempDir()
	path := newWinPrivateTestDir(t, base, "flush-root")
	root, err := openWinRootForMutation(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.close()
	if err := windows.FlushFileBuffers(windows.Handle(root.file.Fd())); err != nil {
		t.Logf("direct pinned-handle flush failed: %v", err)
	} else {
		t.Log("direct pinned-handle flush succeeded")
	}

	cases := []struct {
		name   string
		access uint32
		share  uint32
	}{
		{"generic_rw_pinned", windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE, winSharePinned},
		{"generic_rw_all", windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE, winShareAll},
		{"generic_write_pinned", windows.GENERIC_WRITE, winSharePinned},
		{"append_attributes_pinned", windows.FILE_APPEND_DATA | windows.FILE_WRITE_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE, winSharePinned},
		{"write_data_pinned", windows.FILE_WRITE_DATA | windows.FILE_WRITE_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE, winSharePinned},
		{"write_attributes_pinned", windows.FILE_WRITE_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE, winSharePinned},
		{"read_control_pinned", windows.READ_CONTROL | windows.SYNCHRONIZE, winSharePinned},
	}
	for _, tc := range cases {
		t.Run("ReOpenFile/"+tc.name, func(t *testing.T) {
			h, _, callErr := winReOpenFileProbe.Call(root.file.Fd(), uintptr(tc.access), uintptr(tc.share), uintptr(windows.FILE_FLAG_BACKUP_SEMANTICS))
			if windows.Handle(h) == windows.InvalidHandle {
				t.Logf("open failed: %v", callErr)
				return
			}
			flushErr := windows.FlushFileBuffers(windows.Handle(h))
			closeErr := windows.CloseHandle(windows.Handle(h))
			t.Logf("flush=%v close=%v", flushErr, closeErr)
		})
		t.Run("CreateFile/"+tc.name, func(t *testing.T) {
			f, openErr := winOpenAbsolute(path, tc.access, tc.share)
			if openErr != nil {
				t.Logf("open failed: %v", openErr)
				return
			}
			md, _, metaErr := winMeta(f)
			flushErr := windows.FlushFileBuffers(windows.Handle(f.Fd()))
			closeErr := f.Close()
			t.Logf("identity_match=%v meta=%v flush=%v close=%v", metaErr == nil && md.Identity == root.identity, metaErr, flushErr, closeErr)
		})
	}
}

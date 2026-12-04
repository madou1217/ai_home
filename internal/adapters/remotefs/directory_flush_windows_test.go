//go:build windows

package remotefs

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsDirectoryFlushRequiresWritablePinnedHandle(t *testing.T) {
	base := t.TempDir()
	path := newWinPrivateTestDir(t, base, "flush-root")
	root, err := openWinRootForMutation(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.close()
	if err = flushWinDir(root.file); err != nil {
		t.Fatalf("flush writable root handle: %v", err)
	}

	nested, err := winOpenAt(root.file, "nested", winDirMutationAccess, winSharePinned, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		t.Fatal(err)
	}
	if err = flushWinDir(nested); err != nil {
		_ = nested.Close()
		t.Fatalf("flush writable parent handle: %v", err)
	}
	if err = nested.Close(); err != nil {
		t.Fatal(err)
	}

	readOnly, err := openWinRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.close()
	if err = flushWinDir(readOnly.file); err == nil {
		t.Fatal("read-only directory handle unexpectedly passed FlushFileBuffers")
	}
}

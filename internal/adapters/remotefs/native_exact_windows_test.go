//go:build windows

package remotefs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsExactNativeLeafAndParent(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "MixedParent"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "MixedParent", "MixedFile.txt"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := openWinRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.close()
	f, parents, err := root.open("MixedParent/MixedFile.txt", winAttrAccess, winShareAll, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	parents.close()
	for _, name := range []string{"MixedParent/mixedfile.txt", "mixedparent/MixedFile.txt"} {
		f, c, err := root.open(name, winAttrAccess, winShareAll, windows.FILE_NON_DIRECTORY_FILE)
		if f != nil {
			f.Close()
		}
		if c != nil {
			c.close()
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("alias %q unexpectedly resolved: %v", name, err)
		}
	}
}

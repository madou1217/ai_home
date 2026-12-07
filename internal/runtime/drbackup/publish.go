package drbackup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Publish each new directory entry durably before allowing another level
// beneath it. A competing snapshot can finish the last creator's directory
// flush even if that creator stopped immediately after mkdir.
func prepareSnapshotParent(dir string) error {
	parent := filepath.Dir(dir)
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("snapshot parent is not a directory: %s", dir)
		}
		if parent == dir {
			return nil
		}
		err = syncDirectory(parent)
		// A pre-provisioned directory can be writable even when its parent
		// cannot be opened for flushing. This operation cannot create a
		// directory there, since creation requires the preflight below.
		var pathErr *os.PathError
		if errors.As(err, &pathErr) && pathErr.Op == "open" && errors.Is(err, os.ErrPermission) {
			return nil
		}
		return err
	}
	if !os.IsNotExist(err) || parent == dir {
		return err
	}
	if err := prepareSnapshotParent(parent); err != nil {
		return err
	}
	if err := syncDirectory(parent); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if !os.IsExist(err) {
			return err
		}
		info, err := os.Stat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("snapshot parent is not a directory: %s", dir)
		}
	}
	return syncDirectory(parent)
}

// Both arguments are absolute paths derived from the same output directory.
func syncDirectoryChain(dir, ancestor string) error {
	for {
		if err := syncDirectory(dir); err != nil {
			return fmt.Errorf("sync snapshot directory %s: %w", dir, err)
		}
		if dir == ancestor {
			return nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return fmt.Errorf("snapshot directory ancestor not found: %s", ancestor)
		}
		dir = parent
	}
}

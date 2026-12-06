//go:build !windows

package drbackup

import (
	"errors"
	"os"
)

func syncRestoreDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

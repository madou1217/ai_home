//go:build !windows

package workspaceconnector

import (
	"errors"
	"os"
)

func syncOwnedJobDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
func publishOwnedJobStatus(from, to string) error { return os.Rename(from, to) }

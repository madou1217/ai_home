//go:build !windows

package networkidentity

import "os"

func createPrivateSpool(root string) (*os.File, error) {
	f, err := os.CreateTemp(root, "bulk-spool-*.tmp")
	if err != nil {
		return nil, err
	}
	if err = os.Remove(f.Name()); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}

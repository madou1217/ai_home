//go:build darwin || linux

package networkidentity

import (
	"errors"
	"os"
)

func backupPolicyDirectoryHandle(f *os.File) error { return backupPrivateHandle(f, true) }

func syncWitnessDirectory(path string) (err error) {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return f.Sync()
}

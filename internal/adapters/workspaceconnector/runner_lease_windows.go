//go:build windows

package workspaceconnector

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	"golang.org/x/sys/windows"
)

func acquireRunnerLease(dir string, required bool) (func(), error) {
	path := filepath.Join(dir, runnerLeaseName)
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) && !required {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fail := func(e error) (func(), error) { _ = file.Close(); return nil, e }
	info, err := file.Stat()
	if err != nil {
		return fail(err)
	}
	if !info.Mode().IsRegular() || info.Size() != 0 || journal.ValidatePrivateFile(path) != nil {
		return fail(errors.New("invalid runner lease file"))
	}
	ov := &windows.Overlapped{}
	err = windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ov)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return fail(errRunnerLeaseHeld)
	}
	if err != nil {
		return fail(err)
	}
	return func() { _ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, ov); _ = file.Close() }, nil
}

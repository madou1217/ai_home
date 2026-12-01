//go:build !windows

package workspaceconnector

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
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
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return fail(errRunnerLeaseHeld)
		}
		return fail(err)
	}
	return func() { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN); _ = file.Close() }, nil
}

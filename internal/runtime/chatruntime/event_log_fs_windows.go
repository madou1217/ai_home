//go:build windows

package chatruntime

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

const eventLogWriteLockFile = ".write.lock"

func syncDir(_ string) error {
	return nil
}

func openEventLogLockFile(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, eventLogWriteLockFile), os.O_CREATE|os.O_RDWR, 0o600)
}

func acquireEventLogWriteLock(dir string, timeout time.Duration, metrics *eventLogMetrics) (func(), error) {
	f, err := openEventLogLockFile(dir)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	backoff := 5 * time.Millisecond
	waited := false
	for {
		var ol windows.Overlapped
		err = windows.LockFileEx(
			windows.Handle(f.Fd()),
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0, 1, 0, &ol,
		)
		if err == nil {
			return func() {
				var uol windows.Overlapped
				_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uol)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			_ = f.Close()
			return nil, err
		}
		if !waited {
			waited = true
			if metrics != nil {
				metrics.CrossProcessLockWaits.Add(1)
			}
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, errors.New("event log write lock busy")
		}
		time.Sleep(backoff)
		if backoff < 50*time.Millisecond {
			backoff *= 2
			if backoff > 50*time.Millisecond {
				backoff = 50 * time.Millisecond
			}
		}
	}
}

func tryAcquireEventLogWriteLock(dir string) (func(), bool, error) {
	f, err := openEventLogLockFile(dir)
	if err != nil {
		return nil, false, err
	}
	var ol windows.Overlapped
	err = windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &ol,
	)
	if err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() {
		var uol windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uol)
		_ = f.Close()
	}, true, nil
}

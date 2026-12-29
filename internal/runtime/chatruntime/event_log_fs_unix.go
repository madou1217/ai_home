//go:build unix

package chatruntime

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const eventLogWriteLockFile = ".write.lock"

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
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
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() {
				_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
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
	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
	}, true, nil
}

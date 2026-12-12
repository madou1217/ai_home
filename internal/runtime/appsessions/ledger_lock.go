package appsessions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (store *Store) lockDocument() (func(), error) {
	return store.acquireDocument(2 * time.Second)
}

// The CLI and server share the same lock. A long-running cleanup is not a
// stale writer. A reader that cannot publish immediately just skips the write.
func (store *Store) acquireDocument(wait time.Duration) (func(), error) {
	path := store.path + ".lock"
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			info, statErr := f.Stat()
			_, writeErr := fmt.Fprintln(f, os.Getpid())
			closeErr := f.Close()
			release := func() { removeOwnLock(path, info) }
			if err := errors.Join(statErr, writeErr, closeErr); err != nil {
				release()
				return nil, err
			}
			return release, nil
		}
		if !errors.Is(err, os.ErrExist) || wait == 0 {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("app session ledger busy: %w", err)
		}
		if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > 10*time.Second {
			raw, readErr := os.ReadFile(path)
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if readErr == nil && parseErr == nil && pid > 0 {
				if proc, err := inspectProcess(pid); err == nil && proc.start.IsZero() {
					removeOwnLock(path, info)
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func removeOwnLock(path string, own os.FileInfo) {
	if cur, err := os.Stat(path); err == nil && own != nil && os.SameFile(own, cur) {
		_ = os.Remove(path)
	}
}

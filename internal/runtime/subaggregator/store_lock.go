package subaggregator

import (
	"encoding/json"
	"io"
	"os"
	"time"

	filelock "github.com/madou1217/ai_home/internal/runtime/distributionupdate/platform"
	"github.com/madou1217/ai_home/internal/runtime/platform"
)

type fileLockInfo struct {
	PID       int   `json:"pid"`
	CreatedAt int64 `json:"createdAt"`
}

// The guard inode is permanent. Serialize stale-lock recovery as well as writes:
// two writers must not both unlink a stale marker and one another's new lock.
// Keep the O_EXCL marker for older writers that do not know about the guard.
func (s *Store) withFileLock(targetPath string, fn func() error) (result error) {
	if err := s.ensureDir(); err != nil {
		return err
	}
	path := targetPath + ".lock"
	guard, err := os.OpenFile(path+".guard", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer guard.Close()
	if info, err := guard.Stat(); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errInvalid("proxy_store_busy")
	}
	deadline := time.Now().Add(DefaultLockTimeout)
	for {
		err := filelock.Lock(guard)
		if err == nil {
			break
		}
		if !filelock.Contended(err) {
			return err
		}
		if !time.Now().Before(deadline) {
			return errInvalid("proxy_store_busy")
		}
		time.Sleep(15 * time.Millisecond)
	}
	defer filelock.Unlock(guard)
	for time.Now().Before(deadline) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			info, statErr := f.Stat()
			if statErr != nil {
				_ = f.Close()
				return statErr
			}
			defer func() {
				if err := removeLockMarker(path, info); result == nil && !os.IsNotExist(err) {
					result = err
				}
			}()
			err := json.NewEncoder(f).Encode(fileLockInfo{PID: os.Getpid(), CreatedAt: time.Now().UnixMilli()})
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
			return fn()
		}
		if !os.IsExist(err) {
			return err
		}
		removed, err := recoverLockMarker(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if !removed {
			time.Sleep(15 * time.Millisecond)
		}
	}
	return errInvalid("proxy_store_busy")
}

func removeLockMarker(path string, expected os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(current, expected) {
		return err
	}
	return os.Remove(path)
}

func recoverLockMarker(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errInvalid("proxy_store_busy")
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	_ = f.Close()
	if err != nil {
		return false, err
	}
	// Older writers may use a different timestamp format. Only PID matters.
	var marker struct {
		PID int `json:"pid"`
	}
	if len(raw) <= 4096 && json.Unmarshal(raw, &marker) == nil && marker.PID > 0 {
		// Age alone is never evidence that the writer has stopped.
		if alive, known := platform.ProcessState(marker.PID); !known || alive {
			return false, nil
		}
	} else if time.Since(info.ModTime()) < DefaultLockStaleAfter {
		// The writer may still be between exclusive creation and writing its PID.
		return false, nil
	}
	return true, removeLockMarker(path, info)
}

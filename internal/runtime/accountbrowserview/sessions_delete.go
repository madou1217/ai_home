package accountbrowserview

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	// ErrSessionNotFound means the requested card no longer has a profile on
	// disk. It is a normal outcome after another window already released it.
	ErrSessionNotFound = errors.New("browser session not found")
	// ErrSessionBusy means the browser process did not exit in time; the
	// profile is left intact so a second delete cannot corrupt a live profile.
	ErrSessionBusy = errors.New("browser session still running")
)

const sessionStopTimeout = 25 * time.Second

// DeleteSession releases one listed session. A running browser is stopped
// through the same cancellation path as its stream (never by killing a PID),
// then the private profile tree is removed. The caller never supplies a path.
func (s *Service) DeleteSession(ctx context.Context, kind, id string) error {
	dir, err := s.resolveSessionDir(kind, id)
	if err != nil {
		return err
	}
	keys := []string{dir}
	if kind == "account" {
		// Account browsers may run from profiles/<entry>/data.
		keys = append(keys, filepath.Join(dir, "data"))
	}
	s.mu.Lock()
	var cancel context.CancelFunc
	active := false
	for _, key := range keys {
		if c := s.running[key]; c != nil {
			cancel = c
		}
		active = active || s.active[key]
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if active {
		deadline := time.Now().Add(sessionStopTimeout)
		for time.Now().Before(deadline) {
			s.mu.Lock()
			running := false
			for _, key := range keys {
				running = running || s.active[key]
			}
			s.mu.Unlock()
			if !running {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	if sessionProfileInUse(keys) {
		return ErrSessionBusy
	}
	if err := removeSessionTree(s.home, dir); err != nil {
		return err
	}
	s.previewMu.Lock()
	for _, key := range keys {
		delete(s.previews, key)
	}
	s.previewMu.Unlock()
	return nil
}

func (s *Service) resolveSessionDir(kind, id string) (string, error) {
	root := filepath.Join(s.home, "run", "account-browser")
	switch kind {
	case "task":
		if id == "" {
			return existingSessionDir(filepath.Join(root, "live-host"))
		}
		if !validSessionListID(id) {
			return "", ErrSessionNotFound
		}
		return existingSessionDir(filepath.Join(root, "instances", id))
	case "job":
		if !validSessionListID(id) {
			return "", ErrSessionNotFound
		}
		return existingSessionDir(filepath.Join(root, "pending", id))
	case "account":
		if !validSessionListID(id) {
			return "", ErrSessionNotFound
		}
		entries, err := os.ReadDir(filepath.Join(root, "profiles"))
		if err != nil {
			return "", ErrSessionNotFound
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			profileDir := filepath.Join(root, "profiles", entry.Name())
			var metadata struct {
				ID string `json:"id"`
			}
			raw, readErr := os.ReadFile(filepath.Join(profileDir, "profile.json"))
			if readErr != nil || json.Unmarshal(raw, &metadata) != nil {
				continue
			}
			if strings.TrimSpace(metadata.ID) == id || entry.Name() == id {
				return existingSessionDir(profileDir)
			}
		}
		return "", ErrSessionNotFound
	default:
		return "", ErrSessionNotFound
	}
}

func existingSessionDir(dir string) (string, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", ErrSessionNotFound
	}
	return dir, nil
}

func validSessionListID(id string) bool {
	if id == "" || len(id) > 80 {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// removeSessionTree removes only a directory proven to live under the
// account-browser root and never follows a symlink.
func removeSessionTree(home, dir string) error {
	root, err := filepath.Abs(filepath.Join(home, "run", "account-browser"))
	if err != nil {
		return ErrSessionNotFound
	}
	target, err := filepath.Abs(dir)
	if err != nil {
		return ErrSessionNotFound
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ErrSessionNotFound
	}
	info, err := os.Lstat(target)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrSessionNotFound
	}
	return os.RemoveAll(target)
}

package accountbrowserview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const tombstoneFileName = "tombstone.json"

// Tombstone is the small, path-free memory of a released browser session. It
// lets the next wake restore the last page without keeping a process alive.
type Tombstone struct {
	LastURL     string `json:"lastUrl,omitempty"`
	UpdatedAtMs int64  `json:"updatedAtMs,omitempty"`
	Browser     string `json:"browser,omitempty"`
}

func tombstonePath(dir string) string { return filepath.Join(dir, tombstoneFileName) }

// recordTombstone validates the URL with the same policy as live navigation,
// then publishes the file atomically. It never stores a page or a cookie.
func recordTombstone(dir, rawURL, browser string) {
	if !filepath.IsAbs(dir) || strings.TrimSpace(rawURL) == "" {
		return
	}
	if _, err := validateNavigateURL(rawURL); err != nil {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	value, err := json.Marshal(Tombstone{
		LastURL:     strings.TrimSpace(rawURL),
		UpdatedAtMs: time.Now().UnixMilli(),
		Browser:     strings.TrimSpace(browser),
	})
	if err != nil {
		return
	}
	temp, err := os.CreateTemp(dir, ".tombstone-")
	if err != nil {
		return
	}
	name := temp.Name()
	if _, err = temp.Write(value); err == nil {
		err = temp.Chmod(0o600)
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return
	}
	if err = os.Rename(name, tombstonePath(dir)); err != nil {
		_ = os.Remove(name)
	}
}

// readTombstone only reads a regular file from an existing private directory;
// it never creates storage or follows a symlink.
func readTombstone(dir string) (Tombstone, bool) {
	if !filepath.IsAbs(dir) {
		return Tombstone{}, false
	}
	info, err := os.Lstat(tombstonePath(dir))
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 64*1024 {
		return Tombstone{}, false
	}
	raw, err := os.ReadFile(tombstonePath(dir))
	if err != nil {
		return Tombstone{}, false
	}
	var value Tombstone
	if json.Unmarshal(raw, &value) != nil {
		return Tombstone{}, false
	}
	if _, err := validateNavigateURL(value.LastURL); err != nil {
		return Tombstone{}, false
	}
	return value, true
}

// Resume returns the saved session hint for a server-owned scope directory.
func (s *Service) Resume(dir string) (Tombstone, bool) {
	return readTombstone(dir)
}

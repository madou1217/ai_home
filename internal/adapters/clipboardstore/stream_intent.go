package clipboardstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

const streamIntentPrefix = ".fabric-publish-v1-"

func validStreamIntent(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 && info.Size() == 0
}

// markStreamIntent records that publication may have reached the shared
// namespace. Its existence never establishes exclusive ownership of a target.
func markStreamIntent(root, target string) error {
	digest := filepath.Base(target)
	if !isValidSHA256Hex(digest) || filepath.Dir(target) != root {
		return errStageRootUnsafe
	}
	if err := privateStreamDir(root); err != nil {
		return err
	}
	path := filepath.Join(root, streamIntentPrefix+digest)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		info, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if !validStreamIntent(info) {
			return errStageLockUnsafe
		}
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// settleStreamIntent removes only the marker, never the shared package.
func settleStreamIntent(root, digest string) error {
	if !isValidSHA256Hex(digest) {
		return errStageRootUnsafe
	}
	if err := privateStreamDir(root); err != nil {
		return err
	}
	path := filepath.Join(root, streamIntentPrefix+digest)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !validStreamIntent(info) {
		return errStageLockUnsafe
	}
	return os.Remove(path)
}

// reconcileStreamIntents deliberately does not infer exclusive ownership from
// a missing history row. Legacy materializers and local file references may
// use the same directory. Leave unresolved packages and markers intact.
func (s *Store) reconcileStreamIntents(ctx context.Context) error {
	root := filepath.Join(s.blobs.aiHomeDir, "clipboard", "materialized")
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := validateStageRoot(root); err != nil {
		return err
	}
	lease, err := tryAcquireStageLease(root, true)
	if errors.Is(err, errStageLockBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lease.release()
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	unresolved := 0
	var firstUnresolved string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if !strings.HasPrefix(name, streamIntentPrefix) {
			continue
		}
		digest := strings.TrimPrefix(name, streamIntentPrefix)
		if !isValidSHA256Hex(digest) {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil {
			return err
		}
		if !validStreamIntent(info) {
			continue
		}
		target := filepath.Join(root, digest)
		var kind, filesJSON string
		var materialized int
		err = s.db.QueryRowContext(ctx, `SELECT kind, files_json, materialized FROM clipboard_items WHERE sha256 = ?`, digest).Scan(&kind, &filesJSON, &materialized)
		found := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var paths []string
		validPaths := found && kind == "file" && materialized == 1 && json.Unmarshal([]byte(filesJSON), &paths) == nil && len(paths) > 0
		_, err = os.Lstat(target)
		missing := errors.Is(err, os.ErrNotExist)
		if err != nil && !missing {
			return err
		}
		settled := missing && !found
		if !missing && validPaths && privateStreamDir(target) == nil {
			settled = true
			for _, path := range paths {
				if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) != target {
					settled = false
					break
				}
				info, err := os.Lstat(path)
				if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
					settled = false
					break
				}
			}
		}
		if settled {
			if err := settleStreamIntent(root, digest); err != nil {
				return err
			}
		} else {
			unresolved++
			if firstUnresolved == "" {
				firstUnresolved = digest
			}
		}
	}
	if unresolved > 0 {
		slog.Warn("clipboard_stream_publication_unresolved", "count", unresolved, "first_digest", firstUnresolved)
	}
	return nil
}

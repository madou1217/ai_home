package attachmentgc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var uploadAtomicName = regexp.MustCompile(`^\.attachment-[0-9]+$`)
var uploadFrameStaging = regexp.MustCompile(`^[0-9a-f]{16}\.tmp$`)

// CollectUploads runs inside the same immediate SQLite writer boundary as
// attachment registration. A live process's lease always wins over age.
func CollectUploads(ctx context.Context, tx *sql.Tx) (Stats, error) {
	var stats Stats
	host, err := os.Hostname()
	if err != nil {
		return stats, err
	}
	now := time.Now().UnixMilli()
	rows, err := tx.QueryContext(ctx, `SELECT upload_id,record_json FROM chat_runtime_attachment_uploads
 WHERE host=? AND state='pending' AND next_attempt_at<=? ORDER BY next_attempt_at,upload_id LIMIT ?`, host, now, BatchSize)
	if err != nil {
		return stats, err
	}
	var records []ticket
	for rows.Next() {
		var t ticket
		if err := rows.Scan(&t.path, &t.raw); err != nil {
			rows.Close()
			return stats, err
		}
		records = append(records, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return stats, err
	}
	if err := rows.Close(); err != nil {
		return stats, err
	}
	if len(records) == 0 {
		return stats, nil
	}
	refs, err := referencePaths(ctx, tx)
	if err != nil {
		return stats, err
	}
	for _, t := range records {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		var r uploadRecord
		state, reason := "", ""
		switch {
		case json.Unmarshal([]byte(t.raw), &r) != nil || !r.valid() || r.ID != t.path || r.Host != host:
			state, reason = "blocked", "upload_record_invalid"
		case uploadReferenced(refs, r.Path):
			state, reason = "blocked", "upload_has_reference"
		default:
			e := removeUpload(r)
			switch {
			case e == nil:
				stats.Removed++
			case errors.Is(e, errChanged):
				state, reason = "blocked", "upload_identity_changed"
			case errors.Is(e, errUploadBusy):
				state, reason = "pending", "upload_active"
			default:
				state, reason = "pending", "filesystem_retry"
			}
		}
		if state == "" {
			_, err = tx.ExecContext(ctx, `DELETE FROM chat_runtime_attachment_uploads WHERE host=? AND upload_id=?`, host, t.path)
		} else {
			if state == "blocked" {
				stats.Blocked++
			} else {
				stats.Retrying++
			}
			_, err = tx.ExecContext(ctx, `UPDATE chat_runtime_attachment_uploads SET state=?,last_error=?,attempts=attempts+1,next_attempt_at=? WHERE host=? AND upload_id=?`, state, reason, now+retryInterval.Milliseconds(), host, t.path)
		}
		if err != nil {
			return stats, err
		}
	}
	return stats, nil
}
func uploadReferenced(refs []string, path string) bool {
	for _, p := range refs {
		if strings.EqualFold(p, path) || strings.HasPrefix(strings.ToLower(p), strings.ToLower(path+string(filepath.Separator))) {
			return true
		}
	}
	return false
}

var errUploadBusy = errors.New("attachment_upload_lease_busy")

// Enumerate only names owned by this reservation, not arbitrary recursively
// nested entries. Preflight the entire batch before removing any bytes.
func uploadEntries(root *os.Root, r uploadRecord) ([]string, []string, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(64)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	if len(entries) >= 64 {
		return nil, nil, errChanged
	}
	names := map[string]bool{}
	for _, n := range r.Names {
		names[n] = true
	}
	var files, dirs []string
	for _, e := range entries {
		n := e.Name()
		if n == uploadLease {
			continue
		}
		if !leaf(n) {
			return nil, nil, errChanged
		}
		if e.Type().IsRegular() && (names[n] || uploadAtomicName.MatchString(n)) {
			files = append(files, n)
			continue
		}
		if !e.IsDir() {
			return nil, nil, errChanged
		}
		allowed := false
		for _, base := range r.Names {
			prefix := base + ".frames."
			if n == base+".frames" || strings.HasPrefix(n, prefix) && uploadFrameStaging.MatchString(strings.TrimPrefix(n, prefix)) {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, nil, errChanged
		}
		children, err := uploadFrames(root, n)
		if err != nil {
			return nil, nil, err
		}
		for _, child := range children {
			files = append(files, filepath.Join(n, child))
		}
		dirs = append(dirs, n)
	}
	return files, dirs, nil
}
func uploadFrames(root *os.Root, name string) ([]string, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(maxFrames + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > maxFrames {
		return nil, errChanged
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if !leaf(n) || !e.Type().IsRegular() || (n != "metadata.json" && !frameArtifactName.MatchString(n) && !uploadAtomicName.MatchString(n)) {
			return nil, errChanged
		}
		names = append(names, n)
	}
	return names, nil
}
func removeUpload(r uploadRecord) error {
	info, err := os.Lstat(r.Path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errChanged
	}
	root, err := os.OpenRoot(r.Path)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		return errChanged
	}
	id, err := identity(root, ".", current)
	if err != nil || id != r.DirID {
		return errChanged
	}
	before, err := root.Lstat(uploadLease)
	if err != nil || !before.Mode().IsRegular() {
		return errChanged
	}
	lease, err := root.OpenFile(uploadLease, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer lease.Close()
	opened, err := lease.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return errChanged
	}
	id, err = identity(root, uploadLease, opened)
	if err != nil || id != r.LeaseID {
		return errChanged
	}
	if err = lockUpload(lease); err != nil {
		return errUploadBusy
	}
	after, err := root.Lstat(uploadLease)
	if err != nil || !os.SameFile(opened, after) {
		return errChanged
	}
	files, dirs, err := uploadEntries(root, r)
	if err != nil {
		return err
	}
	// No RemoveAll: even an unexpected file appearing after preflight prevents
	// removing its directory. The private directory is the ownership boundary.
	for _, name := range files {
		if info, err := root.Lstat(name); err == nil && !info.Mode().IsRegular() {
			return errChanged
		}
		if err := root.Remove(name); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for _, name := range dirs {
		if err := root.Remove(name); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := lease.Close(); err != nil {
		return err
	}
	if err := root.Remove(uploadLease); err != nil && !os.IsNotExist(err) {
		return err
	}
	// Recheck the outer path rather than deleting a replacement directory.
	final, err := os.Lstat(r.Path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !os.SameFile(current, final) {
		return errChanged
	}
	if err := root.Close(); err != nil {
		return err
	}
	return os.Remove(r.Path)
}

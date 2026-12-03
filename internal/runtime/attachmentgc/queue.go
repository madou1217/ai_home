// Package attachmentgc implements durable cleanup of explicitly released chat
// attachments. It never scans directories for unknown or old files.
package attachmentgc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const BatchSize = 32
const retryInterval = 5 * time.Minute

type Stats struct{ Removed, Referenced, Blocked, Retrying int }

func EnsureSchema(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
 CREATE INDEX IF NOT EXISTS idx_chat_runtime_attachments_path
 ON chat_runtime_attachments(file_path COLLATE NOCASE, session_id);
 CREATE TABLE IF NOT EXISTS chat_runtime_attachment_cleanup (
  file_path TEXT NOT NULL,
  host TEXT NOT NULL,
  snapshot_json TEXT NOT NULL,
  state TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  next_attempt_at INTEGER NOT NULL,
  PRIMARY KEY(host,file_path)
 );
 CREATE INDEX IF NOT EXISTS idx_chat_runtime_attachment_cleanup_due
 ON chat_runtime_attachment_cleanup(host,state,next_attempt_at);
 `)
	if err != nil {
		return err
	}
	return ensureUploadSchema(ctx, tx)
}

// QueueSession must run in the same write transaction as session deletion.
// A failed/ambiguous snapshot becomes a blocked record, not deletion authority.
func QueueSession(ctx context.Context, tx *sql.Tx, sessionID string) ([]string, error) {
	if err := EnsureSchema(ctx, tx); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
 SELECT DISTINCT owned.file_path FROM chat_runtime_attachments AS owned
 WHERE owned.session_id=?
 AND NOT EXISTS(SELECT 1 FROM chat_runtime_attachments AS other
 WHERE other.file_path=owned.file_path COLLATE NOCASE AND other.session_id<>owned.session_id)
 `, sessionID)
	if err != nil {
		return nil, err
	}
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return nil, err
		}
		if path != "" {
			paths = append(paths, path)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		return nil, errors.New("attachment cleanup host unavailable")
	}
	now := time.Now().UnixMilli()
	for _, path := range paths {
		snap, err := capture(path)
		state, reason := "pending", ""
		if err != nil {
			state, reason = "blocked", "snapshot_unverified"
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO chat_runtime_attachment_cleanup
  (file_path,host,snapshot_json,state,last_error,next_attempt_at) VALUES(?,?,?,?,?,?)
  ON CONFLICT(host,file_path) DO NOTHING`, path, host, string(raw), state, reason, now); err != nil {
			return nil, err
		}
	}
	return paths, nil
}

type ticket struct{ path, raw string }

// Collect uses a BEGIN IMMEDIATE write transaction supplied by the caller,
// holding the reference check and deletion in the same SQLite writer boundary.
// Missing files are success: a crash after unlink but before commit is safe.
func Collect(ctx context.Context, tx *sql.Tx) (Stats, error) {
	stats, err := collectReleased(ctx, tx)
	if err != nil {
		return stats, err
	}
	uploads, err := CollectUploads(ctx, tx)
	stats.Removed += uploads.Removed
	stats.Referenced += uploads.Referenced
	stats.Blocked += uploads.Blocked
	stats.Retrying += uploads.Retrying
	return stats, err
}

func collectReleased(ctx context.Context, tx *sql.Tx) (Stats, error) {
	var stats Stats
	host, err := os.Hostname()
	if err != nil || host == "" {
		return stats, errors.New("attachment cleanup host unavailable")
	}
	now := time.Now().UnixMilli()
	rows, err := tx.QueryContext(ctx, `SELECT file_path,snapshot_json FROM chat_runtime_attachment_cleanup
 WHERE host=? AND state='pending' AND next_attempt_at<=? ORDER BY next_attempt_at,file_path LIMIT ?`, host, now, BatchSize)
	if err != nil {
		return stats, err
	}
	var tickets []ticket
	for rows.Next() {
		var t ticket
		if err := rows.Scan(&t.path, &t.raw); err != nil {
			rows.Close()
			return stats, err
		}
		tickets = append(tickets, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return stats, err
	}
	if err := rows.Close(); err != nil {
		return stats, err
	}
	if len(tickets) == 0 {
		return stats, nil
	}
	// Resolve registered aliases once per batch. The product generates absolute
	// unique names; legacy case differences and symlink aliases are retained.
	refs, err := referencePaths(ctx, tx)
	if err != nil {
		return stats, err
	}
	for _, t := range tickets {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		var snap snapshot
		e := json.Unmarshal([]byte(t.raw), &snap)
		state, reason := "", ""
		switch {
		case e != nil || !snap.validFor(t.path):
			state, reason = "blocked", "snapshot_invalid"
		case referenced(refs, t.path, snap):
			stats.Referenced++
		default:
			// A concurrent upload owns the entire private batch, including
			// any pathname a compatibility caller has registered early.
			reserved, err := hasUploadReservation(ctx, tx, snap.Root)
			if err != nil {
				return stats, err
			}
			if reserved {
				state, reason = "pending", "upload_reservation_exists"
				break
			}
			e = remove(snap)
			if e == nil {
				e = removeEmptyReleasedBatch(ctx, refs, snap)
			}
			switch {
			case e == nil:
				stats.Removed++
			case errors.Is(e, errChanged):
				state, reason = "blocked", "file_identity_changed"
			default:
				state, reason = "pending", "filesystem_retry"
			}
		}
		if state == "" {
			_, err = tx.ExecContext(ctx, `DELETE FROM chat_runtime_attachment_cleanup WHERE host=? AND file_path=?`, host, t.path)
		} else {
			if state == "blocked" {
				stats.Blocked++
			} else {
				stats.Retrying++
			}
			_, err = tx.ExecContext(ctx, `UPDATE chat_runtime_attachment_cleanup SET state=?,last_error=?,attempts=attempts+1,next_attempt_at=? WHERE host=? AND file_path=?`, state, reason, now+retryInterval.Milliseconds(), host, t.path)
		}
		if err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func referencePaths(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT file_path FROM chat_runtime_attachments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refs []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		if p == "" {
			continue
		}
		refs = append(refs, filepath.Clean(p))
		if resolved, e := filepath.EvalSymlinks(p); e == nil {
			refs = append(refs, filepath.Clean(resolved))
		}
		if parent, e := filepath.EvalSymlinks(filepath.Dir(p)); e == nil {
			refs = append(refs, filepath.Join(parent, filepath.Base(p)))
		}
	}
	return refs, rows.Err()
}
func referenced(refs []string, path string, s snapshot) bool {
	for _, p := range refs {
		for _, base := range []string{filepath.Clean(path), filepath.Join(s.Root, s.Name)} {
			// Case insensitive protection is conservative on case-sensitive hosts.
			if strings.EqualFold(p, base) || strings.EqualFold(p, base+".frames") || strings.HasPrefix(strings.ToLower(p), strings.ToLower(base+".frames"+string(filepath.Separator))) {
				return true
			}
		}
	}
	return false
}

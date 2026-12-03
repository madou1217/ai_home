package attachmentgc

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const inspectionPathLimit = 10000
const inventoryEntryLimit = 4096
const inventoryCandidateLimit = 50

type QueueSummary struct {
	Pending   int64            `json:"pending"`
	Due       int64            `json:"due"`
	Blocked   int64            `json:"blocked"`
	OtherHost int64            `json:"otherHost"`
	Unknown   int64            `json:"unknown"`
	Reasons   map[string]int64 `json:"reasons"`
}
type ReferenceSummary struct {
	Records     int64 `json:"records"`
	UniquePaths int64 `json:"uniquePaths"`
}
type Inspection struct {
	ObservedAt int64            `json:"observedAt"`
	References ReferenceSummary `json:"references"`
	Releases   QueueSummary     `json:"releases"`
	Uploads    QueueSummary     `json:"uploads"`
	Inventory  Inventory        `json:"inventory"`
}
type inspectionPaths struct {
	registered, tracked map[string]struct{}
	complete            bool
}
type inspectionSnapshot struct {
	Report Inspection
	Paths  inspectionPaths
}

// Inspect obtains a read-only database snapshot, releases it, then observes
// a bounded filesystem scope. It never creates schema, locks, or GC tickets.
// The resulting inventory is advisory, never an authorization to unlink.
func Inspect(ctx context.Context, db *sql.DB, root string) (Inspection, error) {
	snap, err := readInspection(ctx, db)
	if err != nil {
		return Inspection{}, err
	}
	snap.Report.Inventory = inspectInventory(ctx, root, snap.Paths, time.Now())
	if err := ctx.Err(); err != nil {
		return Inspection{}, err
	}
	return snap.Report, nil
}

func readInspection(ctx context.Context, db *sql.DB) (inspectionSnapshot, error) {
	var result inspectionSnapshot
	host, err := os.Hostname()
	if err != nil {
		return result, err
	}
	now := time.Now().UnixMilli()
	result.Report.ObservedAt = now
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT file_path) FROM chat_runtime_attachments`).Scan(&result.Report.References.Records, &result.Report.References.UniquePaths); err != nil {
		return result, err
	}
	result.Report.Releases, err = inspectQueue(ctx, tx, "chat_runtime_attachment_cleanup", host, now)
	if err != nil {
		return result, err
	}
	result.Report.Uploads, err = inspectQueue(ctx, tx, "chat_runtime_attachment_uploads", host, now)
	if err != nil {
		return result, err
	}
	paths := inspectionPaths{registered: map[string]struct{}{}, tracked: map[string]struct{}{}, complete: true}
	for _, source := range []struct {
		query  string
		dest   map[string]struct{}
		upload bool
	}{
		{`SELECT DISTINCT file_path FROM chat_runtime_attachments LIMIT 10001`, paths.registered, false},
		{`SELECT file_path FROM chat_runtime_attachment_cleanup LIMIT 10001`, paths.tracked, false},
		{`SELECT record_json FROM chat_runtime_attachment_uploads LIMIT 10001`, paths.tracked, true},
	} {
		rows, err := tx.QueryContext(ctx, source.query)
		if err != nil {
			return result, err
		}
		n := 0
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				rows.Close()
				return result, err
			}
			n++
			if n > inspectionPathLimit {
				paths.complete = false
				break
			}
			if source.upload {
				var rec uploadRecord
				if json.Unmarshal([]byte(value), &rec) != nil || !rec.valid() {
					paths.complete = false
					continue
				}
				value = rec.Path
			}
			if !cleanAbsolute(value) {
				paths.complete = false
				continue
			}
			source.dest[filepath.Clean(value)] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return result, err
		}
		if err := rows.Close(); err != nil {
			return result, err
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	// Alias resolution happens outside the database transaction.
	for _, m := range []map[string]struct{}{paths.registered, paths.tracked} {
		for p := range m {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if real, e := filepath.EvalSymlinks(p); e == nil {
				m[filepath.Clean(real)] = struct{}{}
			} else if !os.IsNotExist(e) {
				paths.complete = false
			}
			if parent, e := filepath.EvalSymlinks(filepath.Dir(p)); e == nil {
				m[filepath.Join(parent, filepath.Base(p))] = struct{}{}
			} else if !os.IsNotExist(e) {
				paths.complete = false
			}
		}
	}
	result.Paths = paths
	return result, nil
}

func inspectQueue(ctx context.Context, tx *sql.Tx, table, host string, now int64) (QueueSummary, error) {
	out := QueueSummary{Reasons: map[string]int64{}}
	// Table names are static, internal constants, not request parameters.
	rows, err := tx.QueryContext(ctx, `SELECT CASE WHEN host=? THEN 1 ELSE 0 END,state,last_error,
 COUNT(*), SUM(CASE WHEN next_attempt_at<=? THEN 1 ELSE 0 END)
 FROM `+table+` GROUP BY 1,2,3`, host, now)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var local int
		var state, reason string
		var n, due int64
		if err := rows.Scan(&local, &state, &reason, &n, &due); err != nil {
			return out, err
		}
		if local == 0 {
			out.OtherHost += n
			continue
		}
		switch state {
		case "pending":
			out.Pending += n
			out.Due += due
		case "blocked":
			out.Blocked += n
		default:
			out.Unknown += n
		}
		if reason != "" {
			out.Reasons[inspectionReason(reason)] += n
		}
	}
	return out, rows.Err()
}
func inspectionReason(s string) string {
	switch strings.TrimSpace(s) {
	case "snapshot_unverified", "snapshot_invalid", "file_identity_changed", "filesystem_retry", "upload_record_invalid", "upload_has_reference", "upload_identity_changed", "upload_active", "upload_reservation_exists":
		return strings.TrimSpace(s)
	default:
		return "other"
	}
}

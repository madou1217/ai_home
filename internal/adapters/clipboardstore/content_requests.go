package clipboardstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
)

// ContentRequestDetails excludes expired requests, deleted history, and durable
// materialization receipts. Missing user files must not resurrect old requests.
func (s *Store) ContentRequestDetails(ctx context.Context, sha string, limit int) ([]clipboard.ContentRequest, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	// Walk the small request queue in time order. An ordinary join can make
	// SQLite scan and sort the entire active history even on an empty poll.
	query := `SELECT r.sha256, r.requested_at_ms FROM clipboard_requests r
 WHERE r.requested_at_ms > ? AND EXISTS (
   SELECT 1 FROM clipboard_items i WHERE i.sha256 = r.sha256 AND i.deleted = 0 AND i.materialized = 0
 )`
	args := []any{time.Now().Add(-clipboard.ContentRequestTTL).UnixMilli()}
	if sha = strings.ToLower(strings.TrimSpace(sha)); sha != "" {
		query += ` AND r.sha256 = ?`
		args = append(args, sha)
	}
	query += ` ORDER BY r.requested_at_ms ASC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	requests := make([]clipboard.ContentRequest, 0, limit)
	for rows.Next() {
		var request clipboard.ContentRequest
		if err := rows.Scan(&request.SHA256, &request.RequestedAtMs); err != nil {
			return nil, err
		}
		requests = append(requests, request)
	}
	return requests, rows.Err()
}

// ContentRequestStatus checks one transfer guard in a single snapshot. The
// durable receipt survives removal of the request; deleted items never qualify.
func (s *Store) ContentRequestStatus(ctx context.Context, sha string) ([]clipboard.ContentRequest, bool, error) {
	const query = `SELECT i.materialized, r.requested_at_ms FROM clipboard_items i
 LEFT JOIN clipboard_requests r ON r.sha256 = i.sha256 AND r.requested_at_ms > ?
 WHERE i.sha256 = ? AND i.deleted = 0`
	sha = strings.ToLower(strings.TrimSpace(sha))
	var materialized int
	var requested sql.NullInt64
	cutoff := time.Now().Add(-clipboard.ContentRequestTTL).UnixMilli()
	err := s.db.QueryRowContext(ctx, query, cutoff, sha).Scan(&materialized, &requested)
	if errors.Is(err, sql.ErrNoRows) {
		return []clipboard.ContentRequest{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if materialized != 0 || !requested.Valid {
		return []clipboard.ContentRequest{}, materialized != 0, nil
	}
	return []clipboard.ContentRequest{{SHA256: sha, RequestedAtMs: requested.Int64}}, false, nil
}

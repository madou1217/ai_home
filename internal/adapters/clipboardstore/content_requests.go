package clipboardstore

import (
	"context"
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
	query := `SELECT r.sha256, r.requested_at_ms FROM clipboard_requests r
 JOIN clipboard_items i ON i.sha256 = r.sha256
 WHERE r.requested_at_ms > ? AND i.deleted = 0 AND i.materialized = 0`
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

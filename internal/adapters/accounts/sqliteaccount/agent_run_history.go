package sqliteaccount

import (
	"context"
	"math"
	"strconv"

	"github.com/madou1217/ai_home/core/usageledger"
)

// QueryRecentAgentRuns is the first indexed page.
func (s *Store) QueryRecentAgentRuns(ctx context.Context) (usageledger.RunHistory, error) {
	return s.QueryAgentRunHistoryPage(ctx, 0)
}

// Descending first surviving association ID, not last activity. Appending
// facts to an existing run will not move it across a cursor boundary.
// Deletion of facts can move/remove entries; pages are not a frozen snapshot.
func (s *Store) QueryAgentRunHistoryPage(ctx context.Context, before int64) (usageledger.RunHistory, error) {
	out := usageledger.RunHistory{Entries: make([]usageledger.RunHistoryEntry, 0), Order: "first_association_desc"}
	if s == nil || s.db == nil || ctx == nil || before < 0 {
		return out, usageledger.ErrInvalidQuery
	}
	if before == 0 {
		before = math.MaxInt64
	}
	rows, err := s.db.QueryContext(ctx, `SELECT h.run_id,h.first_usage_id,u.occurred_at_ms
 FROM usage_run_history h JOIN usage_ledger u ON u.usage_id=h.first_usage_id
 WHERE h.first_usage_id<? ORDER BY h.first_usage_id DESC LIMIT ?`, before, usageledger.RunHistoryLimit+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var last int64
	for rows.Next() {
		var r usageledger.RunHistoryEntry
		var id int64
		if err := rows.Scan(&r.RunID, &id, &r.AtMS); err != nil {
			return out, err
		}
		if out.Examined == usageledger.RunHistoryLimit {
			out.ResultTruncated = true
			out.NextCursor = strconv.FormatInt(last, 10)
			break
		}
		out.Examined++
		last = id
		if !usageledger.ValidAgentRunID(r.RunID) || id <= 0 || r.AtMS < 0 {
			out.Skipped++
			continue
		}
		out.Entries = append(out.Entries, r)
	}
	return out, rows.Err()
}

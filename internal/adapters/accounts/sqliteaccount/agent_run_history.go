package sqliteaccount

import (
	"context"
	"github.com/madou1217/ai_home/core/usageledger"
)

// QueryRecentAgentRuns walks the newest association primary keys, bounded
// independently of ledger size. Do not aggregate a truncated fact window.
func (s *Store) QueryRecentAgentRuns(ctx context.Context) (usageledger.RunHistory, error) {
	out := usageledger.RunHistory{Entries: make([]usageledger.RunHistoryEntry, 0)}
	if s == nil || s.db == nil || ctx == nil {
		return out, usageledger.ErrInvalidQuery
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.run_id,u.occurred_at_ms FROM
 (SELECT usage_id,run_id FROM usage_agent_runs ORDER BY usage_id DESC LIMIT ?) a
 JOIN usage_ledger u ON u.usage_id=a.usage_id ORDER BY a.usage_id DESC`, usageledger.RunHistoryScanLimit+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	seen := make(map[string]bool)
	for rows.Next() {
		if out.Examined == usageledger.RunHistoryScanLimit {
			out.ScanTruncated = true
			break
		}
		out.Examined++
		var entry usageledger.RunHistoryEntry
		if err := rows.Scan(&entry.RunID, &entry.AtMS); err != nil {
			return out, err
		}
		if !usageledger.ValidAgentRunID(entry.RunID) || entry.AtMS < 0 {
			out.Skipped++
			continue
		}
		if seen[entry.RunID] {
			continue
		}
		seen[entry.RunID] = true
		if len(out.Entries) == usageledger.RunHistoryLimit {
			out.ResultTruncated = true
			continue
		}
		out.Entries = append(out.Entries, entry)
	}
	return out, rows.Err()
}

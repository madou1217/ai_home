package managementops

import (
	"context"

	"github.com/madou1217/ai_home/core/usageledger"
)

// QueryNativeSessionUsage reads the existing indexed scanner projection. It
// deliberately excludes gateway, import, and native-session-done rows: the
// native JSONL observations may themselves mirror gateway requests, so this
// source-specific view must never be added to gateway Run totals.
// The ordinary canonical dashboard remains the cross-source aggregation owner.
func (s *UsageStore) QueryNativeSessionUsage(ctx context.Context, provider, sessionID string) ([]usageledger.NativeSessionUsage, error) {
	if s == nil || s.db == nil || ctx == nil || !usageledger.ValidNativeSession(provider, sessionID) {
		return nil, usageledger.ErrInvalidQuery
	}
	rows, err := s.db.QueryContext(ctx, `SELECT model, COUNT(*),
 SUM(input_tokens) + SUM(cache_read_input_tokens) + SUM(cache_creation_input_tokens),
 SUM(output_tokens) + SUM(reasoning_output_tokens),
 SUM(cache_read_input_tokens), SUM(cache_creation_input_tokens), SUM(reasoning_output_tokens), SUM(total_tokens),
 MIN(timestamp_ms), MAX(timestamp_ms), COUNT(DISTINCT NULLIF(account_ref,'')),
 SUM(CASE WHEN account_ref='' THEN 1 ELSE 0 END)
 FROM model_usage_records WHERE provider=? AND session_id=? AND source_kind='session_jsonl'
 GROUP BY model ORDER BY model LIMIT 101`, provider, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]usageledger.NativeSessionUsage, 0)
	for rows.Next() {
		if len(out) == 100 {
			return nil, usageledger.ErrInvalidQuery
		}
		var r usageledger.NativeSessionUsage
		if err := rows.Scan(&r.Model, &r.Observations, &r.InputTokens, &r.OutputTokens, &r.CacheReadInputTokens, &r.CacheWriteInputTokens, &r.ReasoningOutputTokens, &r.TotalTokens, &r.FirstAtMS, &r.LastAtMS, &r.AccountCount, &r.UnattributedObservations); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

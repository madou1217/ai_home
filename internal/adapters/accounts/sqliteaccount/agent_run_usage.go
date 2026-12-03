package sqliteaccount

import (
	"context"

	"github.com/madou1217/ai_home/core/usageledger"
)

// QueryAgentRunUsage uses the narrow indexed ID lookup, not a full history
// scan or a second accounting pipeline. Results are grouped by client scope.
func (s *Store) QueryAgentRunUsage(ctx context.Context, id string) ([]usageledger.AgentRunStats, error) {
	if s == nil || s.db == nil || ctx == nil || !usageledger.ValidAgentRunID(id) {
		return nil, usageledger.ErrInvalidQuery
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.run_id,a.client_scope,COUNT(*),
 SUM(u.input_tokens),SUM(u.output_tokens),SUM(u.cached_input_tokens),SUM(u.cache_write_input_tokens),SUM(u.reasoning_tokens),SUM(u.total_tokens),
 MIN(u.occurred_at_ms),MAX(u.occurred_at_ms),COUNT(DISTINCT u.account_ref)
 FROM usage_agent_runs a JOIN usage_ledger u ON u.usage_id=a.usage_id
 WHERE a.run_id=? GROUP BY a.run_id,a.client_scope ORDER BY a.client_scope LIMIT 101`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]usageledger.AgentRunStats, 0)
	for rows.Next() {
		var r usageledger.AgentRunStats
		if err := rows.Scan(&r.RunID, &r.ClientScope, &r.Calls, &r.InputTokens, &r.OutputTokens, &r.CacheReadInputTokens, &r.CacheWriteInputTokens, &r.ReasoningOutputTokens, &r.TotalTokens, &r.FirstAtMS, &r.LastAtMS, &r.AccountCount); err != nil {
			return nil, err
		}
		if len(out) == 100 {
			return nil, usageledger.ErrInvalidQuery
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

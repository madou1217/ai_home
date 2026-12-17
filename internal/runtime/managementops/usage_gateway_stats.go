package managementops

import (
	"context"
	"database/sql"
)

// A gateway-only ledger already contains priced, canonical rows. Avoid building
// hourly models and sessions on the first scalar read after startup. Bound the
// work even for dense windows; larger histories still use the rollup planner.
const maxGatewayStatsRows = 64 * 1024

func (s *UsageStore) tryGatewayStats(ctx context.Context, q UsageQuery) (UsageStatsSummary, bool, error) {
	var stats UsageStatsSummary
	if q.GatewayOnly {
		conn, err := s.db.Conn(ctx)
		if err != nil {
			return stats, false, err
		}
		defer conn.Close()
		stats, err = s.readGatewayStats(ctx, conn, q)
		return stats, err == nil, err
	}
	if q.Model != "" || q.SessionID != "" || q.FromMS < 0 || q.ToMS-q.FromMS >= 31*24*rollupHourMS {
		return stats, false, nil
	}
	first, end := fullHourWindow(q.FromMS, q.ToMS)
	// Keep the existing background rollup work for cold monthly queries, but
	// release the read snapshot and connection before queueing a writer.
	var backfill bool
	defer func() {
		if backfill {
			s.scheduleRollupMaterialization(first, end)
		}
	}()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return stats, false, err
	}
	defer conn.Close()
	snapshot, err := beginProjectionReadSnapshot(ctx, conn)
	if err != nil {
		return stats, false, err
	}
	defer snapshot.close()

	// A complete, clean hourly rollup is cheaper than rescanning the ledger.
	// This is only a hint: the existing planner still validates it before use.
	if first == q.FromMS && end-1 == q.ToMS {
		var covered bool
		err := conn.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM model_usage_rollup_coverage WHERE start_hour_ms <= ?1 AND end_hour_ms >= ?2)
			AND NOT EXISTS (SELECT 1 FROM model_usage_rollup_dirty_hours WHERE hour_ms >= ?1 AND hour_ms < ?2)`,
			first, end).Scan(&covered)
		if covered || (err != nil && !isSQLiteMissingTable(err)) {
			return stats, false, ctx.Err()
		}
	}

	if ok, err := gatewayOnlyWindow(ctx, conn, q); !ok || err != nil {
		return stats, false, err
	}
	stats, err = s.readGatewayStats(ctx, conn, q)
	backfill = err == nil && q.ToMS-q.FromMS >= coldDashboardMinSpanMS-1
	return stats, err == nil, err
}

func (s *UsageStore) readGatewayStats(ctx context.Context, conn *sql.Conn, q UsageQuery) (UsageStatsSummary, error) {
	var stats UsageStatsSummary
	where, args := gatewayWhere(q, true)
	var coverage GatewayCoverage
	err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*), COUNT(DISTINCT CASE WHEN session_id <> '' THEN provider || char(0) || session_id END),
			COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_read_input_tokens), 0), COALESCE(SUM(cache_creation_input_tokens), 0),
			COALESCE(SUM(reasoning_output_tokens), 0), COALESCE(SUM(total_tokens), 0), COALESCE(SUM(cost_usd), 0),
			COUNT(*) FILTER (WHERE `+gatewayMissingSession+`),
			COALESCE(SUM(total_tokens) FILTER (WHERE `+gatewayMissingSession+`), 0),
			COUNT(*) FILTER (WHERE `+gatewayMissingCost+`)
		FROM model_usage_records u WHERE `+where, args...).Scan(&stats.TotalCalls, &stats.TotalSessions,
		&stats.InputTokens, &stats.OutputTokens, &stats.CacheReadInputTokens, &stats.CacheCreationInputTokens,
		&stats.ReasoningOutputTokens, &stats.TotalTokens, &stats.TotalCostUSD,
		&coverage.CallsWithoutSession, &coverage.TokensWithoutSession, &coverage.CallsWithoutCost)
	if err != nil {
		return UsageStatsSummary{}, err
	}
	if q.GatewayOnly {
		stats.GatewayCoverage = &coverage
	}
	stats.TotalCostUSD = NormalizeUsageCostUSD(stats.TotalCostUSD)
	return stats, nil
}

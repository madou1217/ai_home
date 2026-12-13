package managementops

import "context"

// A gateway-only ledger already contains priced, canonical rows. Avoid building
// hourly models and sessions on the first scalar read after startup. Bound the
// work even for dense windows; larger histories still use the rollup planner.
const maxGatewayStatsRows = 64 * 1024

func (s *UsageStore) tryGatewayStats(ctx context.Context, q UsageQuery) (UsageStatsSummary, bool, error) {
	var stats UsageStatsSummary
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

	// Check the whole attribution neighborhood, not just the selected provider:
	// a scanner row outside the requested window may suppress a proxy row inside.
	// Keep this check and the aggregate on one snapshot, including concurrent imports.
	from, to := queryAttributionBounds(q)
	var needsProjection bool
	err = conn.QueryRowContext(ctx, `
		SELECT CASE
			WHEN EXISTS (SELECT 1 FROM model_usage_file_state) THEN 1
			WHEN EXISTS (SELECT 1 FROM model_usage_prompt_events) THEN 1
			WHEN EXISTS (SELECT 1 FROM model_usage_records WHERE timestamp_ms BETWEEN ?1 AND ?2 LIMIT 1 OFFSET ?3) THEN 1
			ELSE EXISTS (SELECT 1 FROM model_usage_records WHERE timestamp_ms BETWEEN ?1 AND ?2
				AND (source_kind <> 'server_go_gateway' OR event_key NOT GLOB 'go-ledger:v1:*'))
		END`, from, to, maxGatewayStatsRows).Scan(&needsProjection)
	if err != nil || needsProjection {
		return stats, false, err
	}

	err = conn.QueryRowContext(ctx, `
		SELECT COUNT(*), COUNT(DISTINCT CASE WHEN session_id <> '' THEN provider || char(0) || session_id END),
			COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_read_input_tokens), 0), COALESCE(SUM(cache_creation_input_tokens), 0),
			COALESCE(SUM(reasoning_output_tokens), 0), COALESCE(SUM(total_tokens), 0), COALESCE(SUM(cost_usd), 0)
		FROM model_usage_records WHERE timestamp_ms BETWEEN ?1 AND ?2 AND (?3 = '' OR provider = ?3)`,
		q.FromMS, q.ToMS, q.Provider).Scan(&stats.TotalCalls, &stats.TotalSessions,
		&stats.InputTokens, &stats.OutputTokens, &stats.CacheReadInputTokens, &stats.CacheCreationInputTokens,
		&stats.ReasoningOutputTokens, &stats.TotalTokens, &stats.TotalCostUSD)
	if err != nil {
		return UsageStatsSummary{}, false, err
	}
	stats.TotalCostUSD = NormalizeUsageCostUSD(stats.TotalCostUSD)
	backfill = q.ToMS-q.FromMS >= coldDashboardMinSpanMS-1
	return stats, true, nil
}

package managementops

import (
	"context"
	"database/sql"
)

// The journal and the gateway panels must use the same facts, even when a
// matching local session has been imported. Never join by a client request ID.
const gatewayMissingSession = `u.session_id = ''`
const gatewayMissingCost = `u.cost_usd <= 0`
const gatewayFact = `u.source_kind GLOB 'server_*'`
const gatewayModel = `coalesce(nullif(trim(u.model),''),'` + legacyUnknownModel + `')`

func gatewayWhere(q UsageQuery, filterModel bool) (string, []any) {
	where := `u.timestamp_ms BETWEEN ? AND ? AND ` + gatewayFact
	args := []any{q.FromMS, q.ToMS}
	if q.Provider != "" {
		// Do not walk the entire provider history instead of the timestamp index.
		where += ` AND +u.provider = ?`
		args = append(args, q.Provider)
	}
	if q.SessionID != "" {
		where += ` AND u.session_id = ?`
		args = append(args, q.SessionID)
	}
	if filterModel && q.Model != "" {
		where += ` AND ` + gatewayModel + ` = ?`
		args = append(args, q.Model)
	}
	return where, args
}

const gatewaySums = `count(*), sum(input_tokens), sum(output_tokens), sum(cache_read_input_tokens),
 sum(cache_creation_input_tokens), sum(reasoning_output_tokens), sum(total_tokens), sum(cost_usd)`

// A read-only, single snapshot alternative to building hourly attribution
// rollups only to discard them when every hour straddles a trend bucket.
// Fold compact groups rather than decoding one Go object for every request.
func (s *UsageStore) gatewayPanels(ctx context.Context, q UsageQuery, policy coldPanelPolicy) (UsageDashboardShard, bool, error) {
	var sh UsageDashboardShard
	if !q.GatewayOnly && (q.SessionID != "" || q.ToMS-q.FromMS >= coldDashboardMinSpanMS-1) {
		return sh, false, nil
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return sh, false, err
	}
	defer conn.Close()
	snapshot, err := beginProjectionReadSnapshot(ctx, conn)
	if err != nil {
		return sh, false, err
	}
	defer snapshot.close()
	if !q.GatewayOnly {
		ok, err := gatewayOnlyWindow(ctx, conn, q)
		if err != nil || !ok {
			return sh, false, err
		}
	}
	origin, bucket, from, to := ResolveUsageTrend(q.FromMS, q.ToMS, 0, 0)
	opts := usagePanelOptions{provider: q.Provider, model: q.Model, needStats: policy.needStats, needModels: policy.needModels,
		needModelOptions: policy.needModelOptions && q.Model != "", needSessions: policy.needSessions, needTrend: policy.needTrend,
		trendOriginMS: origin, trendBucketMS: bucket, trendFromMS: from, trendToMS: to}
	acc := newUsagePanelAccumulator(opts)
	if !policy.needTrend {
		bucket = to - from + 1
	}
	where, args := gatewayWhere(q, !opts.needModelOptions)
	rows, err := conn.QueryContext(ctx, `SELECT (timestamp_ms-?)/?,provider,`+gatewayModel+`,account_ref,session_id,
 `+gatewaySums+`,count(*) FILTER (WHERE `+gatewayMissingCost+`),min(timestamp_ms),max(timestamp_ms),max(project),max(cwd),max(git_branch)
 FROM model_usage_records u WHERE `+where+` GROUP BY 1,2,3,4,5`, append([]any{origin, bucket}, args...)...)
	if err != nil {
		return sh, false, err
	}
	defer rows.Close()
	var coverage GatewayCoverage
	for rows.Next() {
		var g usageBreakdownGroup
		var slot, first, last int64
		var withoutCost int
		var session, project, cwd, branch string
		if err := rows.Scan(&slot, &g.provider, &g.model, &g.accountRef, &session, &g.calls, &g.inputTokens, &g.outputTokens, &g.cacheReadInputTokens, &g.cacheCreationInputTokens, &g.reasoningOutputTokens, &g.totalTokens, &g.costUSD, &withoutCost, &first, &last, &project, &cwd, &branch); err != nil {
			return sh, false, err
		}
		acc.addRollupModelRow(origin+slot*bucket, g.provider, g.model, g.accountRef, g.calls, g.inputTokens, g.outputTokens, g.cacheReadInputTokens, g.cacheCreationInputTokens, g.reasoningOutputTokens, g.totalTokens, g.costUSD, policy.needTrend)
		if q.Model == "" || g.model == q.Model {
			// Model options include other models; the coverage counters must not.
			if session == "" {
				coverage.CallsWithoutSession += g.calls
				coverage.TokensWithoutSession += g.totalTokens
			}
			coverage.CallsWithoutCost += withoutCost
			acc.addSessionAggregate(g.provider, session, g.accountRef, g.calls, g.inputTokens, g.outputTokens, g.cacheReadInputTokens, g.cacheCreationInputTokens, g.reasoningOutputTokens, g.totalTokens, g.costUSD, first, last, project, cwd, branch)
		}
	}
	if err = rows.Err(); err != nil {
		return sh, false, err
	}
	sh.Stats = acc.finalizeStats()
	if q.GatewayOnly && policy.needStats {
		sh.Stats.GatewayCoverage = &coverage
	}
	sh.Models = acc.finalizeModels(false)
	sh.ModelOptions = sh.Models
	if opts.needModelOptions {
		sh.ModelOptions = acc.finalizeModelOptions(false)
	}
	if policy.needTrend {
		sh.Trend = acc.finalizeTrend()
	}
	sh.SessionParts, err = acc.finalizeSessionParts(ctx, conn, true, q.Limit)
	return sh, err == nil, err
}

func (s *UsageStore) gatewayBreakdown(ctx context.Context, q UsageQuery) ([]usageBreakdownGroup, error) {
	where, args := gatewayWhere(q, true)
	rows, err := s.db.QueryContext(ctx, `SELECT provider,account_ref,`+gatewayModel+`,`+gatewaySums+`
 FROM model_usage_records u WHERE `+where+` GROUP BY 1,2,3`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []usageBreakdownGroup
	for rows.Next() {
		var g usageBreakdownGroup
		if err = rows.Scan(&g.provider, &g.accountRef, &g.model, &g.calls, &g.inputTokens, &g.outputTokens, &g.cacheReadInputTokens, &g.cacheCreationInputTokens, &g.reasoningOutputTokens, &g.totalTokens, &g.costUSD); err != nil {
			return nil, err
		}
		g.accountProvider = g.provider
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

// Only opt a combined query into the shortcut if no scanner or competing
// attribution exists. Eligibility and panel reads must share a DB snapshot.
func gatewayOnlyWindow(ctx context.Context, conn *sql.Conn, q UsageQuery) (bool, error) {
	from, to := queryAttributionBounds(q)
	var needsProjection bool
	err := conn.QueryRowContext(ctx, `
 SELECT CASE
 WHEN EXISTS (SELECT 1 FROM model_usage_file_state) THEN 1
 WHEN EXISTS (SELECT 1 FROM model_usage_prompt_events) THEN 1
 WHEN EXISTS (SELECT 1 FROM model_usage_records WHERE timestamp_ms BETWEEN ?1 AND ?2 LIMIT 1 OFFSET ?3) THEN 1
 ELSE EXISTS (SELECT 1 FROM model_usage_records WHERE timestamp_ms BETWEEN ?1 AND ?2 AND (source_kind <> 'server_go_gateway' OR event_key NOT GLOB 'go-ledger:v1:*'))
 END`, from, to, maxGatewayStatsRows).Scan(&needsProjection)
	return !needsProjection, err
}

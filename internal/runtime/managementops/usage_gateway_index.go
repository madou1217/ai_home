package managementops

import (
	"context"
	"database/sql"
	"strings"
)

// Order just the gateway facts by a common subdivision of the long-window
// trend buckets. SQLite can stream groups from this covering index instead
// of copying every request, its paths and its token fields into a temp tree.
const gatewaySliceMS = 15 * 60 * 1000
const gatewaySlice = `timestamp_ms/900000`
const gatewayIndex = `idx_model_usage_gateway_slice`
const createGatewayReadIndex = `CREATE INDEX IF NOT EXISTS ` + gatewayIndex + ` ON model_usage_records(
 ` + gatewaySlice + `,provider,model,account_ref,session_id,timestamp_ms,input_tokens,output_tokens,
 cache_read_input_tokens,cache_creation_input_tokens,reasoning_output_tokens,total_tokens,cost_usd,
 project,cwd,git_branch) WHERE source_kind GLOB 'server_*'`

func (s *UsageStore) ensureGatewayReadIndex(ctx context.Context) error {
	build, cancel := context.WithTimeout(ctx, usageObservationCoverBuildTimeout)
	defer cancel()
	if _, err := s.db.ExecContext(build, createGatewayReadIndex); err != nil {
		_, err = failOrSkipReadIndex(ctx, "create "+gatewayIndex, err)
		return err
	}
	return ctx.Err()
}

const gatewayPanelFields = gatewaySums + `,count(*) FILTER (WHERE ` + gatewayMissingCost + `),min(timestamp_ms),max(timestamp_ms),max(project),max(cwd),max(git_branch)`

// An interrupted index build (e.g. low disk space) must not disable reads.
// Do not repeat cancelled or failed queries as a second full scan.
func gatewayIndexUnavailable(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "no such index: "+gatewayIndex) || strings.Contains(err.Error(), "no query solution"))
}

const gatewaySliceWhere = ` AND ` + gatewaySlice + ` BETWEEN ? AND ?`

func gatewayPanelRows(ctx context.Context, conn *sql.Conn, q UsageQuery, opts usagePanelOptions) (*sql.Rows, error) {
	where, args := gatewayWhere(q, !opts.needModelOptions)
	const fields = `SELECT provider,` + gatewayModel + `,account_ref,session_id,` + gatewayPanelFields + ` FROM model_usage_records u `
	// Each group belongs to exactly one point, so MIN(timestamp_ms) is a
	// representative timestamp for the accumulator. Keep inclusive raw bounds
	// even on the slice path: the current slice can be only partly in range.
	aligned := opts.trendOriginMS%gatewaySliceMS == 0 && opts.trendBucketMS%gatewaySliceMS == 0
	if q.SessionID == "" && (!opts.needTrend || aligned) {
		rows, err := conn.QueryContext(ctx, fields+`INDEXED BY `+gatewayIndex+` WHERE `+where+gatewaySliceWhere+`
    GROUP BY `+gatewaySlice+`,provider,model,account_ref,session_id`, append(args, q.FromMS/gatewaySliceMS, q.ToMS/gatewaySliceMS)...)
		if !gatewayIndexUnavailable(err) {
			return rows, err
		}
	}
	group := ` GROUP BY 1,2,3,4`
	if opts.needTrend {
		group += `,(timestamp_ms-?)/?`
		args = append(args, opts.trendOriginMS, opts.trendBucketMS)
	}
	return conn.QueryContext(ctx, fields+`WHERE `+where+group, args...)
}

// Reduce each account/model in index order before the final (small) sort.
// A session drilldown is more selective through the session/time index.
func gatewayBreakdownRows(ctx context.Context, db *sql.DB, q UsageQuery) (*sql.Rows, error) {
	where, args := gatewayWhere(q, true)
	if q.SessionID == "" {
		rows, err := db.QueryContext(ctx, `WITH slices(provider,account_ref,model,calls,input,output,cache_read,cache_create,reasoning,total,cost) AS (
    SELECT provider,account_ref,`+gatewayModel+`,`+gatewaySums+`
    FROM model_usage_records u INDEXED BY `+gatewayIndex+` WHERE `+where+gatewaySliceWhere+`
    GROUP BY `+gatewaySlice+`,provider,model,account_ref
   ) SELECT provider,account_ref,model,sum(calls),sum(input),sum(output),sum(cache_read),sum(cache_create),sum(reasoning),sum(total),sum(cost)
   FROM slices GROUP BY 1,2,3`, append(args, q.FromMS/gatewaySliceMS, q.ToMS/gatewaySliceMS)...)
		if !gatewayIndexUnavailable(err) {
			return rows, err
		}
	}
	return db.QueryContext(ctx, `SELECT provider,account_ref,`+gatewayModel+`,`+gatewaySums+`
  FROM model_usage_records u WHERE `+where+` GROUP BY 1,2,3`, args...)
}

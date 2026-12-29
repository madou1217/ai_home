package managementops

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/application/gatewaytraffic"
	"github.com/madou1217/ai_home/internal/runtime/nettrace"
)

// Metering and delivery are different populations, not two sets to add.
// A failed generation can have partial usage, a successful one none at all.
type RequestFilter struct {
	View, Cursor, RequestID, AccountRef, Endpoint string
	FirstID, LastID                               int64
}
type RequestPage struct {
	View       string
	Rows       []UsageRequestRow
	NextCursor string
	Totals     RequestPageTotals
}

// RequestPageTotals describes the complete filtered population. Rows are only
// one cursor page and must never be used to derive the range totals in the UI.
type RequestPageTotals struct {
	Total       int   `json:"total"`
	Succeeded   int   `json:"succeeded"`
	Failed      int   `json:"failed"`
	Unobserved  int   `json:"unobserved"`
	WithUsage   int   `json:"withUsage"`
	TotalTokens int64 `json:"totalTokens"`
}

const conversationEndpointSQL = `g.endpoint IN ('/v1/responses','/v1/messages','/v1/chat/completions')`

// Keep the ordering key, exact filters and join direction bound to the same
// population. The gap views are subsets of usage, not of delivery results.
func (filter RequestFilter) ledgerView() bool {
	return filter.View == "usage" || filter.View == "without-session" || filter.View == "without-cost"
}

func (filter RequestFilter) where(q UsageQuery) (string, []any, error) {
	source := "g."
	if filter.ledgerView() {
		source = "u."
	}
	if historyLabel(filter.RequestID) != filter.RequestID || filter.AccountRef != "" && !isValidAccountRef(filter.AccountRef) || len(q.SessionID) > 256 || len(q.Model) > 256 || len(q.Provider) > 64 {
		return "", nil, ErrInvalidUsageQuery
	}
	terms := []string{source + "timestamp_ms BETWEEN ? AND ?"}
	args := []any{q.FromMS, q.ToMS}
	if filter.Endpoint != "" {
		if filter.ledgerView() || gatewaytraffic.ConversationEndpoint(filter.Endpoint) != filter.Endpoint {
			return "", nil, ErrInvalidUsageQuery
		}
		terms = append(terms, "g.endpoint = ?")
		args = append(args, filter.Endpoint)
	}
	if filter.ledgerView() {
		terms = append(terms, "(g.id IS NULL OR "+conversationEndpointSQL+")")
	} else {
		terms = append(terms, conversationEndpointSQL)
	}
	if filter.FirstID != 0 || filter.LastID != 0 {
		if filter.ledgerView() || filter.FirstID < 1 || filter.LastID < filter.FirstID {
			return "", nil, ErrInvalidUsageQuery
		}
		terms = append(terms, "g.id BETWEEN ? AND ?")
		args = append(args, filter.FirstID, filter.LastID)
	}
	for _, pair := range [][2]string{{"provider", q.Provider}, {"model", q.Model}, {"session_id", q.SessionID}, {"account_ref", filter.AccountRef}, {"request_id", filter.RequestID}} {
		if pair[1] != "" {
			if source == "g." {
				terms = append(terms, source+pair[0]+" <> ''")
			}
			column := source + pair[0]
			if source == "u." && pair[0] == "model" {
				column = gatewayModel
			}
			if source == "u." && pair[0] == "provider" {
				column = "+" + column
			}
			terms = append(terms, column+" = ?")
			args = append(args, pair[1])
		}
	}
	if filter.Cursor != "" {
		rawTime, rawID, ok := strings.Cut(filter.Cursor, ":")
		at, e1 := strconv.ParseInt(rawTime, 10, 64)
		id, e2 := strconv.ParseInt(rawID, 10, 64)
		if !ok || e1 != nil || e2 != nil || at < q.FromMS || at > q.ToMS || id < 1 {
			return "", nil, ErrInvalidUsageQuery
		}
		terms = append(terms, "("+source+"timestamp_ms,"+source+"id) < (?,?)")
		args = append(args, at, id)
	}
	if filter.ledgerView() {
		terms = append(terms, gatewayFact)
	}
	switch filter.View {
	case "all", "usage":
	case "without-session":
		terms = append(terms, gatewayMissingSession)
	case "without-cost":
		terms = append(terms, gatewayMissingCost)
	case "failed":
		terms = append(terms, "g.error_code <> ''")
	case "succeeded":
		terms = append(terms, "g.error_code = ''")
	default:
		return "", nil, ErrInvalidUsageQuery
	}
	return strings.Join(terms, " AND "), args, nil
}

// Read one extra row rather than counting or sorting the entire history.
// Always page by the source's own timestamp and immutable primary key. Do
// not collapse distinct facts sharing an empty or reused request ID.
func (s *UsageStore) RequestPage(ctx context.Context, query UsageQuery, filter RequestFilter) (RequestPage, error) {
	if s == nil || s.db == nil {
		return RequestPage{}, ErrUsageUnavailable
	}
	q := normalizeUsageQueryBounds(query)
	prefix, source, join := "request:", "g.", `gateway_request_results g LEFT JOIN model_usage_records u ON u.event_key=g.event_key`
	if filter.ledgerView() {
		prefix, source, join = "usage:", "u.", `model_usage_records u LEFT JOIN gateway_request_results g ON g.event_key=u.event_key`
	}
	whereSQL, whereArgs, err := filter.where(q)
	if err != nil {
		return RequestPage{}, err
	}
	// A cursor selects the next rows, never a smaller population for the
	// summary. Keep all other filters, including the pinned home window.
	totalFilter := filter
	totalFilter.Cursor = ""
	totalWhere, totalArgs, err := totalFilter.where(q)
	if err != nil {
		return RequestPage{}, err
	}
	countSQL := fmt.Sprintf(`SELECT COUNT(*),
 COALESCE(SUM(CASE WHEN g.error_code <> '' THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN g.error_code = '' AND g.endpoint <> '' THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN g.id IS NULL OR (g.error_code = '' AND g.endpoint = '') THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN u.id IS NOT NULL THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN u.id IS NOT NULL THEN u.total_tokens ELSE 0 END),0)
 FROM %[1]s WHERE %[2]s`, join, totalWhere)
	var totals RequestPageTotals
	if err := s.db.QueryRowContext(ctx, countSQL, totalArgs...).Scan(
		&totals.Total, &totals.Failed, &totals.Succeeded, &totals.Unobserved, &totals.WithUsage, &totals.TotalTokens,
	); err != nil {
		return RequestPage{}, err
	}
	sqlText := fmt.Sprintf(`SELECT %[1]sid, %[1]stimestamp_ms, %[1]srequest_id, %[1]sprovider, %[1]saccount_ref,
 %[1]ssession_id, %[1]smodel, coalesce(u.source_kind,'gateway_result'),u.id IS NOT NULL,
 coalesce(u.input_tokens,0),coalesce(u.output_tokens,0),coalesce(u.cache_read_input_tokens,0),
 coalesce(u.cache_creation_input_tokens,0),coalesce(u.reasoning_output_tokens,0),coalesce(u.total_tokens,0),coalesce(u.cost_usd,0),
 coalesce(g.effort,''),coalesce(g.endpoint,''),coalesce(g.transport,''),coalesce(g.duration_ms,0),coalesce(g.status,0),coalesce(g.error_code,'')
 FROM %[2]s WHERE %[3]s ORDER BY %[1]stimestamp_ms DESC,%[1]sid DESC LIMIT ?`, source, join, whereSQL)
	rows, err := s.db.QueryContext(ctx, sqlText, append(whereArgs, q.Limit+1)...)
	if err != nil {
		return RequestPage{}, err
	}
	defer rows.Close()
	page := RequestPage{View: filter.View, Rows: make([]UsageRequestRow, 0, q.Limit), Totals: totals}
	var cursor string
	for rows.Next() {
		if len(page.Rows) == q.Limit {
			page.NextCursor = cursor
			break
		}
		var item UsageRequestRow
		var id int64
		if err := rows.Scan(&id, &item.TimestampMS, &item.RequestID, &item.Provider, &item.AccountRef, &item.SessionID, &item.Model, &item.SourceKind, &item.HasUsage,
			&item.InputTokens, &item.OutputTokens, &item.CacheReadInputTokens, &item.CacheCreationInputTokens, &item.ReasoningOutputTokens, &item.TotalTokens, &item.CostUSD,
			&item.ReasoningEffort, &item.Endpoint, &item.RequestType, &item.DurationMS, &item.StatusCode, &item.ErrorCode); err != nil {
			return RequestPage{}, err
		}
		item.RowKey = prefix + strconv.FormatInt(id, 10)
		item.RequestID = historyLabel(item.RequestID)
		item.SessionID = historyLabel(item.SessionID)
		item.CostUSD = NormalizeUsageCostUSD(item.CostUSD)
		switch {
		case item.ErrorCode != "":
			item.Outcome = "failed"
			item.ErrorMessage = item.ErrorCode
		case item.Endpoint != "":
			item.Outcome = "succeeded"
		default:
			item.Outcome = "unobserved"
		}
		page.Rows = append(page.Rows, item)
		cursor = fmt.Sprintf("%d:%d", item.TimestampMS, id)
	}
	if len(page.Rows) > 0 && s.dbPath != "" {
		reqIDs := make([]string, 0, len(page.Rows))
		for _, r := range page.Rows {
			if r.RequestID != "" {
				reqIDs = append(reqIDs, r.RequestID)
			}
		}
		if traces := nettrace.LookupByRequestIDs(ctx, s.dbPath, reqIDs); len(traces) > 0 {
			for i := range page.Rows {
				if tr, ok := traces[page.Rows[i].RequestID]; ok {
					page.Rows[i].EgressMode = tr.EgressMode
					page.Rows[i].EgressNodeName = tr.EgressNodeName
					page.Rows[i].EgressExitIP = tr.EgressExitIP
					page.Rows[i].EgressRegion = tr.EgressRegion
					page.Rows[i].TxBytes = tr.TxBytes
					page.Rows[i].RxBytes = tr.RxBytes
					page.Rows[i].TxBps = tr.TxBps
					page.Rows[i].RxBps = tr.RxBps
					page.Rows[i].TTFBMs = tr.TTFBMs
				}
			}
		}
	}
	return page, rows.Err()
}

// Compatibility response for older WebUIs. Only the legacy failure tab
// additionally consumes the old bounded server.log. Its request IDs are
// not reliable enough to infer status or cost on a billable row.
func (s *UsageStore) QueryRequestDetails(ctx context.Context, query UsageQuery) (UsageRequestDetailsPayload, error) {
	q := normalizeUsageQueryBounds(query)
	usage, err := s.RequestPage(ctx, q, RequestFilter{View: "usage"})
	if err != nil {
		return UsageRequestDetailsPayload{}, err
	}
	failures, err := s.RequestPage(ctx, q, RequestFilter{View: "failed"})
	if err != nil {
		return UsageRequestDetailsPayload{}, err
	}
	out := UsageRequestDetailsPayload{Usage: usage.Rows, Errors: failures.Rows}
	if q.SessionID != "" {
		return out, nil
	}
	for _, rec := range s.reqReader.read() {
		path, _, _ := strings.Cut(rec.Endpoint, "?")
		endpoint := gatewaytraffic.Endpoint(path)
		if rec.StatusCode < 400 || endpoint == "" || rec.TimestampMS < q.FromMS || rec.TimestampMS > q.ToMS || q.Provider != "" && q.Provider != rec.Provider || q.Model != "" && q.Model != rec.Model {
			continue
		}
		message := rec.ErrorMessage
		if message == "" {
			message = fmt.Sprintf("HTTP %d", rec.StatusCode)
		}
		out.Errors = append(out.Errors, UsageRequestRow{RowKey: "log:" + historyLabel(rec.RequestID), SourceKind: "legacy_log", Outcome: "failed", RequestID: historyLabel(rec.RequestID), Provider: rec.Provider, Model: rec.Model, ReasoningEffort: rec.ReasoningEffort, Endpoint: endpoint, RequestType: rec.RequestType, DurationMS: rec.DurationMS, TimestampMS: rec.TimestampMS, StatusCode: rec.StatusCode, ErrorCode: rec.ErrorCode, ErrorMessage: message})
	}
	sort.SliceStable(out.Errors, func(i, j int) bool { return out.Errors[i].TimestampMS > out.Errors[j].TimestampMS })
	out.Errors = out.Errors[:min(len(out.Errors), q.Limit)]
	return out, nil
}

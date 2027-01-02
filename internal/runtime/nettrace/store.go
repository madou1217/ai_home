package nettrace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

const (
	maxRetainedRows = 50000
	retentionMaxAge = 7 * 24 * time.Hour
	pruneEveryWrite = 512
)

var storeSchema = []string{
	`CREATE TABLE IF NOT EXISTS network_traffic_traces (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		timestamp_ms INTEGER NOT NULL,
		started_at_ms INTEGER NOT NULL,
		request_id TEXT NOT NULL,
		category TEXT NOT NULL,
		provider TEXT NOT NULL,
		account_ref TEXT NOT NULL,
		session_id TEXT NOT NULL,
		model TEXT NOT NULL,
		method TEXT NOT NULL,
		target_host TEXT NOT NULL,
		endpoint TEXT NOT NULL,
		transport TEXT NOT NULL,
		egress_mode TEXT NOT NULL,
		egress_proxy TEXT NOT NULL,
		egress_node_id TEXT NOT NULL,
		egress_node_name TEXT NOT NULL,
		egress_exit_ip TEXT NOT NULL,
		egress_region TEXT NOT NULL,
		host_route_hint TEXT NOT NULL,
		status_code INTEGER NOT NULL,
		error_code TEXT NOT NULL,
		error_detail TEXT NOT NULL,
		duration_ms INTEGER NOT NULL,
		dns_ms INTEGER NOT NULL,
		tls_ms INTEGER NOT NULL,
		ttfb_ms INTEGER NOT NULL,
		tx_bytes INTEGER NOT NULL,
		rx_bytes INTEGER NOT NULL,
		tx_bps INTEGER NOT NULL,
		rx_bps INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_net_trace_time ON network_traffic_traces(timestamp_ms DESC, id DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_net_trace_cat_time ON network_traffic_traces(category, timestamp_ms DESC, id DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_net_trace_acct_time ON network_traffic_traces(account_ref, timestamp_ms DESC, id DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_net_trace_req ON network_traffic_traces(request_id)`,
}

// Store persists network_traffic_traces inside aih.db off the request hot path.
type Store struct {
	db      *sql.DB
	logger  *log.Logger
	mu      sync.RWMutex
	closed  bool
	pending chan TraceRecord
	done    chan struct{}
	dropped atomic.Uint64
	written atomic.Int64
	onSaved func(TraceRecord)
}

// OpenStore opens (or initializes) the network_traffic_traces table in dbPath.
func OpenStore(ctx context.Context, dbPath string, logger *log.Logger, onSaved func(TraceRecord)) (*Store, error) {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" {
		return nil, errors.New("nettrace_db_path_empty")
	}
	if err := os.MkdirAll(filepath.Dir(trimmed), 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.ToSlash(trimmed) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	if err := ensureSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{
		db:      db,
		logger:  logger,
		pending: make(chan TraceRecord, 2048),
		done:    make(chan struct{}),
		onSaved: onSaved,
	}
	go s.run()
	return s, nil
}

func ensureSchema(ctx context.Context, db *sql.DB) error {
	for _, stmt := range storeSchema {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// RecordSync writes a single trace immediately (used by short-lived CLI processes).
func RecordSync(ctx context.Context, dbPath string, rec TraceRecord) error {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" {
		return errors.New("nettrace_db_path_empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	dsn := "file:" + filepath.ToSlash(trimmed) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(2000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := ensureSchema(callCtx, db); err != nil {
		return err
	}
	rec = sanitizeRecord(rec)
	_, err = db.ExecContext(callCtx, insertTraceSQL, traceArgs(rec)...)
	return err
}

// Enqueue schedules rec for asynchronous batch persistence without blocking.
func (s *Store) Enqueue(rec TraceRecord) {
	if s == nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return
	}
	select {
	case s.pending <- sanitizeRecord(rec):
	default:
		n := s.dropped.Add(1)
		if s.logger != nil && (n == 1 || n%500 == 0) {
			s.logger.Printf("nettrace: dropped %d records (queue full)", n)
		}
	}
}

// Close drains pending records and closes the SQLite handle.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.pending)
	}
	s.mu.Unlock()
	<-s.done
	return s.db.Close()
}

const insertTraceSQL = `INSERT INTO network_traffic_traces (
	timestamp_ms, started_at_ms, request_id, category, provider, account_ref,
	session_id, model, method, target_host, endpoint, transport,
	egress_mode, egress_proxy, egress_node_id, egress_node_name, egress_exit_ip, egress_region, host_route_hint,
	status_code, error_code, error_detail,
	duration_ms, dns_ms, tls_ms, ttfb_ms, tx_bytes, rx_bytes, tx_bps, rx_bps
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

func traceArgs(r TraceRecord) []any {
	return []any{
		r.TimestampMS, r.StartedAtMS, r.RequestID, r.Category, r.Provider, r.AccountRef,
		r.SessionID, r.Model, r.Method, r.TargetHost, r.Endpoint, r.Transport,
		r.EgressMode, r.EgressProxy, r.EgressNodeID, r.EgressNodeName, r.EgressExitIP, r.EgressRegion, r.HostRouteHint,
		r.StatusCode, r.ErrorCode, r.ErrorDetail,
		r.DurationMS, r.DNSMs, r.TLSMs, r.TTFBMs, r.TxBytes, r.RxBytes, r.TxBps, r.RxBps,
	}
}

func (s *Store) run() {
	defer close(s.done)
	batch := make([]TraceRecord, 0, 64)
	for first := range s.pending {
		batch = append(batch[:0], first)
		for len(batch) < cap(batch) && len(s.pending) > 0 {
			batch = append(batch, <-s.pending)
		}
		if err := s.writeBatch(batch); err != nil {
			s.dropped.Add(uint64(len(batch)))
			if s.logger != nil {
				s.logger.Printf("nettrace: batch insert failed (%d rows): %v", len(batch), err)
			}
		} else {
			prev := s.written.Load()
			curr := s.written.Add(int64(len(batch)))
			if prev/pruneEveryWrite != curr/pruneEveryWrite {
				s.prune()
			}
		}
		clear(batch)
	}
}

func (s *Store) writeBatch(batch []TraceRecord) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, insertTraceSQL)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	saved := make([]TraceRecord, len(batch))
	for i, r := range batch {
		res, err := stmt.ExecContext(ctx, traceArgs(r)...)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		id, _ := res.LastInsertId()
		r.ID = id
		saved[i] = r
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.onSaved != nil {
		for _, r := range saved {
			s.onSaved(r)
		}
	}
	return nil
}

func (s *Store) prune() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cutoff := time.Now().Add(-retentionMaxAge).UnixMilli()
	_, _ = s.db.ExecContext(ctx, `DELETE FROM network_traffic_traces WHERE timestamp_ms < ?`, cutoff)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM network_traffic_traces WHERE id NOT IN (SELECT id FROM network_traffic_traces ORDER BY id DESC LIMIT ?)`, maxRetainedRows)
}

func buildWhere(filter QueryFilter, includeCursor bool) (string, []any, error) {
	terms := []string{"1=1"}
	var args []any
	if filter.FromMS > 0 {
		terms = append(terms, "timestamp_ms >= ?")
		args = append(args, filter.FromMS)
	}
	if filter.ToMS > 0 {
		terms = append(terms, "timestamp_ms <= ?")
		args = append(args, filter.ToMS)
	}
	switch strings.ToLower(strings.TrimSpace(filter.Category)) {
	case "", "all":
	case "internal":
		terms = append(terms, "category LIKE 'internal_%'")
	case "aih_provider":
		terms = append(terms, "(provider <> '' OR account_ref <> '' OR category IN ('relay', 'native_cli', 'internal_oauth', 'internal_usage', 'internal_models'))")
	default:
		terms = append(terms, "category = ?")
		args = append(args, strings.ToLower(strings.TrimSpace(filter.Category)))
	}
	if v := strings.ToLower(strings.TrimSpace(filter.Provider)); v != "" {
		terms = append(terms, "provider = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.AccountRef); v != "" {
		terms = append(terms, "account_ref = ?")
		args = append(args, v)
	}
	if v := strings.ToLower(strings.TrimSpace(filter.EgressMode)); v != "" {
		terms = append(terms, "egress_mode = ?")
		args = append(args, v)
	}
	switch strings.ToLower(strings.TrimSpace(filter.Status)) {
	case "", "all":
	case "ok", "succeeded":
		terms = append(terms, "error_code = '' AND (status_code = 0 OR status_code < 400)")
	case "failed", "error":
		terms = append(terms, "(error_code <> '' OR status_code >= 400)")
	}
	if q := strings.TrimSpace(filter.Search); q != "" {
		like := "%" + q + "%"
		terms = append(terms, "(request_id LIKE ? OR target_host LIKE ? OR model LIKE ? OR egress_node_name LIKE ? OR egress_node_id LIKE ? OR egress_exit_ip LIKE ? OR egress_proxy LIKE ? OR provider LIKE ? OR session_id LIKE ? OR error_code LIKE ?)")
		args = append(args, like, like, like, like, like, like, like, like, like, like)
	}
	if includeCursor && strings.TrimSpace(filter.Cursor) != "" {
		rawTS, rawID, ok := strings.Cut(strings.TrimSpace(filter.Cursor), ":")
		ts, e1 := strconv.ParseInt(rawTS, 10, 64)
		id, e2 := strconv.ParseInt(rawID, 10, 64)
		if !ok || e1 != nil || e2 != nil || id < 1 {
			return "", nil, errors.New("invalid_cursor")
		}
		terms = append(terms, "(timestamp_ms, id) < (?, ?)")
		args = append(args, ts, id)
	}
	return strings.Join(terms, " AND "), args, nil
}

// Query returns cursor-paginated traces and summary stats for the filter window.
func (s *Store) Query(ctx context.Context, filter QueryFilter) (QueryResult, error) {
	if s == nil || s.db == nil {
		return QueryResult{Items: []TraceRecord{}, Summary: Summary{ByCategory: []CategoryCount{}, ByEgressMode: []CategoryCount{}}}, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	baseWhere, baseArgs, err := buildWhere(filter, false)
	if err != nil {
		return QueryResult{}, err
	}
	pageWhere, pageArgs, err := buildWhere(filter, true)
	if err != nil {
		return QueryResult{}, err
	}

	summary := Summary{
		ByCategory:   []CategoryCount{},
		ByEgressMode: []CategoryCount{},
	}
	sumSQL := fmt.Sprintf(`SELECT
		COUNT(*),
		COALESCE(SUM(CASE WHEN error_code = '' AND (status_code = 0 OR status_code < 400) THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN error_code <> '' OR status_code >= 400 THEN 1 ELSE 0 END), 0),
		COALESCE(AVG(CASE WHEN ttfb_ms > 0 THEN ttfb_ms END), 0),
		COALESCE(SUM(tx_bytes), 0),
		COALESCE(SUM(rx_bytes), 0),
		COALESCE(AVG(CASE WHEN tx_bps > 0 THEN tx_bps END), 0),
		COALESCE(AVG(CASE WHEN rx_bps > 0 THEN rx_bps END), 0)
	FROM network_traffic_traces WHERE %s`, baseWhere)
	var avgTTFB, avgTxBps, avgRxBps float64
	if err := s.db.QueryRowContext(ctx, sumSQL, baseArgs...).Scan(
		&summary.Total, &summary.Succeeded, &summary.Failed,
		&avgTTFB, &summary.TotalTxBytes, &summary.TotalRxBytes,
		&avgTxBps, &avgRxBps,
	); err != nil {
		return QueryResult{}, err
	}
	summary.AvgTTFBMs = int64(avgTTFB)
	summary.AvgTxBps = int64(avgTxBps)
	summary.AvgRxBps = int64(avgRxBps)

	summary.ByCategory = s.queryCounts(ctx, "category", baseWhere, baseArgs)
	summary.ByEgressMode = s.queryCounts(ctx, "egress_mode", baseWhere, baseArgs)

	listSQL := fmt.Sprintf(`SELECT
		id, timestamp_ms, started_at_ms, request_id, category, provider, account_ref,
		session_id, model, method, target_host, endpoint, transport,
		egress_mode, egress_proxy, egress_node_id, egress_node_name, egress_exit_ip, egress_region, host_route_hint,
		status_code, error_code, error_detail,
		duration_ms, dns_ms, tls_ms, ttfb_ms, tx_bytes, rx_bytes, tx_bps, rx_bps
	FROM network_traffic_traces WHERE %s ORDER BY timestamp_ms DESC, id DESC LIMIT ?`, pageWhere)
	rows, err := s.db.QueryContext(ctx, listSQL, append(pageArgs, limit+1)...)
	if err != nil {
		return QueryResult{}, err
	}
	defer rows.Close()
	items := make([]TraceRecord, 0, limit)
	var nextCursor string
	for rows.Next() {
		var r TraceRecord
		if err := scanTraceRow(rows, &r); err != nil {
			return QueryResult{}, err
		}
		if len(items) == limit {
			last := items[len(items)-1]
			nextCursor = fmt.Sprintf("%d:%d", last.TimestampMS, last.ID)
			break
		}
		items = append(items, r)
	}
	return QueryResult{Items: items, NextCursor: nextCursor, Summary: summary}, rows.Err()
}

func (s *Store) queryCounts(ctx context.Context, column, where string, args []any) []CategoryCount {
	sqlText := fmt.Sprintf(`SELECT %s, COUNT(*) AS cnt FROM network_traffic_traces WHERE %s GROUP BY %s ORDER BY cnt DESC`, column, where, column)
	rows, err := s.db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return []CategoryCount{}
	}
	defer rows.Close()
	out := []CategoryCount{}
	for rows.Next() {
		var key string
		var cnt int
		if rows.Scan(&key, &cnt) == nil {
			if key == "" {
				key = "unknown"
			}
			out = append(out, CategoryCount{Key: key, Count: cnt})
		}
	}
	return out
}

func scanTraceRow(sc interface{ Scan(...any) error }, r *TraceRecord) error {
	return sc.Scan(
		&r.ID, &r.TimestampMS, &r.StartedAtMS, &r.RequestID, &r.Category, &r.Provider, &r.AccountRef,
		&r.SessionID, &r.Model, &r.Method, &r.TargetHost, &r.Endpoint, &r.Transport,
		&r.EgressMode, &r.EgressProxy, &r.EgressNodeID, &r.EgressNodeName, &r.EgressExitIP, &r.EgressRegion, &r.HostRouteHint,
		&r.StatusCode, &r.ErrorCode, &r.ErrorDetail,
		&r.DurationMS, &r.DNSMs, &r.TLSMs, &r.TTFBMs, &r.TxBytes, &r.RxBytes, &r.TxBps, &r.RxBps,
	)
}

// LookupByRequestIDs returns the latest trace for each request_id using a
// read-only query against dbPath. Missing tables degrade to an empty map.
func LookupByRequestIDs(ctx context.Context, dbPath string, requestIDs []string) map[string]TraceRecord {
	out := make(map[string]TraceRecord)
	if len(requestIDs) == 0 || strings.TrimSpace(dbPath) == "" {
		return out
	}
	unique := make([]string, 0, len(requestIDs))
	seen := make(map[string]struct{}, len(requestIDs))
	for _, id := range requestIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; !ok {
			seen[trimmed] = struct{}{}
			unique = append(unique, trimmed)
		}
	}
	if len(unique) == 0 {
		return out
	}
	dsn := "file:" + filepath.ToSlash(strings.TrimSpace(dbPath)) + "?mode=ro&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return out
	}
	defer db.Close()
	placeholders := make([]string, len(unique))
	args := make([]any, len(unique))
	for i, id := range unique {
		placeholders[i] = "?"
		args[i] = id
	}
	query := fmt.Sprintf(`SELECT
		id, timestamp_ms, started_at_ms, request_id, category, provider, account_ref,
		session_id, model, method, target_host, endpoint, transport,
		egress_mode, egress_proxy, egress_node_id, egress_node_name, egress_exit_ip, egress_region, host_route_hint,
		status_code, error_code, error_detail,
		duration_ms, dns_ms, tls_ms, ttfb_ms, tx_bytes, rx_bytes, tx_bps, rx_bps
	FROM network_traffic_traces
	WHERE request_id IN (%s)
	ORDER BY id ASC`, strings.Join(placeholders, ","))
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var r TraceRecord
		if scanTraceRow(rows, &r) == nil {
			prev, exists := out[r.RequestID]
			if !exists || r.TxBytes+r.RxBytes >= prev.TxBytes+prev.RxBytes || r.ID > prev.ID {
				out[r.RequestID] = r
			}
		}
	}
	return out
}

func sanitizeRecord(r TraceRecord) TraceRecord {
	r.EgressProxy = RedactProxyURL(r.EgressProxy)
	r.RequestID = trimField(r.RequestID, 128)
	r.Category = trimField(r.Category, 48)
	if r.Category == "" {
		r.Category = CategoryInternalOther
	}
	r.Provider = strings.ToLower(trimField(r.Provider, 64))
	r.AccountRef = trimField(r.AccountRef, 128)
	r.SessionID = trimField(r.SessionID, 256)
	r.Model = trimField(r.Model, 256)
	r.Method = strings.ToUpper(trimField(r.Method, 16))
	r.TargetHost = trimField(r.TargetHost, 256)
	r.Endpoint = trimField(r.Endpoint, 256)
	r.Transport = trimField(r.Transport, 32)
	r.EgressMode = strings.ToLower(trimField(r.EgressMode, 48))
	if r.EgressMode == "" {
		r.EgressMode = "unbound"
	}
	r.EgressNodeID = trimField(r.EgressNodeID, 128)
	r.EgressNodeName = trimField(r.EgressNodeName, 160)
	r.EgressExitIP = trimField(r.EgressExitIP, 64)
	r.EgressRegion = trimField(r.EgressRegion, 128)
	r.HostRouteHint = trimField(r.HostRouteHint, 128)
	r.ErrorCode = trimField(r.ErrorCode, 96)
	r.ErrorDetail = redactSecretText(trimField(r.ErrorDetail, 300))
	if r.TimestampMS <= 0 {
		r.TimestampMS = time.Now().UnixMilli()
	}
	return r
}

func trimField(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

func redactSecretText(s string) string {
	lower := strings.ToLower(s)
	if strings.Contains(lower, "bearer ") || strings.Contains(lower, "sk-") || strings.Contains(lower, "authorization:") {
		return "[redacted]"
	}
	return s
}

// RedactProxyURL strips userinfo credentials from a proxy URL before storage or display.
func RedactProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if at := strings.LastIndex(trimmed, "@"); at >= 0 {
		if scheme := strings.Index(trimmed, "://"); scheme >= 0 && scheme+3 <= at {
			return trimmed[:scheme+3] + "***@" + trimmed[at+1:]
		}
	}
	return trimmed
}

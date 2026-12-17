package managementops

import (
	"context"
	"database/sql"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/gatewaytraffic"
	"github.com/madou1217/ai_home/core/requestid"
)

// This is a delivery journal, not another token ledger. Only a committed
// ledger key can link a delivery to usage. A request ID can be absent or
// shared across retries, concurrent clients and turns on the same socket.
var gatewayHistorySchema = []string{
	`CREATE TABLE IF NOT EXISTS gateway_request_results (
   id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp_ms INTEGER NOT NULL,
   request_id TEXT NOT NULL, provider TEXT NOT NULL, account_ref TEXT NOT NULL,
   session_id TEXT NOT NULL, model TEXT NOT NULL, effort TEXT NOT NULL,
   endpoint TEXT NOT NULL, transport TEXT NOT NULL, duration_ms INTEGER NOT NULL,
   status INTEGER NOT NULL, error_code TEXT NOT NULL, event_key TEXT
 )`,
	`CREATE INDEX IF NOT EXISTS idx_gateway_result_time ON gateway_request_results(timestamp_ms)`,
	`CREATE INDEX IF NOT EXISTS idx_gateway_result_endpoint_time ON gateway_request_results(endpoint,timestamp_ms)`,
	`CREATE INDEX IF NOT EXISTS idx_gateway_result_failed ON gateway_request_results(timestamp_ms) WHERE error_code <> ''`,
	`CREATE INDEX IF NOT EXISTS idx_gateway_result_request ON gateway_request_results(request_id,timestamp_ms) WHERE request_id <> ''`,
	`CREATE INDEX IF NOT EXISTS idx_gateway_result_account ON gateway_request_results(account_ref,timestamp_ms) WHERE account_ref <> ''`,
	`CREATE INDEX IF NOT EXISTS idx_gateway_result_session ON gateway_request_results(session_id,timestamp_ms) WHERE session_id <> ''`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_gateway_result_event ON gateway_request_results(event_key) WHERE event_key IS NOT NULL`,
}

// GatewayHistory batches metadata off the response path. It never holds a
// client body or writes billable usage, and drains before the owned DB closes.
type GatewayHistory struct {
	store   *UsageStore
	logger  *log.Logger
	mu      sync.RWMutex
	closed  bool
	pending chan gatewaytraffic.Result
	done    chan struct{}
	lost    atomic.Uint64
	written uint64
	window  GatewayWindow
}

func NewGatewayHistory(store *UsageStore, logger *log.Logger) *GatewayHistory {
	h := &GatewayHistory{store: store, logger: logger, pending: make(chan gatewaytraffic.Result, 2048), done: make(chan struct{})}
	go h.run()
	return h
}

func (h *GatewayHistory) Record(r gatewaytraffic.Result) {
	if h == nil {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return
	}
	select {
	case h.pending <- r:
	default:
		h.drop(1)
	}
}

func (h *GatewayHistory) Close() error {
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		close(h.pending)
	}
	h.mu.Unlock()
	<-h.done
	return nil
}

func (h *GatewayHistory) Dropped() uint64 {
	if h == nil {
		return 0
	}
	return h.lost.Load()
}

// The server owns the single journal writer. Publish a snapshot only after
// all counted results are committed. Never block a model response on SQLite.
func (h *GatewayHistory) Window(total uint64) *GatewayWindow {
	if h == nil || total == 0 {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.written != total || uint64(h.window.LastID-h.window.FirstID+1) != total {
		return nil
	}
	window := h.window
	return &window
}

func (h *GatewayHistory) drop(n int) {
	lost := h.lost.Add(uint64(n))
	if h.logger != nil && (lost == uint64(n) || lost/1000 != (lost-uint64(n))/1000) {
		h.logger.Printf("gateway_request_history_incomplete: %d results unavailable; token ledger unaffected", lost)
	}
}

func (h *GatewayHistory) run() {
	defer close(h.done)
	batch := make([]gatewaytraffic.Result, 0, 64)
	for first := range h.pending {
		batch = append(batch[:0], first)
		for len(batch) < cap(batch) && len(h.pending) > 0 {
			batch = append(batch, <-h.pending)
		}
		if err := h.write(batch); err != nil {
			h.drop(len(batch))
		}
		clear(batch)
	}
}

func historyLabel(s string) string {
	if len(s) > 256 || strings.ContainsAny(s, "\r\n\x00") || sanitizeDiagnosticText(s, 256) != s || strings.HasPrefix(strings.ToLower(s), "sk-") {
		return ""
	}
	return s
}

func (h *GatewayHistory) write(batch []gatewaytraffic.Result) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var batchWindow GatewayWindow
	err := h.store.runImmediateTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO gateway_request_results
 (timestamp_ms, request_id, provider, account_ref, session_id, model, effort, endpoint, transport, duration_ms, status, error_code, event_key)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,CASE WHEN ?>0 THEN 'go-ledger:v1:'||? END)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range batch {
			result, err := stmt.ExecContext(ctx, r.At.UnixMilli(), historyLabel(requestid.Sanitize(r.RequestID)), r.Provider, r.AccountRef,
				historyLabel(r.SessionID), historyLabel(r.Model), requestid.Sanitize(r.Effort), r.Endpoint, r.Transport, max(0, r.At.Sub(r.Started).Milliseconds()), r.Status, r.ErrorCode, r.LedgerID, r.LedgerID)
			if err != nil {
				return err
			}
			id, err := result.LastInsertId()
			if err != nil {
				return err
			}
			if batchWindow.FirstID == 0 {
				batchWindow.FirstID = id
				batchWindow.FromMS = r.At.UnixMilli()
			}
			batchWindow.FromMS = min(batchWindow.FromMS, r.At.UnixMilli())
			batchWindow.LastID = id
			batchWindow.ToMS = max(batchWindow.ToMS, r.At.UnixMilli())
		}
		return nil
	})
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.window.FirstID == 0 {
		h.window.FirstID = batchWindow.FirstID
		h.window.FromMS = batchWindow.FromMS
	}
	h.window.FromMS = min(h.window.FromMS, batchWindow.FromMS)
	h.window.LastID = batchWindow.LastID
	h.window.ToMS = max(h.window.ToMS, batchWindow.ToMS)
	h.written += uint64(len(batch))
	return nil
}

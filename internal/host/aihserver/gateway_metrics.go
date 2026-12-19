package aihserver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/gatewaytraffic"
	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/clientkeys"
	"github.com/madou1217/ai_home/core/requestid"
	"github.com/madou1217/ai_home/internal/runtime/managementops"
	"github.com/madou1217/ai_home/internal/transport/http/codexresponsesws"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
)

// Keep business counters separate from the all-route operational latency/SLA
// recorder. The same observer wraps the in-process Chat transport exactly once.
type gatewayMetrics struct {
	mu      sync.Mutex
	totals  managementops.MetricsResponse
	history *managementops.GatewayHistory
}

func (m *gatewayMetrics) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := gatewaytraffic.Endpoint(r.URL.Path)
		if path == "" {
			next.ServeHTTP(w, r)
			return
		}
		if path == codexresponsesws.Path && codexresponsesws.IsUpgradeRequest(r) {
			ctx := gatewaytraffic.WithSocket(r.Context(), usageSession(r), m.record)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		ctx := gatewaytraffic.Start(r.Context(), path, usageSession(r), "", m.record)
		writer := &metricsResponseWriter{ResponseWriter: w, status: http.StatusOK, started: time.Now()}
		next.ServeHTTP(writer, r.WithContext(ctx))
		// Authentication rejects belong to operational HTTP metrics, not model
		// availability. Preserve a real upstream 401 for an authenticated caller.
		if writer.status == http.StatusUnauthorized {
			if _, ok := clientkeys.IdentityFromContext(ctx); !ok {
				return
			}
		}
		kind := "sync"
		if strings.HasPrefix(writer.Header().Get("Content-Type"), "text/event-stream") {
			kind = "stream"
		}
		code := ""
		switch {
		case writer.status < 200 || writer.status >= 300:
			code = fmt.Sprintf("http_%d", writer.status)
		case writer.writeFailed:
			code = "delivery_failed"
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			code = "deadline_exceeded"
		case ctx.Err() != nil && !writer.wrote:
			code = "client_canceled"
		}
		gatewaytraffic.From(ctx).Finish(writer.status, kind, code)
	})
}

// Do not change routing affinity when filling missing native ledger metadata.
func usageSession(r *http.Request) string {
	if id := inferencegateway.RequestSessionKey(r.Context()); id != "" {
		return id
	}
	if id := inferenceapi.RequestSessionKey(r.Header, nil); id != "" {
		return id
	}
	for _, key := range []string{"Session-Id", "Thread-Id", "X-Claude-Code-Session-Id"} {
		if id := requestid.Sanitize(r.Header.Get(key)); id != "" {
			return id
		}
	}
	return ""
}

func (m *gatewayMetrics) record(r gatewaytraffic.Result) {
	// The dashboard is one population: model conversation/response turns.
	// Keep image and provider-specific model RPC traffic out of both the
	// numerator/denominator and the hot-route/request-window projection.
	endpoint := gatewaytraffic.ConversationEndpoint(r.Endpoint)
	if endpoint == "" {
		return
	}
	r.Endpoint = endpoint
	m.mu.Lock()
	defer m.mu.Unlock()
	// Enqueue in counter order, so a committed prefix matches one snapshot.
	m.history.Record(r)
	s := &m.totals
	if s.RouteCounts == nil {
		s.RouteCounts = map[string]uint64{}
		s.ProviderCounts = map[string]uint64{}
		s.ProviderSuccess = map[string]uint64{}
		s.ProviderFailures = map[string]uint64{}
	}
	s.TotalRequests++
	s.RouteCounts[r.Endpoint]++
	failed := r.ErrorCode != ""
	if r.Provider != "" {
		s.ProviderCounts[r.Provider]++
		if failed {
			s.ProviderFailures[r.Provider]++
		} else {
			s.ProviderSuccess[r.Provider]++
		}
	}
	if !failed {
		s.TotalSuccess++
		return
	}
	s.TotalFailures++
	if r.Status == http.StatusGatewayTimeout || r.Status == http.StatusRequestTimeout || r.TimedOut {
		s.TotalTimeouts++
	}
	e := map[string]any{
		"at": r.At.UTC().Format(time.RFC3339Nano), "requestId": r.RequestID,
		"provider": r.Provider, "accountRef": r.AccountRef, "model": r.Model,
		"endpoint": r.Endpoint, "status": r.Status, "error": r.ErrorCode, "message": r.Endpoint + " · " + r.ErrorCode,
	}
	s.LastErrors = append([]map[string]any{e}, s.LastErrors[:min(len(s.LastErrors), 7)]...)
}

func (m *gatewayMetrics) snapshot() managementops.MetricsResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.totals
	s.OK = true
	// Only this collector counts finished generations, not every HTTP request.
	s.RequestScope = "gateway"
	s.HistoryDropped = m.history.Dropped()
	s.RequestWindow = m.history.Window(s.TotalRequests)
	s.RouteCounts = maps.Clone(s.RouteCounts)
	s.ProviderCounts = maps.Clone(s.ProviderCounts)
	s.ProviderSuccess = maps.Clone(s.ProviderSuccess)
	s.ProviderFailures = maps.Clone(s.ProviderFailures)
	s.LastErrors = slices.Clone(s.LastErrors)
	if s.TotalRequests > 0 {
		s.SuccessRate = float64(s.TotalSuccess) / float64(s.TotalRequests)
		s.TimeoutRate = float64(s.TotalTimeouts) / float64(s.TotalRequests)
	}
	return s
}

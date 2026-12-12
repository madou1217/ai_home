package aihserver

import (
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/managementmetricsapi"
)

type metricsSnapshot = managementmetricsapi.Snapshot

const maxMetricRoutes = 2048

type metricsRecorder struct {
	mu                                                        sync.Mutex
	totalRequests, totalSuccess, totalFailures, totalTimeouts uint64
	routeCounts                                               map[string]uint64
	latency                                                   map[string]managementmetricsapi.RouteLatency
	mux                                                       *http.ServeMux
}

type metricsSource struct{ recorder *metricsRecorder }

func (source metricsSource) Snapshot() managementmetricsapi.Snapshot {
	return source.recorder.Snapshot()
}

func newMetricsRecorder() *metricsRecorder {
	return &metricsRecorder{routeCounts: make(map[string]uint64), latency: make(map[string]managementmetricsapi.RouteLatency)}
}

// The request ID middleware clones the request before mux dispatch, so the
// outer request often has no Pattern. Only use registered templates, never
// dynamic IDs, tokens or query values in latency labels.
func (recorder *metricsRecorder) route(request *http.Request) (string, string) {
	if request.Method == http.MethodConnect {
		return "other", "other"
	}
	pattern := request.Pattern
	if recorder.mux != nil {
		_, pattern = recorder.mux.Handler(request)
	} else if pattern == "" && strings.Count(request.URL.Path, "/") == 1 && len(request.URL.Path) < 32 {
		// Standalone middleware without a server mux: never retain suffixes.
		pattern = request.URL.Path
	}
	if pattern == "" || pattern == "/" {
		return "other", "other"
	}
	if _, path, ok := strings.Cut(pattern, " "); ok {
		pattern = path
	}
	switch request.Method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead, http.MethodOptions:
		return pattern, request.Method + " " + pattern
	default:
		return "other", "other"
	}
}

func (recorder *metricsRecorder) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		writer := &metricsResponseWriter{ResponseWriter: response, status: http.StatusOK}
		started := time.Now()
		next.ServeHTTP(writer, request)
		elapsed := time.Since(started)
		stream := strings.HasPrefix(writer.Header().Get("Content-Type"), "text/event-stream") || writer.status == http.StatusSwitchingProtocols ||
			(request.Header.Get("Upgrade") != "" && !writer.wrote)
		path, route := recorder.route(request)
		recorder.observe(path, route, writer.status, elapsed, stream)
	})
}

type metricsResponseWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

// Unwrap preserves the underlying writer's upgrade and deadline capabilities
// for WebSocket and http.ResponseController without bypassing status recording.
func (writer *metricsResponseWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *metricsResponseWriter) WriteHeader(status int) {
	if !writer.wrote && (status >= 200 || status == http.StatusSwitchingProtocols) {
		writer.wrote = true
		writer.status = status
	}
	writer.ResponseWriter.WriteHeader(status)
}
func (writer *metricsResponseWriter) Write(payload []byte) (int, error) {
	writer.wrote = true
	return writer.ResponseWriter.Write(payload)
}

// Flush 必须显式转发，否则包装后的 writer 不再满足 http.Flusher。
// Go Core 的 SSE 处理器（例如 openairesponsesapi.NewSSEStream）直接做类型断言，
// 断言失败就返回 500 streaming_unavailable；表现为 codex chat harness 的
// /v1/responses 全部 500，codex 再报「high demand」。
func (writer *metricsResponseWriter) Flush() {
	writer.wrote = true
	if flusher, ok := writer.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (recorder *metricsRecorder) observe(path, route string, status int, elapsed time.Duration, stream bool) {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	recorder.totalRequests++
	if _, ok := recorder.routeCounts[path]; !ok && (len(recorder.routeCounts) >= maxMetricRoutes || len(path) > 256) {
		path = "other"
	}
	recorder.routeCounts[path]++
	if _, ok := recorder.latency[route]; !ok && len(recorder.latency) >= maxMetricRoutes {
		route = "other"
	}
	stats := recorder.latency[route]
	if stream {
		stats.Streams++
	} else {
		stats.Count++
		stats.MaxMS = max(stats.MaxMS, (elapsed + time.Millisecond - 1).Milliseconds())
		if elapsed > managementmetricsapi.ResponseBudgetMS*time.Millisecond {
			stats.OverBudget++
			stats.LastSlowAtMS = time.Now().UnixMilli()
		}
		if status == http.StatusAccepted {
			stats.Accepted++
		}
		if status >= 400 {
			stats.Failures++
		}
	}
	recorder.latency[route] = stats
	if status >= 200 && status < 400 {
		recorder.totalSuccess++
	} else {
		recorder.totalFailures++
	}
	if status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || elapsed >= 30*time.Second {
		recorder.totalTimeouts++
	}
}

func (recorder *metricsRecorder) Snapshot() metricsSnapshot {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	requests := recorder.totalRequests
	denom := float64(requests)
	if denom == 0 {
		denom = 1
	}
	return metricsSnapshot{
		TotalRequests: requests, TotalSuccess: recorder.totalSuccess, TotalFailures: recorder.totalFailures,
		TotalTimeouts: recorder.totalTimeouts, SuccessRate: float64(recorder.totalSuccess) / denom,
		TimeoutRate: float64(recorder.totalTimeouts) / denom,
		RouteCounts: maps.Clone(recorder.routeCounts), RouteLatency: maps.Clone(recorder.latency),
	}
}

package aihserver

import (
	"io"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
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
		writer := &metricsResponseWriter{ResponseWriter: response, status: http.StatusOK, started: time.Now()}
		var body *timedRequestBody
		if request.Body != nil && request.Body != http.NoBody && request.Header.Get("Upgrade") == "" {
			body = &timedRequestBody{ReadCloser: request.Body}
			request.Body = body
		}
		next.ServeHTTP(writer, request)
		elapsed := time.Since(writer.started)
		stream := strings.HasPrefix(writer.Header().Get("Content-Type"), "text/event-stream") || writer.status == http.StatusSwitchingProtocols ||
			(request.Header.Get("Upgrade") != "" && !writer.wrote)
		path, route := recorder.route(request)
		var slow *managementmetricsapi.SlowResponse
		if !stream && elapsed > managementmetricsapi.ResponseBudgetMS*time.Millisecond {
			firstWrite := writer.firstWrite
			if !writer.wrote {
				firstWrite = elapsed // implicit 200 on handler return
			}
			slow = &managementmetricsapi.SlowResponse{
				ElapsedMS: ceilMS(elapsed), FirstWriteMS: ceilMS(firstWrite), Status: writer.status,
				WriteMS: ceilMS(writer.writeTime), BytesWritten: writer.bytesWritten,
				WriteFailed: writer.writeFailed, Canceled: request.Context().Err() != nil,
			}
			if path == "/ui/" {
				slow.AssetType = assetClass(writer.Header().Get("Content-Type"))
				slow.Gzip = writer.Header().Get("Content-Encoding") == "gzip"
			} else if strings.HasPrefix(path, "/v1/management/") || strings.HasPrefix(path, "/v0/webui/") {
				slow.RequestMode = requestMode(request)
			}
			if body != nil {
				slow.BodyReadMS = ceilMS(time.Duration(body.readNS.Load()))
			}
		}
		recorder.observe(path, route, writer.status, elapsed, stream, slow)
	})
}

// Emit only fixed labels. Never retain an asset path, operation ID, arbitrary
// header, or a substring backed by the original request or response.
func assetClass(contentType string) string {
	typ, _, _ := strings.Cut(contentType, ";")
	switch typ {
	case "application/javascript", "text/javascript":
		return "script"
	case "text/css":
		return "style"
	case "text/html":
		return "html"
	case "application/wasm":
		return "wasm"
	}
	return "other"
}

func requestMode(r *http.Request) string {
	if len(r.URL.RawQuery) > 4096 {
		return "unknown"
	}
	q := r.URL.Query()
	if q.Has("operationId") {
		return "receipt"
	}
	if q.Get("async") == "1" {
		return "async"
	}
	return "plain"
}

func ceilMS(d time.Duration) int64 { return (d + time.Millisecond - 1).Milliseconds() }

// A reverse proxy can still be finishing a body read after an early response.
// Keep the counter independent from the response writer and never buffer,
// drain, close or otherwise take ownership of the caller's body.
type timedRequestBody struct {
	io.ReadCloser
	readNS atomic.Int64
}

func (b *timedRequestBody) Read(p []byte) (int, error) {
	start := time.Now()
	n, err := b.ReadCloser.Read(p)
	b.readNS.Add(int64(time.Since(start)))
	return n, err
}

type metricsResponseWriter struct {
	http.ResponseWriter
	status       int
	wrote        bool
	started      time.Time
	firstWrite   time.Duration
	writeTime    time.Duration
	bytesWritten int64
	writeFailed  bool
}

// Unwrap preserves the underlying writer's upgrade and deadline capabilities
// for WebSocket and http.ResponseController without bypassing status recording.
func (writer *metricsResponseWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *metricsResponseWriter) markWrite(status int) {
	if !writer.wrote && (status >= 200 || status == http.StatusSwitchingProtocols) {
		writer.firstWrite = time.Since(writer.started)
		writer.wrote = true
		writer.status = status
	}
}

func (writer *metricsResponseWriter) WriteHeader(status int) {
	writer.markWrite(status)
	start := time.Now()
	writer.ResponseWriter.WriteHeader(status)
	writer.writeTime += time.Since(start)
}

func (writer *metricsResponseWriter) Write(payload []byte) (int, error) {
	writer.markWrite(http.StatusOK)
	start := time.Now()
	n, err := writer.ResponseWriter.Write(payload)
	writer.writeTime += time.Since(start)
	writer.bytesWritten += int64(n)
	writer.writeFailed = writer.writeFailed || err != nil || n != len(payload)
	return n, err
}

// Flush 必须显式转发，否则包装后的 writer 不再满足 http.Flusher。
// Go Core 的 SSE 处理器（例如 openairesponsesapi.NewSSEStream）直接做类型断言，
// 断言失败就返回 500 streaming_unavailable；表现为 codex chat harness 的
// /v1/responses 全部 500，codex 再报「high demand」。
func (writer *metricsResponseWriter) Flush() {
	writer.markWrite(http.StatusOK)
	if flusher, ok := writer.ResponseWriter.(http.Flusher); ok {
		start := time.Now()
		flusher.Flush()
		writer.writeTime += time.Since(start)
	}
}

func (recorder *metricsRecorder) observe(path, route string, status int, elapsed time.Duration, stream bool, slow *managementmetricsapi.SlowResponse) {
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
		stats.MaxMS = max(stats.MaxMS, ceilMS(elapsed))
		if slow != nil {
			stats.OverBudget++
			stats.LastSlowAtMS = time.Now().UnixMilli()
			// Samples are immutable after publication, including across snapshots.
			stats.LastSlow = slow
			if stats.Slowest == nil || slow.ElapsedMS > stats.Slowest.ElapsedMS {
				stats.Slowest = slow
			}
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

package managementmetricsapi

import (
	"encoding/json"
	"net/http"

	"github.com/madou1217/ai_home/application/admission"
)

const Path = "/v1/management/metrics"
const ResponseBudgetMS = 300

// UploadTiming describes calls completed by the post-handler snapshot, not packets.
// Data offsets are relative to handler entry. Waits count only time in Read:
// through the first nonempty read, subsequent data reads, and any final reads
// returning no bytes. EOF accompanying data belongs to that data read.
// With no data, all completed reads count as tail. Times round up separately.
// Forwarded is a header hint only; it is not evidence of a trusted proxy.
type UploadTiming struct {
	FirstDataMS  int64  `json:"first_data_ms,omitempty"`
	LastDataMS   int64  `json:"last_data_ms,omitempty"`
	FirstWaitMS  int64  `json:"first_wait_ms"`
	MoreWaitMS   int64  `json:"more_wait_ms"`
	TailWaitMS   int64  `json:"tail_wait_ms"`
	End          string `json:"end"`
	DeclaredSize string `json:"declared_size"`
	HTTPMajor    int    `json:"http_major"`
	Chunked      bool   `json:"chunked"`
	Forwarded    bool   `json:"forwarded"`
}

// SlowResponse describes one actual over-budget exchange. BodyReadMS is
// cumulative time inside incoming Body.Read, not time decoding the bytes.
// FirstWriteMS is when the handler began its response, not client TTFB.
// WriteMS measures time inside WriteHeader, Write and Flush. BytesWritten
// counts bytes accepted by Write, not an acknowledgement from the client.
// RequestMode describes the request, not whether a job was actually deferred.
// Reads and writes can overlap. Do not sum these values or retain payloads.
type SlowResponse struct {
	ElapsedMS    int64         `json:"elapsed_ms"`
	BodyReadMS   int64         `json:"body_read_ms"`
	Upload       *UploadTiming `json:"upload,omitempty"`
	FirstWriteMS int64         `json:"first_write_ms"`
	WriteMS      int64         `json:"write_ms"`
	BytesWritten int64         `json:"bytes_written"`
	WriteFailed  bool          `json:"write_failed"`
	Canceled     bool          `json:"canceled"`
	Status       int           `json:"status"`
	RequestMode  string        `json:"request_mode,omitempty"`
	AssetType    string        `json:"asset_type,omitempty"`
	Gzip         bool          `json:"gzip,omitempty"`
}

// RouteLatency covers completed, non-streaming requests since process start.
// Accepted work is counted separately: 202 is not a finished operation.
type RouteLatency struct {
	Count          uint64        `json:"count"`
	MaxMS          int64         `json:"max_ms"`
	OverBudget     uint64        `json:"over_budget"`
	BodyOverBudget uint64        `json:"body_over_budget,omitempty"` // subset where Body.Read alone exceeded the budget
	LastSlowAtMS   int64         `json:"last_slow_at_ms,omitempty"`
	LastSlow       *SlowResponse `json:"last_slow,omitempty"`
	Slowest        *SlowResponse `json:"slowest,omitempty"`
	Accepted       uint64        `json:"accepted,omitempty"`
	Failures       uint64        `json:"failures,omitempty"`
	Streams        uint64        `json:"streams,omitempty"`
}

type Authorizer interface{ Authorized(*http.Request) bool }
type Snapshot struct {
	TotalRequests uint64                  `json:"total_requests"`
	TotalSuccess  uint64                  `json:"total_success"`
	TotalFailures uint64                  `json:"total_failures"`
	TotalTimeouts uint64                  `json:"total_timeouts"`
	SuccessRate   float64                 `json:"success_rate"`
	TimeoutRate   float64                 `json:"timeout_rate"`
	RouteCounts   map[string]uint64       `json:"route_counts"`
	RouteLatency  map[string]RouteLatency `json:"route_latency"`
}
type Source interface{ Snapshot() Snapshot }
type Handler struct {
	authorizer Authorizer
	source     Source
}

func NewHandler(authorizer Authorizer, source Source) (*Handler, error) {
	if authorizer == nil || source == nil {
		return nil, http.ErrNotSupported
	}
	return &Handler{authorizer: authorizer, source: source}, nil
}
func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(response, http.StatusUnauthorized, map[string]any{"error": map[string]string{"code": "unauthorized", "message": "需要管理密钥"}})
		return
	}
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"error": map[string]string{"code": "method_not_allowed", "message": "只支持 GET"}})
		return
	}
	snapshot := handler.source.Snapshot()
	body := map[string]any{"ok": true, "total_requests": snapshot.TotalRequests, "total_success": snapshot.TotalSuccess, "total_failures": snapshot.TotalFailures, "total_timeouts": snapshot.TotalTimeouts, "success_rate": snapshot.SuccessRate, "timeout_rate": snapshot.TimeoutRate, "route_counts": snapshot.RouteCounts}
	body["response_budget_ms"] = ResponseBudgetMS
	body["route_latency"] = snapshot.RouteLatency
	// 并发准入队列快照：复用既有 metrics 响应，不新建仪表盘。
	if controller := admission.Current(); controller != nil {
		stats := controller.Stats()
		queue := make(map[string]any, len(stats.Providers))
		for provider, item := range stats.Providers {
			queue[provider] = map[string]any{
				"name":           provider,
				"running":        item.Running,
				"queued":         stats.Queued,
				"maxConcurrency": item.MaxConcurrency,
				"queueLimit":     item.QueueLimit,
				"totalScheduled": item.TotalScheduled,
				"totalRejected":  item.TotalRejected,
			}
		}
		body["queue"] = queue
	}
	writeJSON(response, http.StatusOK, body)
}
func writeJSON(response http.ResponseWriter, status int, body any) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(body)
}

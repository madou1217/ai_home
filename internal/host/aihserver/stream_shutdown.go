package aihserver

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// streamShutdown owns every request on this Server's HTTP listeners, through
// the return of its complete handler/finalizer chain. The original stream
// classification still controls graceful inference drain vs SSE cancellation.
type streamShutdown struct {
	mu sync.Mutex
	// closed 表示进程正在关闭：之后登记的流立即取消。
	closed bool
	// admissionClosed rejects all new business handlers during this owner's
	// shutdown. Its mutex also serializes request registration with that gate.
	admissionClosed bool
	streams         map[*streamRegistration]struct{}
	// idle is closed only after the final registered handler/finalizer returns.
	idle chan struct{}
}

type streamRegistration struct {
	cancel    context.CancelFunc
	inference bool
	streaming bool
}

// inferenceStreamPath 判断是不是"正在生成回答"的推理流。这类流被中途掐断，
// 客户端（codex/claude）会当成会话异常结束；其余 SSE（WebUI watch 等）可以直接取消。
func inferenceStreamPath(request *http.Request) bool {
	if request == nil || request.URL == nil {
		return false
	}
	path := request.URL.Path
	switch {
	case path == "/v1/responses", strings.HasPrefix(path, "/v1/responses/"):
		return true
	case path == "/v1/messages", strings.HasPrefix(path, "/v1/messages/"):
		return true
	case path == "/v1/chat/completions":
		return true
	}
	return false
}

func newStreamShutdown() *streamShutdown {
	shutdown := &streamShutdown{
		streams: make(map[*streamRegistration]struct{}),
		idle:    make(chan struct{}),
	}
	close(shutdown.idle)
	return shutdown
}

// wrap must be the OUTERMOST handler wrapper, including access logging,
// protocol/client-key statistics and their deferred finalizers. Registration
// and shutdown admission are serialized: rejection never calls business code.
func (shutdown *streamShutdown) wrap(next http.Handler) http.Handler {
	if shutdown == nil {
		return next
	}
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		ctx, cancel := context.WithCancel(request.Context())
		registration := shutdown.register(cancel, inferenceStreamPath(request))
		if registration == nil {
			// register has already canceled this rejected request.
			response.Header().Set("Content-Type", "application/json; charset=utf-8")
			response.Header().Set("Retry-After", "1")
			response.WriteHeader(http.StatusServiceUnavailable)
			_, _ = response.Write([]byte(`{"ok":false,"error":"server_restarting","message":"server restart in progress; retry when idle"}`))
			return
		}
		writer := &streamResponseWriter{
			ResponseWriter: response,
			shutdown:       shutdown,
			cancel:         cancel,
			request:        request.WithContext(ctx),
			registration:   registration,
		}
		defer func() {
			cancel()
			writer.release() // last: the complete next handler has returned
		}()
		next.ServeHTTP(writer, writer.request)
	})
}

func (shutdown *streamShutdown) register(cancel context.CancelFunc, inference bool) *streamRegistration {
	if shutdown == nil {
		return nil
	}
	registration := &streamRegistration{cancel: cancel, inference: inference}
	shutdown.mu.Lock()
	if shutdown.closed || shutdown.admissionClosed {
		shutdown.mu.Unlock()
		cancel()
		return nil
	}
	if len(shutdown.streams) == 0 {
		shutdown.idle = make(chan struct{})
	}
	shutdown.streams[registration] = struct{}{}
	shutdown.mu.Unlock()
	return registration
}

func (shutdown *streamShutdown) release(registration *streamRegistration) {
	if shutdown == nil || registration == nil {
		return
	}
	shutdown.mu.Lock()
	if _, exists := shutdown.streams[registration]; exists {
		delete(shutdown.streams, registration)
		if len(shutdown.streams) == 0 {
			close(shutdown.idle)
		}
	}
	shutdown.mu.Unlock()
}

// cancelAll seals admission and cancels every registered request. Cancellation
// itself does not remove a registration or count as handler completion.
func (shutdown *streamShutdown) cancelAll() {
	if shutdown == nil {
		return
	}
	shutdown.mu.Lock()
	if shutdown.closed {
		shutdown.mu.Unlock()
		return
	}
	shutdown.closed = true
	shutdown.admissionClosed = true
	registrations := make([]*streamRegistration, 0, len(shutdown.streams))
	for registration := range shutdown.streams {
		registrations = append(registrations, registration)
	}
	shutdown.mu.Unlock()
	for _, registration := range registrations {
		registration.cancel()
	}
}

// cancelNonInference 立即取消非推理流（WebUI watch 等），推理流留给收尾窗口。
func (shutdown *streamShutdown) cancelNonInference() {
	if shutdown == nil {
		return
	}
	shutdown.mu.Lock()
	registrations := make([]*streamRegistration, 0, len(shutdown.streams))
	for registration := range shutdown.streams {
		if !registration.inference && registration.streaming {
			registrations = append(registrations, registration)
		}
	}
	shutdown.mu.Unlock()
	for _, registration := range registrations {
		registration.cancel()
	}
}

// cancelInference ends the remaining inference requests after their drain
// window. Non-inference SSE was canceled by cancelNonInference (and a late
// SSE transition cancels itself in markStreaming). Plain requests must NOT be
// canceled here: http.Server.Shutdown still owns their graceful drain.
func (shutdown *streamShutdown) cancelInference() {
	if shutdown == nil {
		return
	}
	shutdown.mu.Lock()
	registrations := make([]*streamRegistration, 0, len(shutdown.streams))
	for registration := range shutdown.streams {
		if registration.inference {
			registrations = append(registrations, registration)
		}
	}
	shutdown.mu.Unlock()
	for _, registration := range registrations {
		registration.cancel()
	}
}

// waitInferenceIdle 等到没有正在生成的推理流，或上下文到期。轮询间隔取 100ms：
// 这里只在进程退出路径上跑一次，不需要更细。
func (shutdown *streamShutdown) waitInferenceIdle(ctx context.Context) {
	if shutdown == nil {
		return
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if shutdown.inferenceCount() == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (shutdown *streamShutdown) inferenceCount() int {
	if shutdown == nil {
		return 0
	}
	shutdown.mu.Lock()
	defer shutdown.mu.Unlock()
	count := 0
	for registration := range shutdown.streams {
		if registration.inference {
			count++
		}
	}
	return count
}

// cancelPlain cancels non-inference requests that kept their context during the
// graceful plain-request window (registration.inference == false covers plain
// requests and non-inference SSE). Only called after plain graceful drain failed
// its deadline; inference cancellation stays with cancelInference/cancelAll.
func (shutdown *streamShutdown) cancelPlain() {
	if shutdown == nil {
		return
	}
	shutdown.mu.Lock()
	registrations := make([]*streamRegistration, 0, len(shutdown.streams))
	for registration := range shutdown.streams {
		if !registration.inference {
			registrations = append(registrations, registration)
		}
	}
	shutdown.mu.Unlock()
	for _, registration := range registrations {
		registration.cancel()
	}
}

// closeAdmission seals ALL business requests on both HTTP listeners. The
// registry may then shrink only; socket closure is not used as a join proof.
func (shutdown *streamShutdown) closeAdmission() {
	if shutdown == nil {
		return
	}
	shutdown.mu.Lock()
	shutdown.admissionClosed = true
	shutdown.mu.Unlock()
}

func (shutdown *streamShutdown) admissionClosedFor(_ *http.Request) bool {
	if shutdown == nil {
		return false
	}
	shutdown.mu.Lock()
	defer shutdown.mu.Unlock()
	return shutdown.admissionClosed
}

func (shutdown *streamShutdown) markStreaming(registration *streamRegistration) {
	if shutdown == nil || registration == nil {
		return
	}
	shutdown.mu.Lock()
	registration.streaming = true
	cancel := shutdown.admissionClosed && !registration.inference
	shutdown.mu.Unlock()
	if cancel {
		registration.cancel()
	}
}

// waitRequestsIdle is a final join of the complete request chains, not a
// cancellation acknowledgment. Closed admission prevents zero->new races.
func (shutdown *streamShutdown) waitRequestsIdle(ctx context.Context) error {
	if shutdown == nil {
		return nil
	}
	shutdown.mu.Lock()
	if !shutdown.admissionClosed {
		shutdown.mu.Unlock()
		return fmt.Errorf("HTTP request join requires closed admission")
	}
	idle, active := shutdown.idle, len(shutdown.streams)
	shutdown.mu.Unlock()
	if active == 0 {
		return nil
	}
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		shutdown.mu.Lock()
		active = len(shutdown.streams)
		shutdown.mu.Unlock()
		if active == 0 {
			return nil
		}
		return fmt.Errorf("HTTP handler/finalizer join unknown (%d active): %w", active, ctx.Err())
	}
}

type streamResponseWriter struct {
	http.ResponseWriter
	shutdown     *streamShutdown
	cancel       context.CancelFunc
	request      *http.Request
	mu           sync.Mutex
	registration *streamRegistration
	streamMarked bool
}

func (writer *streamResponseWriter) markStream() {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.streamMarked {
		return
	}
	contentType := strings.ToLower(writer.Header().Get("Content-Type"))
	if !strings.Contains(contentType, "text/event-stream") {
		return
	}
	writer.streamMarked = true
	writer.shutdown.markStreaming(writer.registration)
}

func (writer *streamResponseWriter) WriteHeader(status int) {
	writer.markStream()
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *streamResponseWriter) Write(payload []byte) (int, error) {
	writer.markStream()
	return writer.ResponseWriter.Write(payload)
}

// Flush must be explicit: SSE handlers type-assert http.Flusher, and hiding
// the underlying writer would turn a working stream into a 500.
func (writer *streamResponseWriter) Flush() {
	writer.markStream()
	if flusher, ok := writer.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Preserve upgrades on the unchanged mixed listener when access logging is
// inside this request owner. The inference-only ingress still rejects upgrades.
func (writer *streamResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(writer.ResponseWriter).Hijack()
}

// Unwrap preserves http.ResponseController support (write deadlines,
// hijacking, flushing) through this wrapper.
func (writer *streamResponseWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *streamResponseWriter) release() {
	if writer == nil {
		return
	}
	writer.mu.Lock()
	registration := writer.registration
	writer.registration = nil
	writer.mu.Unlock()
	writer.shutdown.release(registration)
}

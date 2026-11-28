package webuisshreverseapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sshtunnel"
)

type syncResponseRecorder struct {
	mu       sync.Mutex
	recorder *httptest.ResponseRecorder
}

func newSyncResponseRecorder() *syncResponseRecorder {
	return &syncResponseRecorder{recorder: httptest.NewRecorder()}
}

func (r *syncResponseRecorder) Header() http.Header {
	return r.recorder.Header()
}

func (r *syncResponseRecorder) WriteHeader(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recorder.WriteHeader(status)
}

func (r *syncResponseRecorder) Write(payload []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recorder.Write(payload)
}

func (r *syncResponseRecorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recorder.Flush()
}

func (r *syncResponseRecorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recorder.Body.String()
}

func TestWatchStreamsInitialTunnelSnapshot(t *testing.T) {
	supervisor := &stubSupervisor{status: []sshtunnel.Status{{ConnectionID: "c1", State: "open", RemotePort: 22022, LocalPort: 22}}}
	handler, _ := NewHandler(Dependencies{Authorizer: stubAuthorizer{ok: true}, Connections: stubConnections{}, Supervisor: supervisor})
	request := httptest.NewRequest(http.MethodGet, WatchPath, nil)
	ctx, cancel := context.WithCancel(request.Context())
	request = request.WithContext(ctx)
	recorder := newSyncResponseRecorder()
	done := make(chan struct{})
	go func() { handler.ServeHTTP(recorder, request); close(done) }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(recorder.String(), `"type":"tunnels"`) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if !strings.Contains(recorder.String(), `"connectionId":"c1"`) {
		t.Fatalf("body = %s", recorder.String())
	}
}

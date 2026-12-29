package aihserver

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type testCloseResource struct {
	closed atomic.Bool
	err    error
	block  <-chan struct{}
}

func (r *testCloseResource) Close() error {
	if r.block != nil {
		<-r.block
	}
	r.closed.Store(true)
	return r.err
}

func TestCloseBoundedJoinAndReleasesResourcesForStuckHandlers(t *testing.T) {
	cases := []struct {
		name  string
		path  string
		sse   bool
		infer bool
	}{
		{name: "plain-json", path: "/v0/webui/test-stuck-plain", sse: false},
		{name: "sse-watch", path: "/v0/webui/test-stuck-sse", sse: true},
		{name: "inference-sse", path: "/v1/chat/completions", sse: true, infer: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			never := make(chan struct{})
			t.Cleanup(func() { close(never) })
			entered := make(chan struct{})

			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.sse {
					w.Header().Set("Content-Type", "text/event-stream")
				} else {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(http.StatusOK)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				close(entered)
				// Simulate a handler/finalizer stuck in non-context-aware work:
				// ignores both request cancellation and socket closure.
				<-never
			})

			rec1 := &testCloseResource{}
			rec2 := &testCloseResource{}
			server := newServer(handler, []io.Closer{rec1, rec2}, Options{}, nil)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() { _ = server.Serve(ln) }()

			go func() {
				req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+tc.path, nil)
				resp, err := http.DefaultClient.Do(req)
				if err == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
			}()

			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("handler did not start within 3s")
			}

			closeDone := make(chan error, 1)
			go func() { closeDone <- server.Close() }()

			select {
			case <-closeDone:
			case <-time.After(8 * time.Second):
				t.Fatalf("Close() blocked >8s on stuck handler (path=%s); lease and process would be retained", tc.path)
			}
			if !rec1.closed.Load() || !rec2.closed.Load() {
				t.Fatalf("Close must close shared resources even when handler join fails: rec1=%v rec2=%v", rec1.closed.Load(), rec2.closed.Load())
			}
		})
	}
}

func TestCloseContinuesClosingResourcesAfterErrorsAndTimeouts(t *testing.T) {
	t.Run("closer-error-does-not-skip-later-store-and-lease", func(t *testing.T) {
		rec1 := &testCloseResource{err: errors.New("first closer failed")}
		rec2 := &testCloseResource{}
		rec3 := &testCloseResource{}
		server := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}), []io.Closer{rec1, nil, rec2, rec3}, Options{}, nil)
		err := server.Close()
		if err == nil {
			t.Fatal("expected joined error from failing closer")
		}
		if !rec2.closed.Load() || !rec3.closed.Load() {
			t.Fatalf("a failing closer must not prevent later store/lease closers: rec2=%v rec3=%v", rec2.closed.Load(), rec3.closed.Load())
		}
	})

	t.Run("blocked-closer-does-not-starve-later-closers-or-exit", func(t *testing.T) {
		never := make(chan struct{})
		t.Cleanup(func() { close(never) })
		recBlocked := &testCloseResource{block: never}
		recNext := &testCloseResource{}
		server := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}), []io.Closer{recBlocked, recNext}, Options{}, nil)

		done := make(chan error, 1)
		go func() { done <- server.Close() }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("expected timeout error when a closer blocks indefinitely")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Close() hung on a blocking resource Close()")
		}
		if !recNext.closed.Load() {
			t.Fatal("blocked earlier closer starved subsequent resource Close()")
		}
	})
}

func TestShutdownDeadlineCancelsPlainRequestsAndClosesConnections(t *testing.T) {
	entered := make(chan struct{})
	sawCtxCancel := make(chan struct{})
	rec := &testCloseResource{}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Plain non-SSE request: never marked streaming, so cancelNonInference
		// must NOT be its only cancellation source on drain deadline.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		close(entered)
		<-r.Context().Done()
		close(sawCtxCancel)
	})
	server := newServer(handler, []io.Closer{rec}, Options{}, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { _ = server.Serve(ln) }()

	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/v0/webui/plain-task", nil)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("plain handler did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	shutErr := server.Shutdown(ctx)
	cancel()
	if shutErr == nil {
		t.Fatal("expected Shutdown deadline error for handler that did not self-finish")
	}

	select {
	case <-sawCtxCancel:
	case <-time.After(2 * time.Second):
		t.Fatal("plain request context was NOT canceled after Shutdown drain deadline; handler leaks into Close()")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- server.Close() }()
	select {
	case <-closeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Close() hung after Shutdown cancellation")
	}
	if !rec.closed.Load() {
		t.Fatal("resource not closed")
	}
	select {
	case <-clientDone:
	case <-time.After(2 * time.Second):
		t.Fatal("client connection was not closed after Shutdown deadline")
	}
}

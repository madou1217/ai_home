package webuiaccountbrowserliveapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
)

const controllerHeader = "X-AIH-Browser-Session"

// maxBrowserStreams bounds concurrent surfaces. Each stream owns one isolated
// profile and one browser process; the host lock still rejects two controllers
// for the same profile.
const maxBrowserStreams = 8

// httpSession is a single, non-resumable control lease. It is not an account
// profile. The slot stays owned until Serve has finished native cleanup.
type httpSession struct {
	ctx        context.Context
	cancel     context.CancelFunc
	token      string
	scope      Scope
	commands   chan accountbrowserview.Command
	frames     chan accountbrowserview.Event
	events     chan accountbrowserview.Event
	commandMu  sync.Mutex
	started    bool
	ended      bool
	startTimer *time.Timer
	// doneCh closes after Serve has returned (browser shutdown and runtime lease
	// release complete), not when the HTTP connection merely disconnects.
	doneCh chan struct{}
}

func sameStreamScope(a, b Scope) bool {
	if a.Kind != b.Kind {
		return false
	}
	key := func(s Scope) string {
		if s.TombstoneDir != "" {
			return s.TombstoneDir
		}
		return s.DataDir
	}
	return key(a) != "" && key(a) == key(b)
}

func (s *httpSession) Receive(ctx context.Context) (accountbrowserview.Command, error) {
	if err := ctx.Err(); err != nil {
		return accountbrowserview.Command{}, err
	}
	if err := s.ctx.Err(); err != nil {
		return accountbrowserview.Command{}, err
	}
	select {
	case <-ctx.Done():
		return accountbrowserview.Command{}, ctx.Err()
	case <-s.ctx.Done():
		return accountbrowserview.Command{}, s.ctx.Err()
	case command := <-s.commands:
		if err := ctx.Err(); err != nil {
			return accountbrowserview.Command{}, err
		}
		if err := s.ctx.Err(); err != nil {
			return accountbrowserview.Command{}, err
		}
		return command, nil
	}
}

func (s *httpSession) Send(ctx context.Context, event accountbrowserview.Event) error {
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	raw, err := json.Marshal(event)
	if err != nil || len(raw) > maxServerEventBytes {
		return errEventTooLarge
	}
	if event.Type == "frame" {
		select {
		case s.frames <- event:
		default:
			select {
			case <-s.frames:
			default:
			}
			select {
			case s.frames <- event:
			default:
			}
		}
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return s.ctx.Err()
	case s.events <- event:
		return nil
	}
}

func (h *Handler) serveHTTPStream(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	var body ScopeRequest
	raw, err := readCommandBody(w, r)
	if err != nil || decodeStrictSingleJSON(raw, &body) != nil {
		writeError(w, http.StatusBadRequest, "invalid_browser_stream_request")
		return
	}
	scope, err := resolveScope(r.Context(), h.scopeResolver, body)
	if err != nil {
		writeScopeError(w, err)
		return
	}
	if binder, ok := h.scopeResolver.(ProxyBinder); ok {
		scope, err = binder.BindProxy(r.Context(), scope)
		if err != nil {
			writeScopeError(w, err)
			return
		}
	}
	// Second line of defense: an explicit proxy that failed to resolve must
	// never become a direct connection.
	if scope.ProxyRequired && strings.TrimSpace(scope.ProxyURL) == "" {
		writeError(w, http.StatusServiceUnavailable, "browser_proxy_unavailable")
		return
	}
	supported := h.runtime.Supported()
	if provider, ok := h.runtime.(interface {
		Capabilities(context.Context) accountbrowserview.Capabilities
	}); ok {
		supported = provider.Capabilities(r.Context()).Supported
	}
	if !supported {
		writeError(w, http.StatusNotImplemented, "browser_host_platform_unavailable")
		return
	}
	if _, ok := w.(http.Flusher); !ok {
		writeError(w, http.StatusInternalServerError, "browser_stream_unavailable")
		return
	}
	// Refuse wrappers/transports without enforceable write limits BEFORE a
	// control lease is published or a runtime can start. Never silently ignore
	// ErrNotSupported for a remotely accessible native-control stream.
	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		writeError(w, http.StatusServiceUnavailable, "browser_stream_deadline_unavailable")
		return
	}
	if err := controller.SetWriteDeadline(time.Time{}); err != nil {
		writeError(w, http.StatusServiceUnavailable, "browser_stream_deadline_unavailable")
		return
	}
	tokenBytes := make([]byte, 32)
	if _, err = rand.Read(tokenBytes); err != nil {
		writeError(w, http.StatusServiceUnavailable, "browser_stream_unavailable")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	session := &httpSession{ctx: ctx, cancel: cancel, token: hex.EncodeToString(tokenBytes), scope: scope, commands: make(chan accountbrowserview.Command, 32), frames: make(chan accountbrowserview.Event, 1), events: make(chan accountbrowserview.Event, 8), doneCh: make(chan struct{})}
	h.takeoverMu.Lock()
	if body.Takeover {
		// Explicit start/wake consent: stop an existing controller for the same
		// profile and wait for its Serve cleanup before claiming the profile.
		h.streamMu.Lock()
		victims := make([]*httpSession, 0, 1)
		for token, other := range h.streams {
			if token != session.token && other.ctx.Err() == nil && sameStreamScope(other.scope, session.scope) {
				victims = append(victims, other)
			}
		}
		h.streamMu.Unlock()
		for _, victim := range victims {
			victim.commandMu.Lock()
			victim.ended = true
			victim.commandMu.Unlock()
			victim.cancel()
		}
		for _, victim := range victims {
			select {
			case <-victim.doneCh:
			case <-ctx.Done():
			case <-time.After(25 * time.Second):
			}
		}
		if ctx.Err() != nil {
			h.takeoverMu.Unlock()
			cancel()
			writeError(w, http.StatusServiceUnavailable, "browser_stream_unavailable")
			return
		}
	}
	h.streamMu.Lock()
	if len(h.streams) >= maxBrowserStreams {
		h.streamMu.Unlock()
		h.takeoverMu.Unlock()
		cancel()
		writeError(w, http.StatusTooManyRequests, "browser_session_limit")
		return
	}
	session.startTimer = time.AfterFunc(15*time.Second, cancel)
	h.streams[session.token] = session
	h.streamMu.Unlock()
	h.takeoverMu.Unlock()
	defer cancel()
	defer session.startTimer.Stop()
	done := make(chan error, 1)
	go func() {
		options := accountbrowserview.ScopedOptions{
			Task:         scope.Kind == ScopeTask,
			DataDir:      scope.DataDir,
			TombstoneDir: scope.TombstoneDir,
			ProxyURL:     scope.ProxyURL,
			Browser:      scope.Browser,
			Width:        scope.Width,
			Height:       scope.Height,
		}
		if scope.Import != nil {
			options.Import = &accountbrowserview.CookieImportOptions{
				Browser: scope.Import.Browser,
				Profile: scope.Import.Profile,
				Domain:  scope.Import.Domain,
			}
		}
		var serveErr error
		if scoped, ok := h.runtime.(ProxyScopedRuntime); ok {
			serveErr = scoped.ServeScopedWithOptions(ctx, session, options)
		} else if scope.Kind == ScopeAccount || scope.Kind == ScopeJob {
			if legacy, ok := h.runtime.(ScopedRuntime); ok && scope.Import == nil && scope.Browser == "" {
				serveErr = legacy.ServeScoped(ctx, session, scope.DataDir)
			} else {
				serveErr = ErrScopeUnavailable
			}
		} else if scope.Import != nil || scope.Browser != "" {
			serveErr = ErrScopeUnavailable
		} else {
			serveErr = h.runtime.Serve(ctx, session)
		}
		err := serveErr
		session.commandMu.Lock()
		session.ended = true
		session.commandMu.Unlock()
		h.streamMu.Lock()
		if h.streams[session.token] == session {
			delete(h.streams, session.token)
		}
		h.streamMu.Unlock()
		close(session.doneCh)
		done <- err
	}()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	write := func(event any) (result error) {
		raw, err := json.Marshal(event)
		if err != nil || len(raw) > maxServerEventBytes {
			return errEventTooLarge
		}
		if err = controller.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
			return err
		}
		// Deadlines apply to one publication, not the idle time between frames.
		defer func() {
			if clear := controller.SetWriteDeadline(time.Time{}); result == nil {
				result = clear
			}
		}()
		if _, err = w.Write(append(raw, '\n')); err != nil {
			return err
		}
		return controller.Flush()
	}
	if err = write(struct {
		Type  string `json:"type"`
		Token string `json:"controlToken"`
	}{"session", session.token}); err != nil {
		return
	}
	heartbeat := time.NewTicker(5 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case err := <-done:
			for len(session.events) > 0 {
				if write(<-session.events) != nil {
					return
				}
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				code := accountbrowserview.PublicErrorCode(err)
				_ = write(accountbrowserview.Event{Type: "error", Error: code})
			}
			return
		case <-r.Context().Done():
			select {
			case <-done:
			case <-time.After(25 * time.Second):
			}
			return
		case <-ctx.Done():
			// Serve still owns browser shutdown and profile lease release. Keep
			// EOF after cleanup (bounded) so an immediate reconnect on EOF never
			// races a half-released lease.
			select {
			case <-done:
			case <-time.After(25 * time.Second):
			}
			return
		case event := <-session.events:
			if write(event) != nil {
				return
			}
		case event := <-session.frames:
			if write(event) != nil {
				return
			}
		case <-heartbeat.C:
			if write(accountbrowserview.Event{Type: "heartbeat"}) != nil {
				return
			}
		}
	}
}

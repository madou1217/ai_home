// Package clipboardlocalui is an explicit local-device operator console.
// Do not mount it on the shared WebUI, management server, relay or proxy.
package clipboardlocalui

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"

	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	app "github.com/madou1217/ai_home/application/clipboarde2ee"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

//go:embed index.html console.js console.css
var assets embed.FS

type Access struct {
	Origin string
	Secret string `json:"-"` // display locally once; never log or put into a URL
}

// OnlineActions is available only for the explicitly composed single-owner
// resident console. Neither action sends directly or changes trust.
type OnlineActions struct {
	Enqueue  func(context.Context, network.NodeID, string, []byte) (wire.OutboxStatus, error)
	Status   func(context.Context, string) (wire.OutboxStatus, error)
	List     func(context.Context, string) (wire.OutboxPage, error)
	Capacity func(context.Context) (wire.IssuerCapacitySnapshot, error)
}

type Console struct {
	server   *http.Server
	cancel   context.CancelFunc
	done     chan struct{}
	serveErr error
}
type operator struct {
	origin, host  string
	digest        [32]byte
	receiver      *app.Receiver
	online        *OnlineActions
	slot          chan struct{} // serialize local actions and approval lifecycle
	pending       wire.StaleInboxApproval
	approvalID    string
	approvalUntil time.Time
}

func randomID() (string, error) {
	var b [32]byte
	defer clear(b[:])
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// Open creates a fresh literal loopback listener and independent random
// operator credential. The caller owns local delivery of Access.Secret and
// must Close successfully before closing the receiver dependencies. No
// automatic production startup or use of a management key.
func Open(ctx context.Context, r *app.Receiver) (*Console, Access, error) {
	return open(ctx, r, nil)
}
func OpenOnline(ctx context.Context, r *app.Receiver, actions OnlineActions) (*Console, Access, error) {
	if actions.Enqueue == nil || actions.Status == nil || actions.List == nil || actions.Capacity == nil {
		return nil, Access{}, wire.ErrEnvelope
	}
	return open(ctx, r, &actions)
}
func open(ctx context.Context, r *app.Receiver, online *OnlineActions) (*Console, Access, error) {
	if r == nil {
		return nil, Access{}, wire.ErrEnvelope
	}
	if err := ctx.Err(); err != nil {
		return nil, Access{}, err
	}
	secret, err := randomID()
	if err != nil {
		return nil, Access{}, err
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, Access{}, err
	}
	life, cancel := context.WithCancel(ctx)
	host := l.Addr().String()
	origin := "http://" + host
	h := &operator{host: host, origin: origin, digest: sha256.Sum256([]byte(secret)), receiver: r, online: online, slot: make(chan struct{}, 1)}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 42 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return life }}
	c := &Console{server: srv, cancel: cancel, done: make(chan struct{})}
	// Shutdown owns listener closure; do not independently close its raw
	// socket and cause a false double-close failure during clean cancellation.
	stop := context.AfterFunc(life, func() { _ = srv.Shutdown(context.Background()) })
	go func() {
		defer close(c.done)
		defer stop()
		defer cancel()
		e := srv.Serve(l)
		if e != nil && !errors.Is(e, http.ErrServerClosed) {
			c.serveErr = e
		}
	}()
	return c, Access{Origin: origin, Secret: secret}, nil
}

// Wait joins the listener lifecycle, or returns on caller cancellation.
// Close must still be called to join active HTTP handlers.
func (c *Console) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return c.serveErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Console) Close(ctx context.Context) error {
	c.cancel()
	e := c.server.Shutdown(ctx)
	select {
	case <-c.done:
		return errors.Join(e, c.serveErr)
	case <-ctx.Done():
		return errors.Join(e, ctx.Err())
	}
}
func (h *operator) resetApproval() {
	h.pending = wire.StaleInboxApproval{}
	h.approvalID = ""
	h.approvalUntil = time.Time{}
}

func (h *operator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'")
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || host != "127.0.0.1" || r.Host != h.host || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.IsAbs() {
		http.Error(w, "forbidden", 403)
		return
	}
	for _, k := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP", "Via", "CF-Connecting-IP"} {
		if len(r.Header.Values(k)) != 0 {
			http.Error(w, "forbidden", 403)
			return
		}
	}
	if r.Method == "GET" {
		var name, media string
		switch r.URL.Path {
		case "/":
			name = "index.html"
			media = "text/html; charset=utf-8"
		case "/console.js":
			name = "console.js"
			media = "text/javascript; charset=utf-8"
		case "/console.css":
			name = "console.css"
			media = "text/css; charset=utf-8"
		default:
			http.NotFound(w, r)
			return
		}
		b, err := assets.ReadFile(name)
		if err != nil {
			http.Error(w, "unavailable", 503)
			return
		}
		w.Header().Set("Content-Type", media)
		_, _ = w.Write(b)
		return
	}
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != h.origin || r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		http.Error(w, "forbidden", 403)
		return
	}
	if len(r.Header.Values("Authorization")) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	raw := r.Header.Get("Authorization")
	if len(raw) != 50 || !strings.HasPrefix(raw, "Bearer ") {
		http.Error(w, "unauthorized", 401)
		return
	}
	got := sha256.Sum256([]byte(raw[7:]))
	if subtle.ConstantTimeCompare(got[:], h.digest[:]) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	if r.Header.Get("Content-Type") != "application/json" || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Encoding") != "" {
		http.Error(w, "invalid request", 400)
		return
	}
	select {
	case h.slot <- struct{}{}:
		defer func() { <-h.slot }()
	default:
		http.Error(w, "busy", 429)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	if r.URL.Path == "/api/enqueue" || r.URL.Path == "/api/enqueue-with-id" || r.URL.Path == "/api/outbox-status" || r.URL.Path == "/api/outbox-list" || r.URL.Path == "/api/capacity" {
		h.resetApproval()
		h.onlineRequest(ctx, w, r)
		return
	}
	if h.online != nil && (r.URL.Path == "/api/pull" || r.URL.Path == "/api/preview" || r.URL.Path == "/api/retire") {
		h.resetApproval()
		http.Error(w, "operation blocked", 409)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	defer r.Body.Close()
	var input struct {
		After    *wire.InboxPosition `json:"after,omitempty"`
		Position *wire.InboxPosition `json:"position,omitempty"`
		Approval string              `json:"approval,omitempty"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err = dec.Decode(&input); err != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		http.Error(w, "invalid request", 400)
		return
	}
	if ctx.Err() != nil {
		http.Error(w, "expired", 408)
		return
	}
	if r.URL.Path != "/api/retire" {
		h.resetApproval()
	}
	var result any
	switch r.URL.Path {
	case "/api/capabilities":
		if input.After != nil || input.Position != nil || input.Approval != "" {
			http.Error(w, "invalid request", 400)
			return
		}
		result = map[string]bool{"online": h.online != nil}
	case "/api/list":
		if input.Position != nil || input.Approval != "" {
			http.Error(w, "invalid request", 400)
			return
		}
		result, err = h.receiver.ListInbox(ctx, input.After)
	case "/api/read":
		if input.After != nil || input.Approval != "" || input.Position == nil || !input.Position.Valid() {
			http.Error(w, "invalid request", 400)
			return
		}
		var p []byte
		p, err = h.receiver.Read(ctx, input.Position.Sender, input.Position.MessageID)
		defer clear(p)
		if err == nil {
			if !utf8.Valid(p) {
				err = wire.ErrEnvelope
			} else {
				result = struct {
					Text string `json:"text"`
				}{string(p)}
			}
		}
	case "/api/pull":
		if input.After != nil || input.Position != nil || input.Approval != "" {
			http.Error(w, "invalid request", 400)
			return
		}
		h.resetApproval()
		var p app.ReceiveResult
		p, err = h.receiver.PullOnce(ctx)
		// Even on partial success the durable progress is authoritative. Do not
		// return untrusted raw upstream errors or cache plaintext.
		if err == nil {
			result = map[string]any{"imported": p.Imported, "duplicates": p.Duplicates}
		}
	case "/api/preview":
		if input.After != nil || input.Position != nil || input.Approval != "" {
			http.Error(w, "invalid request", 400)
			return
		}
		h.resetApproval()
		var a wire.StaleInboxApproval
		a, err = h.receiver.PreviewStaleHead(ctx)
		if err == nil {
			h.approvalID, err = randomID()
			if err == nil {
				h.pending = a
				h.approvalUntil = time.Now().Add(90 * time.Second)
				result = map[string]any{"approval": h.approvalID, "sender": a.Header.Sender, "messageId": a.Header.ID, "exchangeId": a.Header.ExchangeID, "expiresAt": a.Header.ExpiresAt, "unauthenticated": true}
			}
		}
	case "/api/retire":
		if input.After != nil || input.Position != nil || input.Approval == "" {
			http.Error(w, "invalid request", 400)
			return
		}
		if input.Approval != h.approvalID || !time.Now().Before(h.approvalUntil) {
			h.resetApproval()
			http.Error(w, "approval expired", 409)
			return
		}
		a := h.pending
		h.resetApproval()
		err = h.receiver.RetireStaleHead(ctx, a)
		result = map[string]bool{"retired": true}
	case "/api/clear":
		if input.After != nil || input.Position != nil || input.Approval != "" {
			http.Error(w, "invalid request", 400)
			return
		}
		h.resetApproval()
		result = map[string]bool{"cleared": true}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			http.Error(w, "expired", 408)
		} else {
			http.Error(w, "operation blocked", 409)
		}
		return
	}
	if ctx.Err() != nil {
		http.Error(w, "expired", 408)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	// JSON encoder HTML-escapes by default; the UI renders exclusively text.
	_ = json.NewEncoder(w).Encode(result)
}

// Keep online input separate from the inbox/retirement schema. JSON can
// escape each UTF-8 byte into several characters; both raw and decoded
// sizes are bounded. Never expose transport errors or submitted plaintext.
func (h *operator) onlineRequest(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if h.online == nil {
		http.NotFound(w, r)
		return
	}
	limit := int64(8192)
	if r.URL.Path == "/api/enqueue" || r.URL.Path == "/api/enqueue-with-id" {
		limit = 6*wire.MaxPlaintext + 1024
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	defer r.Body.Close()
	raw, e := io.ReadAll(r.Body)
	defer clear(raw)
	if e != nil || !utf8.Valid(raw) {
		http.Error(w, "invalid request", 400)
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if r.URL.Path == "/api/outbox-list" || r.URL.Path == "/api/capacity" {
		var in struct {
			Before string `json:"before,omitempty"`
		}
		if dec.Decode(&in) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		var extra any
		if dec.Decode(&extra) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		if ctx.Err() != nil {
			http.Error(w, "expired", 408)
			return
		}
		var value any
		if r.URL.Path == "/api/outbox-list" {
			value, e = h.online.List(ctx, in.Before)
		} else {
			if in.Before != "" {
				http.Error(w, "invalid request", 400)
				return
			}
			value, e = h.online.Capacity(ctx)
		}
		if e != nil {
			http.Error(w, "operation blocked", 409)
			return
		}
		if ctx.Err() != nil {
			http.Error(w, "expired", 408)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
		return
	}
	var st wire.OutboxStatus
	if r.URL.Path == "/api/enqueue" || r.URL.Path == "/api/enqueue-with-id" {
		var in struct {
			Recipient network.NodeID  `json:"recipient"`
			Text      string          `json:"text"`
			MessageID json.RawMessage `json:"messageId,omitempty"`
		}
		if dec.Decode(&in) != nil || !network.ValidNodeID(in.Recipient) || in.Recipient == h.receiver.Local() || in.Recipient == h.receiver.Issuer() || len(in.Text) == 0 || len(in.Text) > wire.MaxPlaintext || !utf8.ValidString(in.Text) {
			http.Error(w, "invalid request", 400)
			return
		}
		var id string
		if r.URL.Path == "/api/enqueue-with-id" {
			if json.Unmarshal(in.MessageID, &id) != nil || !wire.ValidMessageID(id) {
				http.Error(w, "invalid request", 400)
				return
			}
		} else if in.MessageID != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		var extra any
		if dec.Decode(&extra) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		if ctx.Err() != nil {
			http.Error(w, "expired", 408)
			return
		}
		text := []byte(in.Text)
		defer clear(text)
		st, e = h.online.Enqueue(ctx, in.Recipient, id, text)
	} else {
		var in struct {
			MessageID string `json:"messageId"`
		}
		if dec.Decode(&in) != nil || !wire.ValidMessageID(in.MessageID) {
			http.Error(w, "invalid request", 400)
			return
		}
		var extra any
		if dec.Decode(&extra) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		st, e = h.online.Status(ctx, in.MessageID)
	}
	if e != nil {
		http.Error(w, "operation blocked", 409)
		return
	}
	if ctx.Err() != nil {
		http.Error(w, "expired", 408)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	// Cursor/revision are strings for safe display without JavaScript rounding.
	_ = json.NewEncoder(w).Encode(struct {
		MessageID   string           `json:"messageId"`
		State       wire.OutboxState `json:"state"`
		Attempts    int              `json:"attempts"`
		Revision    int64            `json:"revision,string"`
		Cursor      int64            `json:"cursor,string"`
		NextAttempt int64            `json:"nextAttempt"`
	}{st.MessageID, st.State, st.Attempts, st.Revision, st.Cursor, st.NextAttempt})
}

// Package clipboardlocalui is an explicit local-device operator console.
// Do not mount it on the shared WebUI, management server, relay or proxy.
package clipboardlocalui

import (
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
)

//go:embed index.html console.js console.css
var assets embed.FS

type Access struct {
	Origin string
	Secret string `json:"-"` // display locally once; never log or put into a URL
}
type Console struct {
	server *http.Server
	cancel context.CancelFunc
	done   chan struct{}
}
type operator struct {
	origin, host  string
	digest        [32]byte
	receiver      *app.Receiver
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
	h := &operator{host: host, origin: origin, digest: sha256.Sum256([]byte(secret)), receiver: r, slot: make(chan struct{}, 1)}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 42 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return life }}
	c := &Console{server: srv, cancel: cancel, done: make(chan struct{})}
	stop := context.AfterFunc(life, func() { _ = l.Close() })
	go func() { defer close(c.done); defer stop(); defer cancel(); _ = srv.Serve(l) }()
	return c, Access{Origin: origin, Secret: secret}, nil
}

// Wait joins the listener lifecycle, or returns on caller cancellation.
// Close must still be called to join active HTTP handlers.
func (c *Console) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Console) Close(ctx context.Context) error {
	c.cancel()
	if err := c.server.Shutdown(ctx); err != nil {
		return err
	}
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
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

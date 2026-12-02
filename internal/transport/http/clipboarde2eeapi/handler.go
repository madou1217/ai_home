package clipboarde2eeapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

type Mailbox interface {
	Put(context.Context, network.ClipboardServiceGrant, wire.Envelope) (int64, error)
	List(context.Context, network.ClipboardServiceGrant, int64) ([]wire.Item, error)
}
type GrantGate interface {
	WithClipboardMailboxGrant(context.Context, network.ClipboardServiceGrant, network.NodeID, func(context.Context) error) error
}
type Handler struct {
	auth    *Authorizer
	gate    GrantGate
	mailbox Mailbox
	slots   chan struct{}
}

func NewHandler(auth *Authorizer, gate GrantGate, mailbox Mailbox) (*Handler, error) {
	if auth == nil || gate == nil || mailbox == nil {
		return nil, network.ErrClipboardServiceToken
	}
	return &Handler{auth: auth, gate: gate, mailbox: mailbox, slots: make(chan struct{}, 16)}, nil
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h == nil || r == nil || r.URL == nil || r.URL.Path != ItemsPath || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		http.Error(w, "not found", 404)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		http.Error(w, "busy", 503)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	g, err := h.auth.Authorize(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", 401)
		return
	}
	if g.ExpiresAt <= time.Now().Unix() {
		http.Error(w, "unauthorized", 401)
		return
	}
	var response any
	if r.Method == http.MethodPost {
		media, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if e != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Encoding") != "" || len(r.Header.Values(wire.CursorHeader)) != 0 {
			http.Error(w, "invalid request", 400)
			return
		}
		if r.ContentLength > wire.MaxEnvelopeJSON {
			http.Error(w, "too large", 413)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, wire.MaxEnvelopeJSON)
		defer r.Body.Close()
		var envelope wire.Envelope
		if e = decodeJSON(r.Body, &envelope); e != nil {
			var large *http.MaxBytesError
			if errors.As(e, &large) {
				http.Error(w, "too large", 413)
			} else {
				http.Error(w, "invalid request", 400)
			}
			return
		}
		if e = envelope.Validate(time.Now()); e != nil || envelope.Header.Sender != g.Subject {
			http.Error(w, "invalid envelope", 400)
			return
		}
		var cursor int64
		err = h.gate.WithClipboardMailboxGrant(ctx, g, envelope.Header.Recipient, func(c context.Context) error {
			var e error
			cursor, e = h.mailbox.Put(c, g, envelope)
			return e
		})
		if err == nil && cursor <= 0 {
			err = wire.ErrEnvelope
		}
		response = wire.PushReceipt{Cursor: cursor}
	} else {
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.Header.Get("Content-Encoding") != "" {
			http.Error(w, "invalid request", 400)
			return
		}
		after, e := parseCursor(r.Header.Values(wire.CursorHeader))
		if e != nil {
			http.Error(w, "invalid cursor", 400)
			return
		}
		var items []wire.Item
		err = h.gate.WithClipboardMailboxGrant(ctx, g, "", func(c context.Context) error {
			var e error
			items, e = h.mailbox.List(c, g, after)
			return e
		})
		if err == nil {
			if len(items) > wire.MaxPageItems {
				err = wire.ErrEnvelope
			}
			for _, item := range items {
				if item.Cursor <= after || item.Envelope.Header.Recipient != g.Subject || item.Envelope.Validate(time.Now()) != nil {
					err = wire.ErrEnvelope
					break
				}
				after = item.Cursor
			}
		}
		if items == nil {
			items = []wire.Item{}
		}
		response = wire.PullPage{Items: items}
	}
	if err != nil {
		writeMailboxError(w, err)
		return
	}
	if ctx.Err() != nil || g.ExpiresAt <= time.Now().Unix() {
		http.Error(w, "request expired", 408)
		return
	}
	b, err := json.Marshal(response)
	if err != nil || len(b) > wire.MaxPageJSON {
		http.Error(w, "unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func decodeJSON(r io.Reader, dst any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err != nil {
			return err
		}
		return wire.ErrEnvelope
	}
	return nil
}
func parseCursor(values []string) (int64, error) {
	if len(values) == 0 {
		return 0, nil
	}
	if len(values) != 1 || len(values[0]) > 19 {
		return 0, wire.ErrEnvelope
	}
	n, e := strconv.ParseInt(values[0], 10, 64)
	if e != nil || n < 0 || strconv.FormatInt(n, 10) != values[0] {
		return 0, wire.ErrEnvelope
	}
	return n, nil
}
func writeMailboxError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, wire.ErrMailboxCapacity):
		http.Error(w, "capacity", 429)
	case errors.Is(err, wire.ErrMailboxConflict):
		http.Error(w, "conflict", 409)
	case errors.Is(err, wire.ErrEnvelope):
		http.Error(w, "invalid envelope", 400)
	case errors.Is(err, network.ErrTrust), errors.Is(err, network.ErrRevoked), errors.Is(err, network.ErrEpoch), errors.Is(err, network.ErrService), errors.Is(err, network.ErrIdentity), errors.Is(err, network.ErrClipboardServiceToken):
		http.Error(w, "forbidden", 403)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		http.Error(w, "request expired", 408)
	default:
		http.Error(w, "unavailable", 503)
	}
}

package gatewaytraffic

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/requestid"
)

// Result contains no payloads, headers, URLs, credentials or upstream messages.
// RequestID is a correlation label supplied by the client or gateway, not a
// unique key (one WebSocket can carry many separate generations).
type Result struct {
	RequestID, Endpoint, SessionID      string
	Provider, AccountRef, Model, Effort string
	Transport, ErrorCode                string
	LedgerID                            int64
	Status                              int
	TimedOut                            bool
	At, Started                         time.Time
}

type Sink func(Result)
type socketKey struct{}
type exchangeKey struct{}
type socket struct {
	session string
	sink    Sink
}

type Exchange struct {
	mu     sync.Mutex
	result Result
	sink   Sink
}

func WithSocket(ctx context.Context, session string, sink Sink) context.Context {
	return context.WithValue(ctx, socketKey{}, socket{session, sink})
}

func StartTurn(ctx context.Context, model string) context.Context {
	if ctx == nil {
		return context.Background()
	}
	s, ok := ctx.Value(socketKey{}).(socket)
	if !ok {
		return ctx
	}
	return Start(ctx, "/v1/responses", s.session, model, s.sink)
}

func Start(ctx context.Context, endpoint, session, model string, sink Sink) context.Context {
	x := &Exchange{sink: sink, result: Result{RequestID: requestid.FromContext(ctx), Endpoint: endpoint, SessionID: session, Model: model, Started: time.Now()}}
	return context.WithValue(ctx, exchangeKey{}, x)
}

func From(ctx context.Context) *Exchange {
	if ctx == nil {
		return nil
	}
	x, _ := ctx.Value(exchangeKey{}).(*Exchange)
	return x
}

func (x *Exchange) Requested(model, effort string) {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.result.Model = model
	x.result.Effort = effort
}

// ForwardedEffort records only the explicit effort in the final encoded outbound
// payload. It is a dispatch fact, not evidence that a provider honored the hint.
// Missing/invalid values clear requested or previous-attempt metadata.
func (x *Exchange) ForwardedEffort(effort string) {
	if x == nil {
		return
	}
	if !inference.ReasoningEffort(effort).IsValid() {
		effort = ""
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.result.Effort = effort
}

// Attempts may switch accounts. Only the final dispatch is attributed; a
// failed attempt alone does not make the client request a failure.
func (x *Exchange) Routed(provider, account, model string) {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.result.Provider = provider
	x.result.AccountRef = account
	x.result.Model = model
}

func (x *Exchange) Session() string {
	if x == nil {
		return ""
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.result.SessionID
}

func (x *Exchange) BindSession(session string) {
	if x == nil || session == "" {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.result.SessionID = session
}

// Committed binds a fact only after its transaction has committed. A shared
// client request ID is never sufficient evidence for joining the two tables.
func (x *Exchange) Committed(id int64) {
	if x == nil || id <= 0 {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.result.LedgerID = id
}

func (x *Exchange) Failed(code string) {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if code == "deadline_exceeded" {
		x.result.TimedOut = true
	}
	if code != "" && x.result.ErrorCode == "" {
		x.result.ErrorCode = code
	}
}

// Finish publishes at most once. A stream may fail after HTTP 200; a long
// successful generation is not a timeout. Only publish controlled error codes.
func (x *Exchange) Finish(status int, transport, failure string) {
	if x == nil {
		return
	}
	x.mu.Lock()
	sink, r := x.sink, x.result
	x.sink = nil
	x.mu.Unlock()
	if sink == nil {
		return
	}
	// Model labels originate in untrusted request data. Never retain a body-sized label.
	if len(r.Model) > 256 || strings.ContainsAny(r.Model, "\r\n\x00") || strings.HasPrefix(r.Model, "sk-") {
		r.Model = ""
	}
	r.At = time.Now()
	r.Status = status
	r.Transport = transport
	r.TimedOut = r.TimedOut || failure == "deadline_exceeded"
	if r.ErrorCode == "" {
		r.ErrorCode = failure
	}
	if r.ErrorCode != "" && (len(r.ErrorCode) > 64 || requestid.Sanitize(r.ErrorCode) != r.ErrorCode || strings.Contains(strings.ToLower(r.ErrorCode), "sk-")) {
		r.ErrorCode = "upstream_error"
	}
	sink(r)
}

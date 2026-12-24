package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

const (
	viewTTL     = 15 * time.Minute
	maxHandles  = 128
	maxInFlight = 8
	maxViewCall = 256 << 10
)

type UIRequest struct {
	Kind      string          `json:"kind"`
	ID        string          `json:"id"`
	Handle    string          `json:"handle"`
	Name      string          `json:"name"`
	Offset    int             `json:"offset"`
	RequestID string          `json:"requestId"`
	Action    string          `json:"action"`
	Params    json.RawMessage `json:"params"`
	Ticket    string          `json:"ticket"`
}

type confirmation struct {
	request, action, revision string
	params                    [32]byte
	expires                   time.Time
}

// A handle holds no execution lease, asset bytes or credentials. Sessions and
// single-use confirmations are bounded even if clients disappear without close.
type viewSession struct {
	principal  [32]byte
	id         string
	generation int64
	expires    time.Time
	inFlight   map[string]bool
	tickets    map[string]confirmation
}
type viewSessions struct {
	sync.Mutex
	byHandle map[string]*viewSession
}

func expiredView() error {
	return pluginerr.New("plugin_ui_expired", "插件界面已失效，请重新打开")
}
func invalidViewCall() error { return pluginerr.New("plugin_ui_invalid", "插件界面请求无效") }

func (r *viewSessions) current(handle string, principal [32]byte) *viewSession {
	session := r.byHandle[handle]
	if session == nil || session.principal != principal {
		return nil
	}
	if !time.Now().Before(session.expires) {
		delete(r.byHandle, handle)
		return nil
	}
	return session
}

func (r *viewSessions) open(principal [32]byte, b viewBinding) (any, error) {
	r.Lock()
	defer r.Unlock()
	if r.byHandle == nil {
		r.byHandle = make(map[string]*viewSession)
	}
	now := time.Now()
	for handle, session := range r.byHandle {
		if session.generation < b.view.Generation || !now.Before(session.expires) {
			delete(r.byHandle, handle)
		}
	}
	if len(r.byHandle) >= maxHandles {
		return nil, pluginerr.New("plugin_ui_busy", "插件界面过多，请先关闭其他界面")
	}
	handle := newTicketID()
	r.byHandle[handle] = &viewSession{principal: principal, id: b.view.ID, generation: b.view.Generation, expires: now.Add(viewTTL), inFlight: make(map[string]bool), tickets: make(map[string]confirmation)}
	return map[string]any{"handle": handle, "view": b.view, "assets": b.publisher.Entries[b.view.ContributionID]}, nil
}

func (s *Service) HandleUI(ctx context.Context, principal [32]byte, req UIRequest) (any, error) {
	if s == nil || s.runtime == nil {
		return nil, pluginerr.New(CodeRuntimeUnavailable, "插件运行环境不可用")
	}
	if req.Kind == "list" {
		return map[string]any{"views": s.listViews()}, nil
	}
	reg := &s.viewSessions
	if req.Kind == "open" {
		lease := s.runtime.Acquire()
		if lease == nil {
			return nil, expiredView()
		}
		defer lease.Release()
		b, ok := s.viewBinding(lease, req.ID)
		if !ok {
			return nil, expiredView()
		}
		s.runtime.mu.Lock()
		active := s.runtime.activeSnapshot.Generation == lease.Generation && s.runtime.activeSnapshot.ready
		s.runtime.mu.Unlock()
		if !active || !b.publisher.Trusted(s.aiHomeDir) {
			return nil, expiredView()
		}
		opened, openErr := reg.open(principal, b)
		if openErr != nil {
			return nil, openErr
		}
		s.runtime.mu.Lock()
		active = s.runtime.activeSnapshot.Generation == lease.Generation && s.runtime.activeSnapshot.ready
		s.runtime.mu.Unlock()
		if !active || !b.publisher.Trusted(s.aiHomeDir) {
			if view, ok := opened.(map[string]any); ok {
				if handle, _ := view["handle"].(string); handle != "" {
					reg.Lock()
					delete(reg.byHandle, handle)
					reg.Unlock()
				}
			}
			return nil, expiredView()
		}
		return opened, nil
	}
	reg.Lock()
	session := reg.current(req.Handle, principal)
	if session == nil {
		reg.Unlock()
		return nil, expiredView()
	}
	if req.Kind == "close" {
		delete(reg.byHandle, req.Handle)
		reg.Unlock()
		return map[string]bool{"ok": true}, nil
	}
	reg.Unlock()
	lease := s.runtime.Acquire()
	if lease == nil {
		return nil, expiredView()
	}
	defer lease.Release()
	b, ok := s.viewBinding(lease, session.id)
	if !ok {
		reg.Lock()
		delete(reg.byHandle, req.Handle)
		reg.Unlock()
		return nil, expiredView()
	}
	if req.Kind == "asset" {
		var payload any
		for _, entry := range b.publisher.Entries[b.view.ContributionID] {
			if entry.Name == req.Name && req.Offset >= 0 && req.Offset < len(entry.Content) {
				end := min(req.Offset+(128<<10), len(entry.Content))
				payload = map[string]any{"data": []byte(entry.Content[req.Offset:end])}
				break
			}
		}
		if payload == nil {
			return nil, invalidViewCall()
		}
		trusted := b.publisher.Trusted(s.aiHomeDir)
		s.runtime.mu.Lock()
		active := s.runtime.activeSnapshot.Generation == lease.Generation && s.runtime.activeSnapshot.ready
		reg.Lock()
		valid := active && trusted && reg.current(req.Handle, session.principal) == session &&
			session.generation == lease.Generation && session.id == b.view.ID
		reg.Unlock()
		s.runtime.mu.Unlock()
		if !valid {
			return nil, expiredView()
		}
		return payload, nil
	}
	if req.Kind != "call" || b.modes[req.Action] == "" || req.RequestID == "" || len(req.RequestID) > 128 || len(req.Params) == 0 || req.Params[0] != '{' {
		return nil, invalidViewCall()
	}
	return s.callView(ctx, lease, b, session, req)
}

func (r *viewSessions) begin(session *viewSession, req UIRequest, mode string) (string, string, error) {
	r.Lock()
	defer r.Unlock()
	if r.current(req.Handle, session.principal) != session {
		return "", "", expiredView()
	}
	if session.inFlight[req.RequestID] {
		return "", "", pluginerr.New("plugin_ui_busy", "该请求正在进行")
	}
	now := time.Now()
	for id, t := range session.tickets {
		if !now.Before(t.expires) {
			delete(session.tickets, id)
		}
	}
	phase, revision := "execute", ""
	if req.Ticket != "" {
		t, ok := session.tickets[req.Ticket]
		delete(session.tickets, req.Ticket)
		if !ok || mode != "confirm" || t.request != req.RequestID || t.action != req.Action || t.params != sha256.Sum256(req.Params) {
			return "", "", pluginerr.New("plugin_ui_confirmation_invalid", "确认已失效或参数已变化，请重新预览")
		}
		revision = t.revision
	} else if mode == "confirm" {
		phase = "preview"
	}
	session.inFlight[req.RequestID] = true
	session.expires = now.Add(viewTTL)
	return phase, revision, nil
}

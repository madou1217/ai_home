package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

func (s *Service) callView(ctx context.Context, lease *Lease, b viewBinding, session *viewSession, req UIRequest) (reply any, finalErr error) {
	// The limit belongs to the view, not the handle: opening another tab must
	// not multiply the number of calls an instance has to serve.
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	default:
		return nil, pluginerr.New("plugin_ui_busy", "视图请求并发已达上限")
	}
	reg := &s.viewSessions
	mode := b.modes[req.Action]
	phase, revision, err := reg.begin(session, req, mode)
	if err != nil {
		return nil, err
	}
	defer func() { reg.Lock(); delete(session.inFlight, req.RequestID); reg.Unlock() }()
	value := map[string]any{"kind": "call", "schemaVersion": 1, "action": req.Action, "params": req.Params, "phase": phase, "requestId": req.RequestID, "revision": revision}
	encoded, err := json.Marshal(value)
	if err != nil || len(encoded) > maxViewCall {
		return nil, invalidViewCall()
	}
	deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Invoke the pinned host directly. No second lookup by ID and no dispatch
	// into a replacement generation after a slow browser confirmation.
	start := time.Now()
	raw, invokeErr := invokeView(deadline, lease.Snapshot.host, lease.Generation, b.view.ContributionID, value, 10*time.Second)
	defer func() {
		s.runtime.recordInvocation(b.view.ContributionID, start, finalErr)
		if mode != "read" || finalErr != nil {
			s.Audit("plugin-ui-call", map[string]any{"pluginId": b.view.PluginID, "instanceId": b.view.InstanceID, "contributionId": b.view.ContributionID, "generation": lease.Generation, "action": req.Action, "phase": phase, "code": errorCode(finalErr)})
		}
	}()

	// Trust store reads must stay outside runtime/session locks. Success, error,
	// preview tickets and asset responses all pass the same terminal check.
	trusted := b.publisher.Trusted(s.aiHomeDir)
	s.runtime.mu.Lock()
	active := s.runtime.activeSnapshot.Generation == lease.Generation && s.runtime.activeSnapshot.ready
	reg.Lock()
	validSession := active && trusted && reg.current(req.Handle, session.principal) == session &&
		session.generation == lease.Generation && session.id == b.view.ID
	if !validSession {
		reg.Unlock()
		s.runtime.mu.Unlock()
		return nil, expiredView()
	}
	if invokeErr != nil {
		reg.Unlock()
		s.runtime.mu.Unlock()
		return nil, invokeErr
	}
	if len(raw) > maxViewCall || !json.Valid(raw) {
		reg.Unlock()
		s.runtime.mu.Unlock()
		return nil, pluginerr.New("plugin_ui_response_invalid", "插件返回的数据无效或过大")
	}
	if phase == "preview" {
		var preview struct {
			Summary  string `json:"summary"`
			Revision string `json:"revision"`
		}
		if json.Unmarshal(raw, &preview) != nil || strings.TrimSpace(preview.Summary) == "" || len(preview.Summary) > 64<<10 || preview.Revision == "" || len(preview.Revision) > 256 {
			reg.Unlock()
			s.runtime.mu.Unlock()
			return nil, pluginerr.New("plugin_ui_preview_invalid", "插件未提供有效的操作预览")
		}
		if len(session.tickets) >= 32 {
			reg.Unlock()
			s.runtime.mu.Unlock()
			return nil, pluginerr.New("plugin_ui_busy", "待确认请求过多，请稍后再试")
		}
		ticket := newTicketID()
		out, replyErr := boundedViewReply(map[string]any{"confirmation": map[string]string{"summary": preview.Summary, "ticket": ticket}})
		if replyErr != nil {
			reg.Unlock()
			s.runtime.mu.Unlock()
			return nil, replyErr
		}
		session.tickets[ticket] = confirmation{request: req.RequestID, action: req.Action, params: sha256.Sum256(req.Params), revision: preview.Revision, expires: time.Now().Add(2 * time.Minute)}
		reg.Unlock()
		s.runtime.mu.Unlock()
		return out, nil
	}
	out, replyErr := boundedViewReply(map[string]any{"value": raw})
	reg.Unlock()
	s.runtime.mu.Unlock()
	if replyErr != nil {
		return nil, replyErr
	}
	return out, nil
}

// Include JSON escaping, envelope and final newline when enforcing the wire limit.
func boundedViewReply(v any) (json.RawMessage, error) {
	encoded, err := json.Marshal(v)
	if err != nil || len(encoded)+1 > maxViewCall {
		return nil, pluginerr.New("plugin_ui_response_invalid", "插件返回的数据无效或过大")
	}
	return encoded, nil
}

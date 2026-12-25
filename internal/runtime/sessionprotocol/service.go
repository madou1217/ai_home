package sessionprotocol

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// Dependencies wires the protocol adapters into Service.
type Dependencies struct {
	AIHomeDir      string
	HostHomeDir    string
	NativeSessions LiveSessionCollector
	CodexServers   LocalCodexServerSource
	CanonicalChat  CanonicalChatPort
	AGYSessions    AGYSessionPort
}

// LiveSessionView describes a non-tmux live session exposed through a native
// protocol adapter (Canonical Chat Runtime or persistent AGY session).
type LiveSessionView struct {
	TargetKey string
	Provider  string
	Title     string
	NativeID  string
	Path      string
	TurnState string
	UpdatedAt int64
	Protocol  CapabilityView
}

// Service resolves native protocol endpoints and dispatches intervention
// messages directly over the target session's control protocol.
type Service struct {
	aiHomeDir      string
	hostHomeDir    string
	nativeSessions LiveSessionCollector
	codexServers   LocalCodexServerSource

	stateMu   sync.RWMutex
	canonical CanonicalChatPort
	agy       AGYSessionPort

	logMu      sync.Mutex
	deliveries map[string][]DeliveryRecord
	targetLRU  []string
}

// NewService constructs a Service for native session protocol communication.
func NewService(deps Dependencies) *Service {
	return &Service{
		aiHomeDir:      strings.TrimSpace(deps.AIHomeDir),
		hostHomeDir:    strings.TrimSpace(deps.HostHomeDir),
		nativeSessions: deps.NativeSessions,
		codexServers:   deps.CodexServers,
		canonical:      deps.CanonicalChat,
		agy:            deps.AGYSessions,
		deliveries:     make(map[string][]DeliveryRecord),
	}
}

// SetCanonicalChat binds the Canonical Chat Runtime service after composition.
func (s *Service) SetCanonicalChat(port CanonicalChatPort) {
	if s == nil {
		return
	}
	s.stateMu.Lock()
	s.canonical = port
	s.stateMu.Unlock()
}

// SetAGYSessions binds the persistent AGY session manager after composition.
func (s *Service) SetAGYSessions(port AGYSessionPort) {
	if s == nil {
		return
	}
	s.stateMu.Lock()
	s.agy = port
	s.stateMu.Unlock()
}

// SetNativeSessions binds the live tmux session collector after composition.
func (s *Service) SetNativeSessions(collector LiveSessionCollector) {
	if s == nil {
		return
	}
	s.stateMu.Lock()
	s.nativeSessions = collector
	s.stateMu.Unlock()
}

func (s *Service) getCanonical() CanonicalChatPort {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.canonical
}

func (s *Service) getAGY() AGYSessionPort {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.agy
}

func (s *Service) getNativeSessions() LiveSessionCollector {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.nativeSessions
}

// AnnotateLiveRows resolves native protocol capabilities for a batch of live
// tmux rows in parallel within a bounded budget.
func (s *Service) AnnotateLiveRows(ctx context.Context, rows []persistent.SessionRow) map[string]*CapabilityView {
	out := make(map[string]*CapabilityView)
	if s == nil || len(rows) == 0 {
		return out
	}
	probeCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()

	var (
		hasClaude bool
		hasCodex  bool
	)
	for _, row := range rows {
		switch strings.ToLower(strings.TrimSpace(row.Provider)) {
		case "claude":
			hasClaude = true
		case "codex":
			hasCodex = true
		}
	}
	if !hasClaude && !hasCodex {
		return out
	}

	var (
		claudeRecords []claudeSessionRecord
		codexRecords  []LocalCodexServerInfo
		children      map[int][]int
		wg            sync.WaitGroup
	)
	if hasClaude {
		wg.Add(1)
		go func() {
			defer wg.Done()
			claudeRecords = listClaudeUDSEndpoints(s.aiHomeDir, s.hostHomeDir)
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			children = buildProcessChildren(probeCtx)
		}()
	}
	if hasCodex && s.codexServers != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codexRecords = s.codexServers(s.aiHomeDir)
		}()
	}
	wg.Wait()

	var mu sync.Mutex
	var matchWG sync.WaitGroup
	for _, row := range rows {
		key := persistent.NativeSessionKey(row)
		if key == "" {
			continue
		}
		prov := strings.ToLower(strings.TrimSpace(row.Provider))
		if prov != "claude" && prov != "codex" {
			continue
		}
		matchWG.Add(1)
		go func(r persistent.SessionRow, k, p string) {
			defer matchWG.Done()
			var (
				ep *Endpoint
				ok bool
			)
			if p == "claude" {
				ep, ok = matchClaudeRow(probeCtx, r, claudeRecords, descendantsOf(children, r.PanePID))
			} else {
				ep, ok = matchCodexRow(probeCtx, r, codexRecords)
			}
			if !ok || ep == nil {
				return
			}
			capCopy := ep.CapabilityView
			mu.Lock()
			out[k] = &capCopy
			mu.Unlock()
		}(row, key, prov)
	}
	matchWG.Wait()
	return out
}

// ListExtraLiveSessions returns live AGY and active Canonical Chat sessions
// that expose native protocol endpoints without an underlying tmux window.
func (s *Service) ListExtraLiveSessions(ctx context.Context) []LiveSessionView {
	if s == nil {
		return nil
	}
	var out []LiveSessionView
	for _, view := range s.listLiveAGY() {
		ep := agyEndpointFromView(view)
		title := firstNonEmpty(view.Title, view.Goal, view.ID)
		out = append(out, LiveSessionView{
			TargetKey: ep.TargetKey,
			Provider:  "agy",
			Title:     title,
			NativeID:  firstNonEmpty(view.ConversationID, view.ID),
			Path:      view.RemoteRoot,
			TurnState: ep.State,
			UpdatedAt: view.UpdatedAt,
			Protocol:  ep.CapabilityView,
		})
	}
	for _, sess := range s.listLiveCanonical(ctx) {
		snap, err := s.getCanonical().GetSnapshot(ctx, sess.SessionID)
		if err != nil || snap == nil {
			continue
		}
		ep := canonicalEndpointFromSnapshot(sess.SessionID, snap)
		nativeID := asString(sess.RuntimeBinding["nativeSessionId"])
		out = append(out, LiveSessionView{
			TargetKey: ep.TargetKey,
			Provider:  firstNonEmpty(sess.Provider, "canonical"),
			Title:     firstNonEmpty(asString(sess.RuntimeBinding["title"]), sess.SessionID),
			NativeID:  firstNonEmpty(nativeID, sess.SessionID),
			Path:      sess.ProjectPath,
			TurnState: ep.State,
			UpdatedAt: sess.UpdatedAt,
			Protocol:  ep.CapabilityView,
		})
	}
	return out
}

// ResolveTarget performs a fresh probe for the given targetKey. It returns
// ErrSessionNotFound if the target does not exist, or ErrProtocolUnsupported
// if a live tmux window has no verified native protocol endpoint.
func (s *Service) ResolveTarget(ctx context.Context, targetKey string) (*Endpoint, error) {
	if s == nil {
		return nil, ErrProtocolUnsupported
	}
	key := strings.TrimSpace(targetKey)
	if id, ok := strings.CutPrefix(key, canonicalPrefix); ok && id != "" {
		return s.resolveCanonical(ctx, id)
	}
	if id, ok := strings.CutPrefix(key, agyPrefix); ok && id != "" {
		return s.resolveAGY(id)
	}
	if !nativeKeyPattern.MatchString(key) {
		return nil, fmt.Errorf("%w: invalid target key", ErrInvalidRequest)
	}
	nativeSessions := s.getNativeSessions()
	if nativeSessions == nil {
		return nil, fmt.Errorf("%w: native session collector unavailable", ErrProtocolUnsupported)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rows, err := nativeSessions.CollectLiveSessions(probeCtx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProtocolFailed, err)
	}
	for _, row := range rows {
		if row.Pane == nil || persistent.NativeSessionKey(row) != key {
			continue
		}
		if _, _, ok := row.Pane.Size(probeCtx); !ok {
			return nil, ErrSessionNotFound
		}
		switch strings.ToLower(strings.TrimSpace(row.Provider)) {
		case "claude":
			records := listClaudeUDSEndpoints(s.aiHomeDir, s.hostHomeDir)
			children := buildProcessChildren(probeCtx)
			if ep, ok := matchClaudeRow(probeCtx, row, records, descendantsOf(children, row.PanePID)); ok {
				return ep, nil
			}
		case "codex":
			if s.codexServers != nil {
				records := s.codexServers(s.aiHomeDir)
				if ep, ok := matchCodexRow(probeCtx, row, records); ok {
					return ep, nil
				}
			}
		}
		return nil, fmt.Errorf("%w: 该窗口没有可用的原生协议端点", ErrProtocolUnsupported)
	}
	return nil, ErrSessionNotFound
}

// Deliveries returns the bounded in-memory delivery receipts recorded for targetKey.
func (s *Service) Deliveries(targetKey string) []DeliveryRecord {
	if s == nil {
		return []DeliveryRecord{}
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	rows := s.deliveries[strings.TrimSpace(targetKey)]
	out := make([]DeliveryRecord, len(rows))
	copy(out, rows)
	return out
}

// Send verifies the target's live native protocol endpoint and delivers req
// directly over that protocol, returning the protocol-level receipt.
func (s *Service) Send(ctx context.Context, req SendRequest) (SendReceipt, DeliveryRecord, error) {
	key := strings.TrimSpace(req.TargetKey)
	if key == "" || !utf8.ValidString(req.Body) || strings.TrimSpace(req.Body) == "" || len(req.Body) > maxBodyBytes || !safeRequestIDPattern.MatchString(req.RequestID) {
		return SendReceipt{}, DeliveryRecord{}, ErrInvalidRequest
	}
	from := strings.TrimSpace(req.From)
	if from == "" {
		from = "webui"
	}
	req.TargetKey = key
	req.From = from

	if existing, found := s.lookupIdempotent(key, req.RequestID); found {
		if existing.Body != req.Body {
			return SendReceipt{}, DeliveryRecord{}, ErrRequestConflict
		}
		receipt := SendReceipt{
			OK:                true,
			Protocol:          existing.Protocol,
			ReceiptStatus:     existing.ReceiptStatus,
			ProtocolMessageID: existing.ProtocolMessageID,
			TargetSessionID:   existing.TargetSessionID,
			TurnID:            existing.TurnID,
			SentAt:            existing.SentAt,
			Detail:            existing.Detail,
		}
		return receipt, existing, nil
	}

	ep, err := s.ResolveTarget(ctx, key)
	if err != nil {
		return SendReceipt{}, DeliveryRecord{}, err
	}

	var receipt SendReceipt
	switch ep.Protocol {
	case ProtocolClaudeUDS:
		receipt, err = sendClaudeUDS(ctx, *ep, req)
	case ProtocolCodexAppServer:
		receipt, err = sendCodexAppServer(ctx, *ep, req)
	case ProtocolCanonicalChat:
		receipt, err = s.sendCanonical(ctx, *ep, req)
	case ProtocolAGYSession:
		receipt, err = s.sendAGY(ctx, *ep, req)
	default:
		err = ErrProtocolUnsupported
	}
	if err != nil {
		return SendReceipt{}, DeliveryRecord{}, err
	}
	record := DeliveryRecord{
		ID:                newDeliveryID(),
		RequestID:         req.RequestID,
		From:              from,
		Body:              req.Body,
		Protocol:          receipt.Protocol,
		ReceiptStatus:     receipt.ReceiptStatus,
		ProtocolMessageID: receipt.ProtocolMessageID,
		TargetSessionID:   receipt.TargetSessionID,
		TurnID:            receipt.TurnID,
		SentAt:            receipt.SentAt,
		Detail:            receipt.Detail,
	}
	s.appendDelivery(key, record)
	return receipt, record, nil
}

// RefreshDeliveries advances in-memory Claude UDS delivery statuses (for
// example unconfirmed -> held -> steered -> accepted) by inspecting the live
// session JSONL tail.
func (s *Service) RefreshDeliveries(targetKey string, ep Endpoint) {
	if s == nil || ep.Protocol != ProtocolClaudeUDS {
		return
	}
	key := strings.TrimSpace(targetKey)
	if key == "" {
		return
	}
	s.logMu.Lock()
	var pendingIDs []string
	for _, rec := range s.deliveries[key] {
		if rec.Protocol != ProtocolClaudeUDS || rec.ProtocolMessageID == "" {
			continue
		}
		if rec.ReceiptStatus == ReceiptUnconfirmed || rec.ReceiptStatus == ReceiptHeld {
			pendingIDs = append(pendingIDs, rec.ProtocolMessageID)
		}
	}
	s.logMu.Unlock()
	if len(pendingIDs) == 0 {
		return
	}
	updates := inspectClaudeDeliveries(ep, pendingIDs)
	if len(updates) == 0 {
		return
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	list := s.deliveries[key]
	for i := range list {
		next, ok := updates[list[i].ProtocolMessageID]
		if !ok {
			continue
		}
		if claudeReceiptRank(next) > claudeReceiptRank(list[i].ReceiptStatus) {
			list[i].ReceiptStatus = next
			list[i].Detail = claudeStatusDetail(next)
		}
	}
}

func (s *Service) lookupIdempotent(targetKey, requestID string) (DeliveryRecord, bool) {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	for _, rec := range s.deliveries[targetKey] {
		if rec.RequestID == requestID {
			return rec, true
		}
	}
	return DeliveryRecord{}, false
}

func (s *Service) appendDelivery(targetKey string, record DeliveryRecord) {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	list := append([]DeliveryRecord{record}, s.deliveries[targetKey]...)
	if len(list) > maxPerTargetLog {
		list = list[:maxPerTargetLog]
	}
	s.deliveries[targetKey] = list
	// Maintain simple LRU bound on tracked targets.
	idx := -1
	for i, k := range s.targetLRU {
		if k == targetKey {
			idx = i
			break
		}
	}
	if idx >= 0 {
		s.targetLRU = append(s.targetLRU[:idx], s.targetLRU[idx+1:]...)
	}
	s.targetLRU = append(s.targetLRU, targetKey)
	for len(s.targetLRU) > maxTrackedTarget {
		evict := s.targetLRU[0]
		s.targetLRU = s.targetLRU[1:]
		delete(s.deliveries, evict)
	}
}

func newDeliveryID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return "dlv-" + hex.EncodeToString(raw[:])
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func asString(value any) string {
	if s, ok := value.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

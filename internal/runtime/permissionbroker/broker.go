package permissionbroker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultApprovalTTL     = 10 * time.Minute
	defaultMaxPendingQueue = 64
	maxMemoryAuditEntries  = 1024
)

// ApprovalHandler allows interactive channels (CLI TTY prompt or UI callback)
// to resolve pending approvals directly when attached to a Broker.
type ApprovalHandler interface {
	RequestApproval(ctx context.Context, pending Grant) (DecideRequest, error)
}

// ApprovalHandlerFunc adapts a function to ApprovalHandler.
type ApprovalHandlerFunc func(ctx context.Context, pending Grant) (DecideRequest, error)

func (f ApprovalHandlerFunc) RequestApproval(ctx context.Context, pending Grant) (DecideRequest, error) {
	return f(ctx, pending)
}

// DecideRequest carries an explicit approval or denial resolution from any
// channel (CLI TTY, HTTP API, or headless policy).
type DecideRequest struct {
	Approve bool            `json:"approve"`
	Scope   GrantScope      `json:"scope,omitempty"`
	Channel ApprovalChannel `json:"channel,omitempty"`
	Actor   string          `json:"actor,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	TTL     time.Duration   `json:"ttl,omitempty"`
}

// EvaluationResult returns both the deterministic Decision and any associated
// grant/pending approval metadata.
type EvaluationResult struct {
	Decision   Decision `json:"decision"`
	GrantID    string   `json:"grantId,omitempty"`
	ApprovalID string   `json:"approvalId,omitempty"`
	Grant      *Grant   `json:"grant,omitempty"`
}

// BrokerConfig configures a permission Broker instance.
type BrokerConfig struct {
	Policy             Policy
	Store              *Store
	Channel            ApprovalChannel
	ApprovalTTL        time.Duration
	MaxPending         int
	HeadlessDefault    Effect
	InteractiveHandler ApprovalHandler
	Now                func() time.Time
}

// Broker coordinates declarative Policy evaluation, durable or in-memory grant
// resolution, revocation, pending multi-channel approval queues, and immutable
// audit logging.
type Broker struct {
	mu          sync.Mutex
	policy      Policy
	store       *Store
	channel     ApprovalChannel
	approvalTTL time.Duration
	maxPending  int
	headlessDef Effect
	interactive ApprovalHandler
	now         func() time.Time

	memGrants map[string]*Grant
	memAudit  []AuditEntry
	auditSeq  int64
	waiters   map[string][]chan Grant
}

// NewBroker constructs a Broker. When cfg.Store is nil, the broker operates in
// memory while preserving identical policy, queue, revocation, and audit
// semantics.
func NewBroker(cfg BrokerConfig) *Broker {
	ttl := cfg.ApprovalTTL
	if ttl <= 0 {
		ttl = defaultApprovalTTL
	}
	maxPending := cfg.MaxPending
	if maxPending <= 0 {
		maxPending = defaultMaxPendingQueue
	}
	channel := cfg.Channel
	if channel == "" {
		channel = ChannelHTTPAPI
	}
	headlessDef := cfg.HeadlessDefault
	if headlessDef == "" {
		headlessDef = EffectDeny
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Broker{
		policy:      cfg.Policy,
		store:       cfg.Store,
		channel:     channel,
		approvalTTL: ttl,
		maxPending:  maxPending,
		headlessDef: headlessDef,
		interactive: cfg.InteractiveHandler,
		now:         nowFn,
		memGrants:   make(map[string]*Grant),
		waiters:     make(map[string][]chan Grant),
	}
}

func (b *Broker) Policy() Policy {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.policy
}

func (b *Broker) SetPolicy(policy Policy) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.policy = policy
}

// Evaluate checks Policy first, then active durable grants, then explicit
// approvalID if provided, and finally dispatches to the configured approval
// channel (interactive handler, headless fail-closed policy, or pending queue).
func (b *Broker) Evaluate(ctx context.Context, req Request, approvalID string) (EvaluationResult, error) {
	fingerprint := SanitizeFingerprint(req)
	summary := requestSummary(req)

	b.mu.Lock()
	policy := b.policy
	channel := b.channel
	interactive := b.interactive
	headlessDef := b.headlessDef
	now := b.now()
	b.mu.Unlock()

	decision := policy.Evaluate(req)
	if decision.Effect == EffectDeny {
		_ = b.recordAudit(ctx, req, fingerprint, decision.Effect, decision.Reason, "", channel, summary)
		return EvaluationResult{Decision: decision}, nil
	}
	if decision.Effect == EffectAllow {
		_ = b.recordAudit(ctx, req, fingerprint, decision.Effect, decision.Reason, "", channel, summary)
		return EvaluationResult{Decision: decision}, nil
	}

	// Explicit approval ID verification / one-time consumption.
	if id := strings.TrimSpace(approvalID); id != "" {
		grant, err := b.consumeApprovalID(ctx, id, fingerprint, now)
		if err != nil {
			effect := EffectDeny
			reason := ReasonInvalidRequest
			switch {
			case errors.Is(err, ErrGrantPending):
				effect = EffectRequireApproval
				reason = ReasonCommandRequiresApproval
			case errors.Is(err, ErrGrantRevoked):
				reason = ReasonGrantRevoked
			}
			_ = b.recordAudit(ctx, req, fingerprint, effect, reason, id, channel, summary)
			return EvaluationResult{
				Decision:   Decision{Effect: effect, Reason: reason, Message: err.Error()},
				ApprovalID: id,
			}, err
		}
		matched := Decision{
			Effect:  EffectAllow,
			Reason:  ReasonGrantMatched,
			Rule:    string(grant.Scope),
			Message: fmt.Sprintf("authorized by grant %s (%s)", grant.ID, grant.Scope),
		}
		_ = b.recordAudit(ctx, req, fingerprint, EffectAllow, ReasonGrantMatched, grant.ID, grant.Channel, summary)
		return EvaluationResult{Decision: matched, GrantID: grant.ID, Grant: &grant}, nil
	}

	// Check reusable session-scoped or policy-rule grants.
	if active, found, err := b.findActiveGrant(ctx, req.WorkspaceID, req.SessionID, req.Kind, fingerprint, now); err == nil && found {
		matched := Decision{
			Effect:  EffectAllow,
			Reason:  ReasonGrantMatched,
			Rule:    string(active.Scope),
			Message: fmt.Sprintf("authorized by active %s grant %s", active.Scope, active.ID),
		}
		_ = b.recordAudit(ctx, req, fingerprint, EffectAllow, ReasonGrantMatched, active.ID, active.Channel, summary)
		return EvaluationResult{Decision: matched, GrantID: active.ID, Grant: &active}, nil
	}

	// Headless channel with no interactive handler fails closed unless explicitly configured.
	if channel == ChannelHeadlessPolicy && interactive == nil {
		effect := headlessDef
		reason := ReasonHeadlessDenied
		msg := "headless policy denied unapproved operation"
		if effect == EffectAllow {
			reason = ReasonDefaultAllow
			msg = "headless policy allowed operation"
		}
		_ = b.recordAudit(ctx, req, fingerprint, effect, reason, "", channel, summary)
		return EvaluationResult{Decision: Decision{Effect: effect, Reason: reason, Message: msg}}, nil
	}

	// Enqueue pending approval grant.
	pending, err := b.enqueuePending(ctx, req, fingerprint, summary, channel, now)
	if err != nil {
		_ = b.recordAudit(ctx, req, fingerprint, EffectDeny, ReasonCommandRequiresApproval, "", channel, summary)
		return EvaluationResult{Decision: Decision{Effect: EffectRequireApproval, Reason: ReasonCommandRequiresApproval, Message: err.Error()}}, err
	}

	// Synchronous interactive channel (e.g. CLI TTY prompt) resolves immediately.
	if interactive != nil {
		resolution, promptErr := interactive.RequestApproval(ctx, pending)
		if promptErr != nil {
			_ = b.Revoke(ctx, pending.ID, "interactive prompt canceled")
			_ = b.recordAudit(ctx, req, fingerprint, EffectDeny, ReasonGrantRevoked, pending.ID, channel, summary)
			return EvaluationResult{Decision: Decision{Effect: EffectDeny, Reason: ReasonGrantRevoked, Message: promptErr.Error()}, ApprovalID: pending.ID}, promptErr
		}
		if resolution.Channel == "" {
			resolution.Channel = channel
		}
		decided, decideErr := b.Decide(ctx, pending.ID, resolution)
		if decideErr != nil {
			return EvaluationResult{Decision: Decision{Effect: EffectDeny, Reason: ReasonInvalidRequest, Message: decideErr.Error()}, ApprovalID: pending.ID}, decideErr
		}
		if !resolution.Approve {
			return EvaluationResult{
				Decision:   Decision{Effect: EffectDeny, Reason: ReasonCommandDenied, Message: "denied via " + string(decided.Channel)},
				ApprovalID: decided.ID,
				Grant:      &decided,
			}, nil
		}
		consumed, consumeErr := b.consumeApprovalID(ctx, decided.ID, fingerprint, b.now())
		if consumeErr != nil {
			return EvaluationResult{Decision: Decision{Effect: EffectDeny, Reason: ReasonInvalidRequest, Message: consumeErr.Error()}, ApprovalID: decided.ID}, consumeErr
		}
		return EvaluationResult{
			Decision: Decision{Effect: EffectAllow, Reason: ReasonGrantMatched, Rule: string(consumed.Scope), Message: "approved via " + string(consumed.Channel)},
			GrantID:  consumed.ID,
			Grant:    &consumed,
		}, nil
	}

	_ = b.recordAudit(ctx, req, fingerprint, EffectRequireApproval, decision.Reason, pending.ID, channel, summary)
	return EvaluationResult{
		Decision:   decision,
		ApprovalID: pending.ID,
		Grant:      &pending,
	}, nil
}

// EnqueuePending directly inserts a pending grant (used by compatibility layers
// such as approvalManager when policy has already been checked).
func (b *Broker) EnqueuePending(ctx context.Context, req Request) (Grant, error) {
	b.mu.Lock()
	channel := b.channel
	now := b.now()
	b.mu.Unlock()
	return b.enqueuePending(ctx, req, SanitizeFingerprint(req), requestSummary(req), channel, now)
}

// ConsumeApprovalID validates and consumes an explicit approval ID for req.
func (b *Broker) ConsumeApprovalID(ctx context.Context, req Request, approvalID string) (Grant, error) {
	b.mu.Lock()
	now := b.now()
	channel := b.channel
	b.mu.Unlock()
	fp := SanitizeFingerprint(req)
	g, err := b.consumeApprovalID(ctx, approvalID, fp, now)
	if err == nil {
		_ = b.recordAudit(ctx, req, fp, EffectAllow, ReasonGrantMatched, g.ID, g.Channel, requestSummary(req))
	} else {
		_ = b.recordAudit(ctx, req, fp, EffectDeny, ReasonInvalidRequest, approvalID, channel, requestSummary(req))
	}
	return g, err
}

// FindActiveGrant checks whether an approved reusable session or policy-rule
// grant already authorizes req.
func (b *Broker) FindActiveGrant(ctx context.Context, req Request) (Grant, bool, error) {
	b.mu.Lock()
	now := b.now()
	b.mu.Unlock()
	return b.findActiveGrant(ctx, req.WorkspaceID, req.SessionID, req.Kind, SanitizeFingerprint(req), now)
}

// RecordAudit writes an immutable audit entry for an external decision path.
func (b *Broker) RecordAudit(ctx context.Context, req Request, effect Effect, reason ReasonCode, grantID string) error {
	b.mu.Lock()
	channel := b.channel
	b.mu.Unlock()
	return b.recordAudit(ctx, req, SanitizeFingerprint(req), effect, reason, grantID, channel, requestSummary(req))
}

// Decide approves or denies a pending approval ID, persists the grant, appends
// an immutable audit log entry, and notifies any waiting callers.
func (b *Broker) Decide(ctx context.Context, id string, req DecideRequest) (Grant, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Grant{}, ErrGrantNotFound
	}
	scope := req.Scope
	if scope == "" {
		scope = ScopeOneTime
	}
	b.mu.Lock()
	now := b.now()
	channel := req.Channel
	if channel == "" {
		channel = b.channel
	}
	var expiresAtMS int64
	if req.Approve {
		switch scope {
		case ScopeOneTime:
			if req.TTL > 0 {
				expiresAtMS = now.Add(req.TTL).UnixMilli()
			} else {
				expiresAtMS = now.Add(b.approvalTTL).UnixMilli()
			}
		case ScopeSession:
			if req.TTL > 0 {
				expiresAtMS = now.Add(req.TTL).UnixMilli()
			}
		case ScopePolicyRule:
			if req.TTL > 0 {
				expiresAtMS = now.Add(req.TTL).UnixMilli()
			}
		default:
			b.mu.Unlock()
			return Grant{}, fmt.Errorf("invalid grant scope %q", scope)
		}
	}
	store := b.store
	b.mu.Unlock()

	var decided Grant
	var err error
	if store != nil {
		decided, err = store.DecidePendingGrant(ctx, id, req.Approve, scope, channel, req.Actor, req.Reason, expiresAtMS, now.UnixMilli())
	} else {
		decided, err = b.decideMemGrant(id, req.Approve, scope, channel, req.Actor, req.Reason, expiresAtMS, now.UnixMilli())
	}
	if err != nil {
		return Grant{}, err
	}

	effect := EffectDeny
	reason := ReasonCommandDenied
	if req.Approve {
		effect = EffectAllow
		reason = ReasonGrantMatched
	}
	_ = b.recordAudit(ctx, Request{
		WorkspaceID: decided.WorkspaceID,
		SessionID:   decided.SessionID,
		Actor:       decided.Actor,
		Kind:        decided.Kind,
	}, decided.Fingerprint, effect, reason, decided.ID, decided.Channel, decided.CommandSummary)

	b.notifyWaiters(decided)
	return decided, nil
}

// WaitForDecision blocks until the pending approval ID is decided/revoked or
// ctx expires.
func (b *Broker) WaitForDecision(ctx context.Context, id string) (Grant, error) {
	b.mu.Lock()
	ch := make(chan Grant, 1)
	b.waiters[id] = append(b.waiters[id], ch)
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		list := b.waiters[id]
		for i, item := range list {
			if item == ch {
				b.waiters[id] = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(b.waiters[id]) == 0 {
			delete(b.waiters, id)
		}
		b.mu.Unlock()
	}()

	if existing, found, err := b.GetGrant(ctx, id); err != nil {
		return Grant{}, err
	} else if found && existing.State != StatePending {
		return existing, nil
	}

	select {
	case <-ctx.Done():
		return Grant{}, ctx.Err()
	case g := <-ch:
		return g, nil
	}
}

func (b *Broker) Revoke(ctx context.Context, id, reason string) error {
	b.mu.Lock()
	now := b.now()
	store := b.store
	channel := b.channel
	b.mu.Unlock()

	var grant Grant
	if store != nil {
		g, found, err := store.GetGrant(ctx, id)
		if err != nil {
			return err
		}
		if !found {
			return ErrGrantNotFound
		}
		grant = g
		if err := store.RevokeGrant(ctx, id, reason, now); err != nil {
			return err
		}
		grant.State = StateRevoked
		grant.RevokedAtMS = now.UnixMilli()
		grant.RevokeReason = RedactSummary(reason)
	} else {
		b.mu.Lock()
		g, ok := b.memGrants[id]
		if !ok {
			b.mu.Unlock()
			return ErrGrantNotFound
		}
		if g.State == StatePending || g.State == StateApproved {
			g.State = StateRevoked
			g.RevokedAtMS = now.UnixMilli()
			g.RevokeReason = RedactSummary(reason)
		}
		grant = *g
		b.mu.Unlock()
	}

	_ = b.recordAudit(ctx, Request{
		WorkspaceID: grant.WorkspaceID,
		SessionID:   grant.SessionID,
		Kind:        grant.Kind,
	}, grant.Fingerprint, EffectDeny, ReasonGrantRevoked, grant.ID, channel, "revoked: "+reason)
	b.notifyWaiters(grant)
	return nil
}

func (b *Broker) RevokeSession(ctx context.Context, workspaceID, sessionID, reason string) (int64, error) {
	b.mu.Lock()
	now := b.now()
	store := b.store
	b.mu.Unlock()

	if store != nil {
		return store.RevokeSessionGrants(ctx, workspaceID, sessionID, reason, now)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var count int64
	for _, g := range b.memGrants {
		if g.WorkspaceID == workspaceID && g.SessionID == sessionID && g.Scope == ScopeSession &&
			(g.State == StatePending || g.State == StateApproved) {
			g.State = StateRevoked
			g.RevokedAtMS = now.UnixMilli()
			g.RevokeReason = RedactSummary(reason)
			count++
		}
	}
	return count, nil
}

func (b *Broker) GetGrant(ctx context.Context, id string) (Grant, bool, error) {
	b.mu.Lock()
	store := b.store
	now := b.now()
	b.mu.Unlock()
	if store != nil {
		_ = store.PruneExpiredPending(ctx, now)
		return store.GetGrant(ctx, id)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneMemLocked(now)
	g, ok := b.memGrants[id]
	if !ok {
		return Grant{}, false, nil
	}
	return *g, true, nil
}

func (b *Broker) ListGrants(ctx context.Context, filter GrantFilter) ([]Grant, error) {
	b.mu.Lock()
	store := b.store
	now := b.now()
	b.mu.Unlock()
	if store != nil {
		_ = store.PruneExpiredPending(ctx, now)
		return store.ListGrants(ctx, filter)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneMemLocked(now)
	stateSet := make(map[GrantState]bool, len(filter.States))
	for _, st := range filter.States {
		stateSet[st] = true
	}
	out := make([]Grant, 0, len(b.memGrants))
	for _, g := range b.memGrants {
		if filter.WorkspaceID != "" && g.WorkspaceID != filter.WorkspaceID {
			continue
		}
		if filter.SessionID != "" && g.SessionID != filter.SessionID {
			continue
		}
		if len(stateSet) > 0 && !stateSet[g.State] {
			continue
		}
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAtMS < out[j].CreatedAtMS })
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (b *Broker) ListPending(ctx context.Context, workspaceID string) ([]Grant, error) {
	return b.ListGrants(ctx, GrantFilter{
		WorkspaceID: workspaceID,
		States:      []GrantState{StatePending},
	})
}

func (b *Broker) ListAudit(ctx context.Context, filter AuditFilter) ([]AuditEntry, error) {
	b.mu.Lock()
	store := b.store
	b.mu.Unlock()
	if store != nil {
		return store.ListAudit(ctx, filter)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	limit := filter.Limit
	if limit <= 0 || limit > maxMemoryAuditEntries {
		limit = 200
	}
	out := make([]AuditEntry, 0, min(limit, len(b.memAudit)))
	for i := len(b.memAudit) - 1; i >= 0 && len(out) < limit; i-- {
		e := b.memAudit[i]
		if filter.WorkspaceID != "" && e.WorkspaceID != filter.WorkspaceID {
			continue
		}
		if filter.SessionID != "" && e.SessionID != filter.SessionID {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

func (b *Broker) enqueuePending(ctx context.Context, req Request, fingerprint, summary string, channel ApprovalChannel, now time.Time) (Grant, error) {
	b.mu.Lock()
	store := b.store
	maxPending := b.maxPending
	ttl := b.approvalTTL
	b.mu.Unlock()

	pending, err := b.ListGrants(ctx, GrantFilter{
		WorkspaceID: req.WorkspaceID,
		States:      []GrantState{StatePending},
		Limit:       maxPending + 1,
	})
	if err != nil {
		return Grant{}, err
	}
	if len(pending) >= maxPending {
		return Grant{}, errors.New("too many pending approvals; ask the user to review AIH approvals first")
	}
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		cwd = "."
	}
	g := Grant{
		ID:             newBrokerGrantID(),
		Scope:          ScopeOneTime,
		WorkspaceID:    req.WorkspaceID,
		SessionID:      req.SessionID,
		Kind:           req.Kind,
		Fingerprint:    fingerprint,
		Effect:         EffectRequireApproval,
		Channel:        channel,
		Actor:          req.Actor,
		State:          StatePending,
		CommandSummary: RedactSummary(summary),
		Cwd:            cwd,
		CreatedAtMS:    now.UnixMilli(),
		ExpiresAtMS:    now.Add(ttl).UnixMilli(),
	}
	if store != nil {
		if err := store.CreateGrant(ctx, g); err != nil {
			return Grant{}, err
		}
		return g, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	copyGrant := g
	b.memGrants[g.ID] = &copyGrant
	return g, nil
}

func (b *Broker) consumeApprovalID(ctx context.Context, id, fingerprint string, now time.Time) (Grant, error) {
	b.mu.Lock()
	store := b.store
	b.mu.Unlock()
	if store != nil {
		return store.ConsumeGrant(ctx, id, fingerprint, now)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneMemLocked(now)
	g, ok := b.memGrants[id]
	if !ok {
		return Grant{}, ErrGrantNotFound
	}
	if g.Fingerprint != fingerprint {
		return Grant{}, ErrGrantMismatch
	}
	switch g.State {
	case StateApproved:
		if g.ExpiresAtMS > 0 && now.UnixMilli() > g.ExpiresAtMS {
			g.State = StateExpired
			return Grant{}, ErrGrantExpired
		}
		if g.Scope == ScopeOneTime {
			g.State = StateUsed
		}
		return *g, nil
	case StateDenied:
		return *g, ErrGrantDenied
	case StateRevoked:
		return *g, ErrGrantRevoked
	case StateUsed:
		return *g, ErrGrantAlreadyUsed
	case StateExpired:
		return *g, ErrGrantExpired
	default:
		return *g, ErrGrantPending
	}
}

func (b *Broker) findActiveGrant(ctx context.Context, workspaceID, sessionID string, kind RequestKind, fingerprint string, now time.Time) (Grant, bool, error) {
	b.mu.Lock()
	store := b.store
	b.mu.Unlock()
	if store != nil {
		return store.FindActiveGrant(ctx, workspaceID, sessionID, kind, fingerprint, now)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneMemLocked(now)
	nowMS := now.UnixMilli()
	var best *Grant
	for _, g := range b.memGrants {
		if g.WorkspaceID != workspaceID || g.Kind != kind || g.Fingerprint != fingerprint || g.State != StateApproved {
			continue
		}
		if g.Scope != ScopeSession && g.Scope != ScopePolicyRule {
			continue
		}
		if g.Scope == ScopeSession && (g.SessionID == "" || g.SessionID != sessionID) {
			continue
		}
		if g.ExpiresAtMS > 0 && nowMS > g.ExpiresAtMS {
			g.State = StateExpired
			continue
		}
		if best == nil || g.DecidedAtMS > best.DecidedAtMS {
			best = g
		}
	}
	if best == nil {
		return Grant{}, false, nil
	}
	return *best, true, nil
}

func (b *Broker) decideMemGrant(id string, approve bool, scope GrantScope, channel ApprovalChannel, actor, reason string, expiresAtMS, decidedAtMS int64) (Grant, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneMemLocked(time.UnixMilli(decidedAtMS))
	g, ok := b.memGrants[id]
	if !ok {
		return Grant{}, ErrGrantNotFound
	}
	if g.State == StateExpired {
		return Grant{}, ErrGrantExpired
	}
	if g.State == StateRevoked {
		return Grant{}, ErrGrantRevoked
	}
	if g.State != StatePending {
		return Grant{}, ErrGrantAlreadyUsed
	}
	if approve && scope == ScopeSession && strings.TrimSpace(g.SessionID) == "" {
		return Grant{}, errors.New("session-scoped grant requires a non-empty sessionID")
	}
	g.Scope = scope
	g.Channel = channel
	if actor != "" {
		g.Actor = actor
	}
	if reason != "" {
		g.Reason = RedactSummary(reason)
	}
	if approve {
		// Explicit approval replaces the pending expiration (0 clears expiry for
		// session/policy-rule grants unless an explicit TTL was requested).
		g.ExpiresAtMS = expiresAtMS
	} else if expiresAtMS > 0 {
		g.ExpiresAtMS = expiresAtMS
	}
	g.DecidedAtMS = decidedAtMS
	if approve {
		g.Effect = EffectAllow
		g.State = StateApproved
	} else {
		g.Effect = EffectDeny
		g.State = StateDenied
	}
	return *g, nil
}

func (b *Broker) pruneMemLocked(now time.Time) {
	nowMS := now.UnixMilli()
	for _, g := range b.memGrants {
		if g.State == StatePending && g.ExpiresAtMS > 0 && nowMS > g.ExpiresAtMS {
			g.State = StateExpired
		}
	}
}

func (b *Broker) recordAudit(ctx context.Context, req Request, fingerprint string, effect Effect, reason ReasonCode, grantID string, channel ApprovalChannel, summary string) error {
	entry := AuditEntry{
		EventID:     newAuditEventID(),
		TimestampMS: b.now().UnixMilli(),
		WorkspaceID: req.WorkspaceID,
		SessionID:   req.SessionID,
		Actor:       req.Actor,
		Kind:        req.Kind,
		Fingerprint: fingerprint,
		Effect:      effect,
		ReasonCode:  reason,
		GrantID:     grantID,
		Channel:     channel,
		Summary:     RedactSummary(summary),
	}
	b.mu.Lock()
	store := b.store
	b.mu.Unlock()
	if store != nil {
		return store.AppendAudit(ctx, entry)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.auditSeq++
	entry.Seq = b.auditSeq
	b.memAudit = append(b.memAudit, entry)
	if len(b.memAudit) > maxMemoryAuditEntries {
		b.memAudit = b.memAudit[len(b.memAudit)-maxMemoryAuditEntries:]
	}
	return nil
}

func (b *Broker) notifyWaiters(g Grant) {
	b.mu.Lock()
	list := append([]chan Grant(nil), b.waiters[g.ID]...)
	b.mu.Unlock()
	for _, ch := range list {
		select {
		case ch <- g:
		default:
		}
	}
}

func requestSummary(req Request) string {
	switch req.Kind {
	case KindPath:
		return "path:" + req.Path
	case KindEgress:
		port := req.EgressPort
		if port == 0 {
			port = 443
		}
		return fmt.Sprintf("egress:%s:%d", req.EgressHost, port)
	default:
		cmd := buildCommandString(req)
		if cmd != "" {
			return cmd
		}
		return string(req.Kind)
	}
}

func newBrokerGrantID() string {
	buf := make([]byte, 9)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("ap-%018x", time.Now().UnixNano())
	}
	return "ap-" + hex.EncodeToString(buf)
}

func newAuditEventID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("aud-%x", time.Now().UnixNano())
	}
	return "aud-" + hex.EncodeToString(buf)
}

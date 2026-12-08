package workspaceconnector

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/permissionbroker"
)

const (
	approvalTTL        = 10 * time.Minute
	approvalRetention  = 30 * time.Minute
	maxApprovalRecords = 32
)

// destructiveCommandPatterns is a conservative heuristic for commands that
// need a human decision. It is not a sandbox: approval=all is the strict mode.
var destructiveCommandPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(^|[;&|]|\s)rm\s+(-[a-z]*[rf][a-z]*\s+)+`),
	regexp.MustCompile(`(^|[;&|]|\s)sudo(\s|$)`),
	regexp.MustCompile(`(^|[;&|]|\s)(shutdown|reboot|halt|poweroff)(\s|$)`),
	regexp.MustCompile(`(^|[;&|]|\s)mkfs(\.|\s|$)`),
	regexp.MustCompile(`(^|[;&|]|\s)dd\s+[^;|&]*of=`),
	regexp.MustCompile(`git\s+push(\s|$)`),
	regexp.MustCompile(`git\s+reset\s+--hard(\s|$)`),
	regexp.MustCompile(`git\s+clean\s+-[a-z]*[fd]`),
	regexp.MustCompile(`(curl|wget)[^|;]*\|\s*(sh|bash|zsh)(\s|$)`),
	regexp.MustCompile(`chmod\s+(-[a-zA-Z]+\s+)*777(\s|$)`),
}

// approvalBrokerOptions optionally enables SQLite-backed durable approvals,
// declarative policy enforcement, and immutable audit logging on an
// approvalManager while preserving full backward compatibility.
type approvalBrokerOptions struct {
	StorePath   string
	WorkspaceID string
	SessionID   string
	Policy      *permissionbroker.Policy
	Broker      *permissionbroker.Broker
	Channel     permissionbroker.ApprovalChannel
}

// approvalManager decides whether one command may run unattended and keeps the
// pending decisions the user can approve from AIH.
type approvalManager struct {
	mu          sync.Mutex
	mode        string
	items       map[string]*approvalRecord
	broker      *permissionbroker.Broker
	ownedStore  *permissionbroker.Store
	workspaceID string
	sessionID   string
}

type approvalRecord struct {
	id        string
	command   string
	cwd       string
	hash      string
	state     string
	createdAt time.Time
	expiresAt time.Time
}

func newApprovalManager(mode string) *approvalManager {
	return &approvalManager{mode: normalizeApprovalMode(mode), items: make(map[string]*approvalRecord)}
}

func openConnectorApprovals(mode, stateDir, workspaceID, sessionID string) (*approvalManager, error) {
	opts := approvalBrokerOptions{
		WorkspaceID: strings.TrimSpace(workspaceID),
		SessionID:   strings.TrimSpace(sessionID),
		Channel:     permissionbroker.ChannelHTTPAPI,
	}
	if dir := strings.TrimSpace(stateDir); dir != "" {
		opts.StorePath = filepath.Join(dir, "approvals", approvalWorkspaceKey(opts.WorkspaceID), permissionbroker.DefaultStoreFileName)
	}
	return newApprovalManagerWithBroker(mode, opts)
}

func approvalWorkspaceKey(workspaceID string) string {
	id := strings.TrimSpace(workspaceID)
	if id == "" {
		return "default"
	}
	if len(id) <= 64 {
		safe := true
		for _, r := range id {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
				safe = false
				break
			}
		}
		if safe {
			return id
		}
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:16])
}

func newApprovalManagerWithBroker(mode string, opts approvalBrokerOptions) (*approvalManager, error) {
	normalizedMode := normalizeApprovalMode(mode)
	manager := newApprovalManager(normalizedMode)
	manager.workspaceID = strings.TrimSpace(opts.WorkspaceID)
	manager.sessionID = strings.TrimSpace(opts.SessionID)
	if opts.Broker != nil {
		manager.broker = opts.Broker
		return manager, nil
	}
	var store *permissionbroker.Store
	if strings.TrimSpace(opts.StorePath) != "" {
		opened, err := permissionbroker.OpenStore(opts.StorePath)
		if err != nil {
			return nil, err
		}
		store = opened
		manager.ownedStore = opened
	}
	policy := defaultApprovalPolicy(normalizedMode)
	if opts.Policy != nil {
		policy = *opts.Policy
	}
	manager.broker = permissionbroker.NewBroker(permissionbroker.BrokerConfig{
		Policy:      policy,
		Store:       store,
		Channel:     opts.Channel,
		ApprovalTTL: approvalTTL,
		MaxPending:  maxApprovalRecords,
	})
	return manager, nil
}

func defaultApprovalPolicy(mode string) permissionbroker.Policy {
	policy := permissionbroker.DefaultPolicy()
	switch mode {
	case remoteconnector.ApprovalModeNever:
		policy.DefaultEffect = permissionbroker.EffectAllow
	case remoteconnector.ApprovalModeAll:
		policy.DefaultEffect = permissionbroker.EffectRequireApproval
	default:
		policy.DefaultEffect = permissionbroker.EffectAllow
	}
	return policy
}

func (manager *approvalManager) AttachBroker(broker *permissionbroker.Broker, workspaceID, sessionID string) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.broker = broker
	if workspaceID != "" {
		manager.workspaceID = workspaceID
	}
	if sessionID != "" {
		manager.sessionID = sessionID
	}
}

func (manager *approvalManager) Broker() *permissionbroker.Broker {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return manager.broker
}

func (manager *approvalManager) Close() error {
	manager.mu.Lock()
	store := manager.ownedStore
	manager.ownedStore = nil
	manager.mu.Unlock()
	if store != nil {
		return store.Close()
	}
	return nil
}

func (manager *approvalManager) AuditLog(ctx context.Context, limit int) ([]permissionbroker.AuditEntry, error) {
	manager.mu.Lock()
	broker := manager.broker
	workspaceID := manager.workspaceID
	manager.mu.Unlock()
	if broker == nil {
		return nil, nil
	}
	return broker.ListAudit(ctx, permissionbroker.AuditFilter{
		WorkspaceID: workspaceID,
		Limit:       limit,
	})
}

func normalizeApprovalMode(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case remoteconnector.ApprovalModeNever:
		return remoteconnector.ApprovalModeNever
	case remoteconnector.ApprovalModeAll:
		return remoteconnector.ApprovalModeAll
	default:
		return remoteconnector.ApprovalModeDestructive
	}
}

func (manager *approvalManager) Mode() string { return manager.mode }

// Require either lets the command through or returns approval_required with the
// id the agent should ask the user to approve. A retry must carry the same
// command text and cwd plus the approved id.
func (manager *approvalManager) Require(command, cwd, approvalID string) error {
	return manager.requireCommand(command, "", nil, cwd, approvalID)
}

// RequireStructured evaluates a structured argv invocation (RemoteExec /
// RemotePTY) through the permission broker with explicit Executable and Args
// while retaining summary as the stable approval prompt and fallback fingerprint.
func (manager *approvalManager) RequireStructured(summary, executable string, args []string, cwd, approvalID string) error {
	return manager.requireCommand(summary, executable, args, cwd, approvalID)
}

func (manager *approvalManager) requireCommand(command, executable string, args []string, cwd, approvalID string) error {
	manager.mu.Lock()
	broker := manager.broker
	workspaceID := manager.workspaceID
	sessionID := manager.sessionID
	manager.mu.Unlock()
	if broker != nil {
		return manager.requireWithBroker(broker, workspaceID, sessionID, command, executable, args, cwd, approvalID)
	}
	if manager.mode == remoteconnector.ApprovalModeNever {
		return nil
	}
	if manager.mode == remoteconnector.ApprovalModeDestructive && !destructiveCommand(command) {
		return nil
	}
	hash := approvalHash(command, cwd)
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.pruneLocked(time.Now())
	if id := strings.TrimSpace(approvalID); id != "" {
		record, found := manager.items[id]
		if !found || record.hash != hash {
			return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalNotFound, "approval does not exist for this command")
		}
		switch record.state {
		case remoteconnector.ApprovalApproved:
			record.state = remoteconnector.ApprovalUsed
			return nil
		case remoteconnector.ApprovalDenied:
			return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalDenied, "the user denied this command")
		case remoteconnector.ApprovalUsed:
			return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalUsed, "this approval was already used")
		case remoteconnector.ApprovalExpired:
			return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalExpired, "this approval has expired")
		default:
			return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalRequired, "approval is still pending: "+record.id)
		}
	}
	if len(manager.items) >= maxApprovalRecords {
		return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalRequired, "too many pending approvals; ask the user to review AIH approvals first")
	}
	id := newApprovalID()
	now := time.Now()
	manager.items[id] = &approvalRecord{
		id: id, command: command, cwd: cwd, hash: hash, state: remoteconnector.ApprovalPending,
		createdAt: now, expiresAt: now.Add(approvalTTL),
	}
	return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalRequired,
		fmt.Sprintf("approval %s is required; ask the user to approve it in AIH, then retry the same command with approval_id=%s", id, id))
}

func (manager *approvalManager) requireWithBroker(broker *permissionbroker.Broker, workspaceID, sessionID, command, executable string, args []string, cwd, approvalID string) error {
	ctx := context.Background()
	req := permissionbroker.Request{
		WorkspaceID: workspaceID,
		SessionID:   sessionID,
		Kind:        permissionbroker.KindCommand,
		Command:     command,
		Executable:  strings.TrimSpace(executable),
		Args:        append([]string(nil), args...),
		Cwd:         cwd,
	}
	decision := broker.Policy().Evaluate(req)
	if decision.Effect == permissionbroker.EffectDeny {
		_ = broker.RecordAudit(ctx, req, permissionbroker.EffectDeny, decision.Reason, "")
		return remoteconnector.NewProtocolError(remoteconnector.CodePermissionDenied, decision.Message)
	}
	if manager.mode == remoteconnector.ApprovalModeNever {
		_ = broker.RecordAudit(ctx, req, permissionbroker.EffectAllow, permissionbroker.ReasonDefaultAllow, "")
		return nil
	}
	if manager.mode == remoteconnector.ApprovalModeDestructive && !destructiveCommand(command) && decision.Effect != permissionbroker.EffectRequireApproval {
		_ = broker.RecordAudit(ctx, req, permissionbroker.EffectAllow, permissionbroker.ReasonCommandAllowed, "")
		return nil
	}
	if id := strings.TrimSpace(approvalID); id != "" {
		_, err := broker.ConsumeApprovalID(ctx, req, id)
		if err == nil {
			return nil
		}
		return mapBrokerConsumeError(id, err)
	}
	if active, found, err := broker.FindActiveGrant(ctx, req); err == nil && found {
		_ = broker.RecordAudit(ctx, req, permissionbroker.EffectAllow, permissionbroker.ReasonGrantMatched, active.ID)
		return nil
	}
	pending, err := broker.EnqueuePending(ctx, req)
	if err != nil {
		return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalRequired, err.Error())
	}
	_ = broker.RecordAudit(ctx, req, permissionbroker.EffectRequireApproval, permissionbroker.ReasonCommandRequiresApproval, pending.ID)
	return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalRequired,
		fmt.Sprintf("approval %s is required; ask the user to approve it in AIH, then retry the same command with approval_id=%s", pending.ID, pending.ID))
}

func mapBrokerConsumeError(id string, err error) error {
	switch {
	case errors.Is(err, permissionbroker.ErrGrantNotFound), errors.Is(err, permissionbroker.ErrGrantMismatch):
		return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalNotFound, "approval does not exist for this command")
	case errors.Is(err, permissionbroker.ErrGrantDenied), errors.Is(err, permissionbroker.ErrGrantRevoked):
		return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalDenied, "the user denied this command")
	case errors.Is(err, permissionbroker.ErrGrantAlreadyUsed):
		return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalUsed, "this approval was already used")
	case errors.Is(err, permissionbroker.ErrGrantExpired):
		return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalExpired, "this approval has expired")
	case errors.Is(err, permissionbroker.ErrGrantPending):
		return remoteconnector.NewProtocolError(remoteconnector.CodeApprovalRequired, "approval is still pending: "+id)
	default:
		return remoteconnector.NewProtocolError(remoteconnector.CodeInternal, err.Error())
	}
}

func grantToApprovalRequest(g permissionbroker.Grant) remoteconnector.ApprovalRequest {
	return remoteconnector.ApprovalRequest{
		ID:        g.ID,
		Command:   g.CommandSummary,
		Cwd:       displayApprovalCwd(g.Cwd),
		State:     string(g.State),
		CreatedAt: g.CreatedAtMS,
		ExpiresAt: g.ExpiresAtMS,
	}
}

func (manager *approvalManager) List() remoteconnector.ListApprovalsResult {
	manager.mu.Lock()
	broker := manager.broker
	workspaceID := manager.workspaceID
	manager.mu.Unlock()
	if broker != nil {
		grants, err := broker.ListGrants(context.Background(), permissionbroker.GrantFilter{
			WorkspaceID: workspaceID,
			States:      []permissionbroker.GrantState{permissionbroker.StatePending, permissionbroker.StateApproved},
		})
		result := remoteconnector.ListApprovalsResult{Mode: manager.mode, Approvals: make([]remoteconnector.ApprovalRequest, 0, len(grants))}
		if err == nil {
			for _, g := range grants {
				result.Approvals = append(result.Approvals, grantToApprovalRequest(g))
			}
		}
		return result
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.pruneLocked(time.Now())
	result := remoteconnector.ListApprovalsResult{Mode: manager.mode, Approvals: make([]remoteconnector.ApprovalRequest, 0, len(manager.items))}
	for _, record := range manager.items {
		if record.state != remoteconnector.ApprovalPending && record.state != remoteconnector.ApprovalApproved {
			continue
		}
		result.Approvals = append(result.Approvals, record.view())
	}
	sort.Slice(result.Approvals, func(left, right int) bool {
		return result.Approvals[left].CreatedAt < result.Approvals[right].CreatedAt
	})
	return result
}

func (manager *approvalManager) Decide(id string, approve bool) (remoteconnector.ApprovalRequest, error) {
	return manager.DecideWithScope(id, approve, permissionbroker.ScopeOneTime, "")
}

func (manager *approvalManager) DecideWithScope(id string, approve bool, scope permissionbroker.GrantScope, reason string) (remoteconnector.ApprovalRequest, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return remoteconnector.ApprovalRequest{}, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidPayload, "approval id is required")
	}
	manager.mu.Lock()
	broker := manager.broker
	workspaceID := manager.workspaceID
	manager.mu.Unlock()
	if broker != nil {
		if workspaceID != "" {
			if existing, found, getErr := broker.GetGrant(context.Background(), id); getErr == nil && found && existing.WorkspaceID != "" && existing.WorkspaceID != workspaceID {
				return remoteconnector.ApprovalRequest{}, remoteconnector.NewProtocolError(remoteconnector.CodeApprovalNotFound, "approval does not exist")
			}
		}
		decided, err := broker.Decide(context.Background(), id, permissionbroker.DecideRequest{
			Approve: approve,
			Scope:   scope,
			Reason:  reason,
		})
		if err != nil {
			switch {
			case errors.Is(err, permissionbroker.ErrGrantNotFound):
				return remoteconnector.ApprovalRequest{}, remoteconnector.NewProtocolError(remoteconnector.CodeApprovalNotFound, "approval does not exist")
			case errors.Is(err, permissionbroker.ErrGrantExpired):
				return remoteconnector.ApprovalRequest{}, remoteconnector.NewProtocolError(remoteconnector.CodeApprovalExpired, "approval has expired")
			default:
				return remoteconnector.ApprovalRequest{}, remoteconnector.NewProtocolError(remoteconnector.CodeApprovalUsed, "approval was already decided")
			}
		}
		return grantToApprovalRequest(decided), nil
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.pruneLocked(time.Now())
	record, found := manager.items[id]
	if !found {
		return remoteconnector.ApprovalRequest{}, remoteconnector.NewProtocolError(remoteconnector.CodeApprovalNotFound, "approval does not exist")
	}
	switch record.state {
	case remoteconnector.ApprovalPending:
	case remoteconnector.ApprovalExpired:
		return remoteconnector.ApprovalRequest{}, remoteconnector.NewProtocolError(remoteconnector.CodeApprovalExpired, "approval has expired")
	default:
		return remoteconnector.ApprovalRequest{}, remoteconnector.NewProtocolError(remoteconnector.CodeApprovalUsed, "approval was already decided")
	}
	if approve {
		record.state = remoteconnector.ApprovalApproved
	} else {
		record.state = remoteconnector.ApprovalDenied
	}
	return record.view(), nil
}

// RevokeWorkspaceGrants invalidates every pending or approved grant for the
// manager's workspace (e.g. when the Hub reports workspace_revoked).
func (manager *approvalManager) RevokeWorkspaceGrants(ctx context.Context, reason string) error {
	if manager == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	manager.mu.Lock()
	broker := manager.broker
	workspaceID := manager.workspaceID
	manager.mu.Unlock()
	if broker != nil {
		grants, err := broker.ListGrants(ctx, permissionbroker.GrantFilter{
			WorkspaceID: workspaceID,
			States:      []permissionbroker.GrantState{permissionbroker.StatePending, permissionbroker.StateApproved},
		})
		if err != nil {
			return err
		}
		var joined error
		for _, g := range grants {
			if revokeErr := broker.Revoke(ctx, g.ID, reason); revokeErr != nil && !errors.Is(revokeErr, permissionbroker.ErrGrantNotFound) {
				joined = errors.Join(joined, revokeErr)
			}
		}
		return joined
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	for _, record := range manager.items {
		if record.state == remoteconnector.ApprovalPending || record.state == remoteconnector.ApprovalApproved {
			record.state = remoteconnector.ApprovalDenied
		}
	}
	return nil
}

func (manager *approvalManager) pruneLocked(now time.Time) {
	for id, record := range manager.items {
		if record.state == remoteconnector.ApprovalPending && now.After(record.expiresAt) {
			record.state = remoteconnector.ApprovalExpired
		}
		if now.Sub(record.createdAt) > approvalRetention {
			delete(manager.items, id)
		}
	}
}

func (record *approvalRecord) view() remoteconnector.ApprovalRequest {
	return remoteconnector.ApprovalRequest{
		ID: record.id, Command: record.command, Cwd: displayApprovalCwd(record.cwd),
		State: record.state, CreatedAt: record.createdAt.UnixMilli(), ExpiresAt: record.expiresAt.UnixMilli(),
	}
}

func displayApprovalCwd(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return "."
	}
	return cwd
}

func approvalHash(command, cwd string) string {
	sum := sha256.Sum256([]byte(command + "\x00" + strings.TrimSpace(cwd)))
	return hex.EncodeToString(sum[:])
}

func newApprovalID() string {
	buffer := make([]byte, 9)
	if _, err := rand.Read(buffer); err != nil {
		return "ap-000000000000000000"
	}
	return "ap-" + hex.EncodeToString(buffer)
}

func destructiveCommand(command string) bool {
	normalized := strings.ToLower(command)
	for _, pattern := range destructiveCommandPatterns {
		if pattern.MatchString(normalized) {
			return true
		}
	}
	return false
}

package permissionbroker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

// GrantScope determines how long and how broadly an approved grant applies.
type GrantScope string

const (
	ScopeOneTime    GrantScope = "one_time"
	ScopeSession    GrantScope = "session"
	ScopePolicyRule GrantScope = "policy_rule"
)

// GrantState represents the lifecycle state of an approval grant.
type GrantState string

const (
	StatePending  GrantState = "pending"
	StateApproved GrantState = "approved"
	StateDenied   GrantState = "denied"
	StateUsed     GrantState = "used"
	StateRevoked  GrantState = "revoked"
	StateExpired  GrantState = "expired"
)

// ApprovalChannel identifies which control channel created or decided a grant.
type ApprovalChannel string

const (
	ChannelCLITTY         ApprovalChannel = "cli_tty"
	ChannelHTTPAPI        ApprovalChannel = "http_api"
	ChannelHeadlessPolicy ApprovalChannel = "headless_policy"
)

// Grant is a persisted permission approval or denial record.
type Grant struct {
	ID             string          `json:"id"`
	Scope          GrantScope      `json:"scope"`
	WorkspaceID    string          `json:"workspaceId"`
	SessionID      string          `json:"sessionId,omitempty"`
	Kind           RequestKind     `json:"kind"`
	Fingerprint    string          `json:"fingerprint"`
	Pattern        string          `json:"pattern,omitempty"`
	Effect         Effect          `json:"effect"`
	Channel        ApprovalChannel `json:"channel,omitempty"`
	Actor          string          `json:"actor,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	State          GrantState      `json:"state"`
	CommandSummary string          `json:"commandSummary,omitempty"`
	Cwd            string          `json:"cwd,omitempty"`
	CreatedAtMS    int64           `json:"createdAt"`
	ExpiresAtMS    int64           `json:"expiresAt,omitempty"`
	DecidedAtMS    int64           `json:"decidedAt,omitempty"`
	RevokedAtMS    int64           `json:"revokedAt,omitempty"`
	RevokeReason   string          `json:"revokeReason,omitempty"`
}

// AuditEntry is an immutable append-only record of a permission decision.
type AuditEntry struct {
	Seq         int64           `json:"seq"`
	EventID     string          `json:"eventId"`
	TimestampMS int64           `json:"timestamp"`
	WorkspaceID string          `json:"workspaceId"`
	SessionID   string          `json:"sessionId,omitempty"`
	Actor       string          `json:"actor,omitempty"`
	Kind        RequestKind     `json:"kind"`
	Fingerprint string          `json:"fingerprint"`
	Effect      Effect          `json:"effect"`
	ReasonCode  ReasonCode      `json:"reasonCode"`
	GrantID     string          `json:"grantId,omitempty"`
	Channel     ApprovalChannel `json:"channel,omitempty"`
	Summary     string          `json:"summary,omitempty"`
}

// GrantFilter constrains queries against stored grants.
type GrantFilter struct {
	WorkspaceID string
	SessionID   string
	States      []GrantState
	Limit       int
}

// AuditFilter constrains queries against the immutable audit log.
type AuditFilter struct {
	WorkspaceID string
	SessionID   string
	Limit       int
}

var (
	ErrGrantNotFound     = errors.New("permission grant not found")
	ErrGrantStateInvalid = errors.New("permission grant state transition invalid")
	ErrGrantExpired      = errors.New("permission grant expired")
	ErrGrantRevoked      = errors.New("permission grant revoked")
	ErrGrantDenied       = errors.New("permission grant denied")
	ErrGrantAlreadyUsed  = errors.New("permission grant already used")
	ErrGrantPending      = errors.New("permission grant pending")
	ErrGrantMismatch     = errors.New("permission grant fingerprint mismatch")
)

const (
	DefaultStoreFileName = "permission_broker.db"
	maxSummaryBytes      = 512
)

var secretRedactionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bearer\s+)[a-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)(basic|bearer|token)\s+\S+`),
	regexp.MustCompile(`(?i)([a-z0-9_]*(?:token|secret|password|passwd|api_key|apikey|private_key|credential)[a-z0-9_]*\s*=\s*)(\S+)`),
	regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\b(sk-[a-zA-Z0-9_-]{16,}|ghp_[a-zA-Z0-9]{20,}|gho_[a-zA-Z0-9]{20,}|AKIA[0-9A-Z]{16})\b`),
}

// RedactSummary strips credentials, tokens, private keys, and secret env
// assignments before persisting any summary text to SQLite.
func RedactSummary(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\x00", "")
	s = secretRedactionPatterns[0].ReplaceAllString(s, "${1}[REDACTED]")
	s = secretRedactionPatterns[1].ReplaceAllString(s, "${1}${2} [REDACTED]")
	s = secretRedactionPatterns[2].ReplaceAllString(s, "${1}[REDACTED]")
	s = secretRedactionPatterns[3].ReplaceAllString(s, "[REDACTED_PRIVATE_KEY]")
	s = secretRedactionPatterns[4].ReplaceAllString(s, "[REDACTED_CREDENTIAL]")
	if len(s) > maxSummaryBytes {
		s = s[:maxSummaryBytes] + "..."
	}
	return s
}

// Store is a durable SQLite persistence backend for permission grants,
// revocations, and immutable append-only audit logs.
type Store struct {
	db   *sql.DB
	path string
}

// OpenStore opens or creates permission_broker.db with WAL journaling and
// synchronous=FULL durability.
func OpenStore(dbPath string) (*Store, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return nil, errors.New("permission broker store path is required")
	}
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		dir := filepath.Dir(dbPath)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create permission broker store dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open permission broker sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = FULL;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
	}
	for _, stmt := range pragmas {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure permission broker sqlite (%s): %w", stmt, err)
		}
	}
	if err := migrateStoreSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		if info, statErr := os.Stat(dbPath); statErr == nil && info.Mode().IsRegular() {
			_ = os.Chmod(dbPath, 0o600)
		}
	}
	return &Store{db: db, path: dbPath}, nil
}

func migrateStoreSchema(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS permission_grants (
	id TEXT PRIMARY KEY,
	scope TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	session_id TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	fingerprint TEXT NOT NULL,
	pattern TEXT NOT NULL DEFAULT '',
	effect TEXT NOT NULL,
	channel TEXT NOT NULL DEFAULT '',
	actor TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL,
	command_summary TEXT NOT NULL DEFAULT '',
	cwd TEXT NOT NULL DEFAULT '',
	created_at_ms INTEGER NOT NULL,
	expires_at_ms INTEGER NOT NULL DEFAULT 0,
	decided_at_ms INTEGER NOT NULL DEFAULT 0,
	revoked_at_ms INTEGER NOT NULL DEFAULT 0,
	revoke_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_permission_grants_lookup
	ON permission_grants (workspace_id, kind, fingerprint, state);
CREATE INDEX IF NOT EXISTS idx_permission_grants_session
	ON permission_grants (workspace_id, session_id, state);

CREATE TABLE IF NOT EXISTS permission_audit_log (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	event_id TEXT NOT NULL UNIQUE,
	timestamp_ms INTEGER NOT NULL,
	workspace_id TEXT NOT NULL,
	session_id TEXT NOT NULL DEFAULT '',
	actor TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	fingerprint TEXT NOT NULL,
	effect TEXT NOT NULL,
	reason_code TEXT NOT NULL,
	grant_id TEXT NOT NULL DEFAULT '',
	channel TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_permission_audit_workspace
	ON permission_audit_log (workspace_id, seq DESC);

CREATE TRIGGER IF NOT EXISTS trg_permission_audit_no_update
BEFORE UPDATE ON permission_audit_log
BEGIN
	SELECT RAISE(ABORT, 'permission_audit_log is immutable');
END;

CREATE TRIGGER IF NOT EXISTS trg_permission_audit_no_delete
BEFORE DELETE ON permission_audit_log
BEGIN
	SELECT RAISE(ABORT, 'permission_audit_log is immutable');
END;
`
	_, err := db.Exec(schema)
	if err != nil {
		return fmt.Errorf("migrate permission broker schema: %w", err)
	}
	return nil
}

func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) CreateGrant(ctx context.Context, g Grant) error {
	if s == nil || s.db == nil {
		return errors.New("permission broker store is closed")
	}
	g.CommandSummary = RedactSummary(g.CommandSummary)
	g.Reason = RedactSummary(g.Reason)
	g.RevokeReason = RedactSummary(g.RevokeReason)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO permission_grants (
	id, scope, workspace_id, session_id, kind, fingerprint, pattern,
	effect, channel, actor, reason, state, command_summary, cwd,
	created_at_ms, expires_at_ms, decided_at_ms, revoked_at_ms, revoke_reason
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.ID, string(g.Scope), g.WorkspaceID, g.SessionID, string(g.Kind), g.Fingerprint, g.Pattern,
		string(g.Effect), string(g.Channel), g.Actor, g.Reason, string(g.State), g.CommandSummary, g.Cwd,
		g.CreatedAtMS, g.ExpiresAtMS, g.DecidedAtMS, g.RevokedAtMS, g.RevokeReason,
	)
	return err
}

func scanGrant(row interface{ Scan(...any) error }) (Grant, error) {
	var g Grant
	var scope, kind, effect, channel, state string
	err := row.Scan(
		&g.ID, &scope, &g.WorkspaceID, &g.SessionID, &kind, &g.Fingerprint, &g.Pattern,
		&effect, &channel, &g.Actor, &g.Reason, &state, &g.CommandSummary, &g.Cwd,
		&g.CreatedAtMS, &g.ExpiresAtMS, &g.DecidedAtMS, &g.RevokedAtMS, &g.RevokeReason,
	)
	if err != nil {
		return Grant{}, err
	}
	g.Scope = GrantScope(scope)
	g.Kind = RequestKind(kind)
	g.Effect = Effect(effect)
	g.Channel = ApprovalChannel(channel)
	g.State = GrantState(state)
	return g, nil
}

func (s *Store) GetGrant(ctx context.Context, id string) (Grant, bool, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, scope, workspace_id, session_id, kind, fingerprint, pattern,
       effect, channel, actor, reason, state, command_summary, cwd,
       created_at_ms, expires_at_ms, decided_at_ms, revoked_at_ms, revoke_reason
FROM permission_grants WHERE id = ?`, id)
	g, err := scanGrant(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Grant{}, false, nil
	}
	if err != nil {
		return Grant{}, false, err
	}
	return g, true, nil
}

// DecidePendingGrant transitions a pending grant to approved or denied,
// updating scope/channel/actor/reason/expiry atomically.
func (s *Store) DecidePendingGrant(ctx context.Context, id string, approve bool, scope GrantScope, channel ApprovalChannel, actor, reason string, expiresAtMS, decidedAtMS int64) (Grant, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Grant{}, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `
SELECT id, scope, workspace_id, session_id, kind, fingerprint, pattern,
       effect, channel, actor, reason, state, command_summary, cwd,
       created_at_ms, expires_at_ms, decided_at_ms, revoked_at_ms, revoke_reason
FROM permission_grants WHERE id = ?`, id)
	g, err := scanGrant(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Grant{}, ErrGrantNotFound
	}
	if err != nil {
		return Grant{}, err
	}
	if g.State == StatePending && g.ExpiresAtMS > 0 && decidedAtMS > g.ExpiresAtMS {
		_, _ = tx.ExecContext(ctx, `UPDATE permission_grants SET state = ? WHERE id = ?`, string(StateExpired), id)
		_ = tx.Commit()
		return Grant{}, ErrGrantExpired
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
	if scope != "" {
		g.Scope = scope
	}
	if channel != "" {
		g.Channel = channel
	}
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
	_, err = tx.ExecContext(ctx, `
UPDATE permission_grants
SET scope = ?, effect = ?, channel = ?, actor = ?, reason = ?, state = ?, expires_at_ms = ?, decided_at_ms = ?
WHERE id = ? AND state = ?`,
		string(g.Scope), string(g.Effect), string(g.Channel), g.Actor, g.Reason, string(g.State),
		g.ExpiresAtMS, g.DecidedAtMS, g.ID, string(StatePending),
	)
	if err != nil {
		return Grant{}, err
	}
	if err := tx.Commit(); err != nil {
		return Grant{}, err
	}
	return g, nil
}

// ConsumeGrant verifies and consumes an explicit approval ID for fingerprint.
// One-time grants transition atomically from approved -> used; session and
// policy-rule grants remain approved while unexpired and unrevoked.
func (s *Store) ConsumeGrant(ctx context.Context, id, fingerprint string, now time.Time) (Grant, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Grant{}, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `
SELECT id, scope, workspace_id, session_id, kind, fingerprint, pattern,
       effect, channel, actor, reason, state, command_summary, cwd,
       created_at_ms, expires_at_ms, decided_at_ms, revoked_at_ms, revoke_reason
FROM permission_grants WHERE id = ?`, id)
	g, err := scanGrant(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Grant{}, ErrGrantNotFound
	}
	if err != nil {
		return Grant{}, err
	}
	if g.Fingerprint != fingerprint {
		return Grant{}, ErrGrantMismatch
	}
	nowMS := now.UnixMilli()
	if (g.State == StatePending || g.State == StateApproved) && g.ExpiresAtMS > 0 && nowMS > g.ExpiresAtMS {
		_, _ = tx.ExecContext(ctx, `UPDATE permission_grants SET state = ? WHERE id = ?`, string(StateExpired), id)
		_ = tx.Commit()
		return Grant{}, ErrGrantExpired
	}
	switch g.State {
	case StateApproved:
		if g.Scope == ScopeOneTime {
			res, err := tx.ExecContext(ctx, `UPDATE permission_grants SET state = ? WHERE id = ? AND state = ?`, string(StateUsed), id, string(StateApproved))
			if err != nil {
				return Grant{}, err
			}
			affected, _ := res.RowsAffected()
			if affected == 0 {
				return Grant{}, ErrGrantAlreadyUsed
			}
			g.State = StateUsed
		}
		if err := tx.Commit(); err != nil {
			return Grant{}, err
		}
		return g, nil
	case StateDenied:
		return g, ErrGrantDenied
	case StateRevoked:
		return g, ErrGrantRevoked
	case StateUsed:
		return g, ErrGrantAlreadyUsed
	case StateExpired:
		return g, ErrGrantExpired
	default:
		return g, ErrGrantPending
	}
}

// FindActiveGrant looks up a reusable session-scoped or policy-rule approved
// grant matching (workspaceID, sessionID, kind, fingerprint).
func (s *Store) FindActiveGrant(ctx context.Context, workspaceID, sessionID string, kind RequestKind, fingerprint string, now time.Time) (Grant, bool, error) {
	nowMS := now.UnixMilli()
	rows, err := s.db.QueryContext(ctx, `
SELECT id, scope, workspace_id, session_id, kind, fingerprint, pattern,
       effect, channel, actor, reason, state, command_summary, cwd,
       created_at_ms, expires_at_ms, decided_at_ms, revoked_at_ms, revoke_reason
FROM permission_grants
WHERE workspace_id = ? AND kind = ? AND fingerprint = ? AND state = ?
  AND scope IN (?, ?)
  AND (expires_at_ms = 0 OR expires_at_ms >= ?)
ORDER BY decided_at_ms DESC, created_at_ms DESC`,
		workspaceID, string(kind), fingerprint, string(StateApproved),
		string(ScopeSession), string(ScopePolicyRule), nowMS,
	)
	if err != nil {
		return Grant{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		g, scanErr := scanGrant(rows)
		if scanErr != nil {
			return Grant{}, false, scanErr
		}
		if g.Scope == ScopeSession && (g.SessionID == "" || g.SessionID != sessionID) {
			continue
		}
		return g, true, nil
	}
	return Grant{}, false, rows.Err()
}

func (s *Store) RevokeGrant(ctx context.Context, id, reason string, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE permission_grants
SET state = ?, revoked_at_ms = ?, revoke_reason = ?
WHERE id = ? AND state IN (?, ?)`,
		string(StateRevoked), now.UnixMilli(), RedactSummary(reason), id,
		string(StatePending), string(StateApproved),
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, found, getErr := s.GetGrant(ctx, id); getErr != nil {
			return getErr
		} else if !found {
			return ErrGrantNotFound
		}
	}
	return nil
}

func (s *Store) RevokeSessionGrants(ctx context.Context, workspaceID, sessionID, reason string, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
UPDATE permission_grants
SET state = ?, revoked_at_ms = ?, revoke_reason = ?
WHERE workspace_id = ? AND session_id = ? AND scope = ? AND state IN (?, ?)`,
		string(StateRevoked), now.UnixMilli(), RedactSummary(reason),
		workspaceID, sessionID, string(ScopeSession), string(StatePending), string(StateApproved),
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) PruneExpiredPending(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE permission_grants
SET state = ?
WHERE state = ? AND expires_at_ms > 0 AND expires_at_ms < ?`,
		string(StateExpired), string(StatePending), now.UnixMilli(),
	)
	return err
}

func (s *Store) ListGrants(ctx context.Context, filter GrantFilter) ([]Grant, error) {
	var where []string
	var args []any
	if filter.WorkspaceID != "" {
		where = append(where, "workspace_id = ?")
		args = append(args, filter.WorkspaceID)
	}
	if filter.SessionID != "" {
		where = append(where, "session_id = ?")
		args = append(args, filter.SessionID)
	}
	if len(filter.States) > 0 {
		placeholders := make([]string, len(filter.States))
		for i, st := range filter.States {
			placeholders[i] = "?"
			args = append(args, string(st))
		}
		where = append(where, "state IN ("+strings.Join(placeholders, ",")+")")
	}
	query := `
SELECT id, scope, workspace_id, session_id, kind, fingerprint, pattern,
       effect, channel, actor, reason, state, command_summary, cwd,
       created_at_ms, expires_at_ms, decided_at_ms, revoked_at_ms, revoke_reason
FROM permission_grants`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at_ms ASC"
	limit := filter.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	query += " LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Grant, 0)
	for rows.Next() {
		g, scanErr := scanGrant(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) AppendAudit(ctx context.Context, entry AuditEntry) error {
	if s == nil || s.db == nil {
		return errors.New("permission broker store is closed")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO permission_audit_log (
	event_id, timestamp_ms, workspace_id, session_id, actor, kind,
	fingerprint, effect, reason_code, grant_id, channel, summary
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.EventID, entry.TimestampMS, entry.WorkspaceID, entry.SessionID, entry.Actor, string(entry.Kind),
		entry.Fingerprint, string(entry.Effect), string(entry.ReasonCode), entry.GrantID, string(entry.Channel),
		RedactSummary(entry.Summary),
	)
	return err
}

func (s *Store) ListAudit(ctx context.Context, filter AuditFilter) ([]AuditEntry, error) {
	var where []string
	var args []any
	if filter.WorkspaceID != "" {
		where = append(where, "workspace_id = ?")
		args = append(args, filter.WorkspaceID)
	}
	if filter.SessionID != "" {
		where = append(where, "session_id = ?")
		args = append(args, filter.SessionID)
	}
	query := `
SELECT seq, event_id, timestamp_ms, workspace_id, session_id, actor, kind,
       fingerprint, effect, reason_code, grant_id, channel, summary
FROM permission_audit_log`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY seq DESC"
	limit := filter.Limit
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	query += " LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		var e AuditEntry
		var kind, effect, reason, channel string
		if scanErr := rows.Scan(
			&e.Seq, &e.EventID, &e.TimestampMS, &e.WorkspaceID, &e.SessionID, &e.Actor, &kind,
			&e.Fingerprint, &effect, &reason, &e.GrantID, &channel, &e.Summary,
		); scanErr != nil {
			return nil, scanErr
		}
		e.Kind = RequestKind(kind)
		e.Effect = Effect(effect)
		e.ReasonCode = ReasonCode(reason)
		e.Channel = ApprovalChannel(channel)
		out = append(out, e)
	}
	return out, rows.Err()
}

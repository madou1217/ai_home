// Package journal implements the durable, fail-closed mutation intent log for
// RemoteFS. It does not itself perform filesystem mutations. A caller must
// durably record intent before an operation and finish only after its specified
// filesystem durability boundary. An unfinished intent is never replayed.
package journal

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

type State string

const (
	Intent      State = "intent"
	Committed   State = "committed"
	Rejected    State = "rejected"
	Ambiguous   State = "ambiguous"
	maxPayload        = 4 << 20
	maxResult         = 64 << 10
	maxEvidence       = 16 << 10
)

var (
	ErrUnresolved       = errors.New("remote filesystem has an unresolved mutation; reconciliation required")
	ErrIdentityConflict = errors.New("operation ID was already used with a different payload")
	ErrScopeConflict    = errors.New("operation journal belongs to a different workspace authority")
	ErrInvalidTicket    = errors.New("invalid or already completed mutation ticket")
)

type Journal struct {
	db        *sql.DB
	workspace string
	authority string
	instance  string
}
type Outcome struct {
	ID        string
	Operation string
	State     State
	Result    json.RawMessage
	Evidence  json.RawMessage
}
type Ticket struct {
	id          string
	fingerprint string
	workspace   string
	authority   string
}
type Decision struct {
	Execute bool
	Ticket  Ticket
	Outcome Outcome
}

// Open uses an explicitly supplied private state directory outside the exposed
// workspace. The database scope is immutable across connector restarts; a
// different root identity cannot reuse an old journal accidentally.
func Open(ctx context.Context, dir, workspace, authority string) (*Journal, error) {
	if !filepath.IsAbs(dir) || strings.TrimSpace(workspace) == "" || strings.TrimSpace(authority) == "" || len(workspace) > 256 || len(authority) > 256 {
		return nil, errors.New("invalid mutation journal scope")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("mutation journal directory must be private")
	}
	if err = validatePrivate(dir, true); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "operations.sqlite3")
	f, err := os.OpenFile(dbPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		if err = f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err = os.Lstat(dbPath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("mutation journal must be a private regular file")
	}
	if err = validatePrivate(dbPath, false); err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, e := os.Lstat(dbPath + suffix); e == nil {
			if e = validatePrivate(dbPath+suffix, false); e != nil {
				return nil, e
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
	}
	u := sqlitefile.URL(dbPath)
	q := u.Query()
	q.Set("mode", "rw")
	q.Set("_txlock", "immediate")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(FULL)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	fail := func(err error) (*Journal, error) { db.Close(); return nil, err }
	var mode string
	if err = db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		return fail(err)
	}
	if strings.ToLower(mode) != "wal" {
		return fail(errors.New("mutation journal requires WAL mode"))
	}
	var synchronous int
	if err = db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil {
		return fail(err)
	}
	if synchronous < 2 {
		return fail(errors.New("mutation journal requires FULL synchronous durability"))
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	var scopePresent, guardsPresent int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='journal_scope'").Scan(&scopePresent); err != nil {
		tx.Rollback()
		return fail(err)
	}
	if scopePresent != 0 {
		var priorVersion int
		if err = tx.QueryRowContext(ctx, "SELECT version FROM journal_scope WHERE singleton=1").Scan(&priorVersion); err != nil {
			tx.Rollback()
			return fail(err)
		}
		if priorVersion == 3 {
			if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='writer_guards'").Scan(&guardsPresent); err != nil || guardsPresent != 1 {
				tx.Rollback()
				return fail(errors.Join(ErrScopeConflict, err))
			}
		}
	}
	for _, statement := range []string{
		"CREATE TABLE IF NOT EXISTS journal_scope (singleton INTEGER PRIMARY KEY CHECK(singleton=1), workspace TEXT NOT NULL, authority TEXT NOT NULL, version INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS journal_instance (singleton INTEGER PRIMARY KEY CHECK(singleton=1), id TEXT NOT NULL)",
		"CREATE TABLE IF NOT EXISTS authority_binding_adoption (id TEXT PRIMARY KEY, observation_sha256 TEXT NOT NULL, note TEXT NOT NULL, marker TEXT NOT NULL, recorded_ns INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS operations (id TEXT PRIMARY KEY, operation TEXT NOT NULL, fingerprint TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN ('intent','committed','rejected','ambiguous')), result BLOB NOT NULL, created_ns INTEGER NOT NULL, updated_ns INTEGER NOT NULL)",
		"CREATE INDEX IF NOT EXISTS operations_state ON operations(state)",
		"CREATE TABLE IF NOT EXISTS pty_termination (id TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, recorded_ns INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS exec_termination (id TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN ('launch_cancelled','termination_confirmed')), recorded_ns INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS operation_evidence (id TEXT PRIMARY KEY, evidence BLOB NOT NULL)",
		"CREATE TABLE IF NOT EXISTS operation_reconciliation (id TEXT PRIMARY KEY, prior_state TEXT NOT NULL, observation_sha256 TEXT NOT NULL, note TEXT NOT NULL, acknowledged_ns INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS journal_compaction (id TEXT PRIMARY KEY, cutoff_ns INTEGER NOT NULL, after_id TEXT NOT NULL, next_after TEXT NOT NULL, scanned INTEGER NOT NULL, compressed INTEGER NOT NULL, saved_bytes INTEGER NOT NULL, note TEXT NOT NULL, recorded_ns INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS writer_guards (id TEXT PRIMARY KEY, path TEXT NOT NULL, parent_identity TEXT NOT NULL, file_identity TEXT NOT NULL, opened_ns INTEGER NOT NULL, acknowledged_ns INTEGER, observation_sha256 TEXT, note TEXT)",
		"CREATE INDEX IF NOT EXISTS writer_guards_pending ON writer_guards(acknowledged_ns,id)",
		"CREATE TABLE IF NOT EXISTS namespace_phases (id TEXT NOT NULL, seq INTEGER NOT NULL CHECK(seq BETWEEN 1 AND 4), phase TEXT NOT NULL, observation BLOB NOT NULL, recorded_ns INTEGER NOT NULL, PRIMARY KEY(id,seq))",
	} {
		if _, err = tx.ExecContext(ctx, statement); err != nil {
			tx.Rollback()
			return fail(err)
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO journal_scope(singleton,workspace,authority,version) VALUES(1,?,?,1) ON CONFLICT(singleton) DO NOTHING", workspace, authority); err != nil {
		tx.Rollback()
		return fail(err)
	}
	var storedWorkspace, storedAuthority string
	var version int
	if err = tx.QueryRowContext(ctx, "SELECT workspace,authority,version FROM journal_scope WHERE singleton=1").Scan(&storedWorkspace, &storedAuthority, &version); err != nil {
		tx.Rollback()
		return fail(err)
	}
	if storedWorkspace != workspace || storedAuthority != authority || (version != 1 && version != 2 && version != 3) {
		tx.Rollback()
		return fail(ErrScopeConflict)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO journal_instance(singleton,id) VALUES(1,?) ON CONFLICT(singleton) DO NOTHING", uuid.NewString()); err != nil {
		tx.Rollback()
		return fail(err)
	}
	var instance string
	if err = tx.QueryRowContext(ctx, "SELECT id FROM journal_instance WHERE singleton=1").Scan(&instance); err != nil {
		tx.Rollback()
		return fail(err)
	}
	id, e := uuid.Parse(instance)
	if e != nil || id == uuid.Nil || id.String() != instance {
		tx.Rollback()
		return fail(ErrScopeConflict)
	}
	if err = tx.Commit(); err != nil {
		return fail(err)
	}
	return &Journal{db: db, workspace: workspace, authority: authority, instance: instance}, nil
}

// Instance is a durable random database identity, independent of its path.
func (j *Journal) Instance() string { return j.instance }

func (j *Journal) Close() error { return j.db.Close() }

func fingerprint(operation string, payload any) (string, error) {
	if operation == "" || len(operation) > 128 || strings.ContainsRune(operation, 0) {
		return "", errors.New("invalid mutation operation")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if len(raw) > maxPayload {
		return "", errors.New("mutation fingerprint payload exceeds limit")
	}
	h := sha256.New()
	h.Write([]byte(operation))
	h.Write([]byte{0})
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Begin serializes admission using an IMMEDIATE SQLite transaction. A terminal
// replay returns the original outcome, never another execution ticket. Any
// unresolved intent or ambiguous outcome blocks admission of different writes.
func (j *Journal) Begin(ctx context.Context, id, operation string, payload any) (Decision, error) {
	return j.BeginWithEvidence(ctx, id, operation, payload, nil)
}

// BeginWithEvidence atomically records bounded, caller-sanitized recovery
// facts alongside an intent. Evidence must never contain raw file content,
// credentials or host absolute paths.
func (j *Journal) BeginWithEvidence(ctx context.Context, id, operation string, payload, evidence any) (Decision, error) {
	evidenceJSON, err := json.Marshal(evidence)
	if err != nil {
		return Decision{}, err
	}
	if len(evidenceJSON) > maxEvidence {
		return Decision{}, errors.New("mutation recovery evidence exceeds limit")
	}
	var decision Decision
	parsed, err := uuid.Parse(id)
	if err != nil || parsed == uuid.Nil || parsed.String() != id {
		return decision, errors.New("operation ID must be a canonical nonzero UUID")
	}
	digest, err := fingerprint(operation, payload)
	if err != nil {
		return decision, err
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return decision, err
	}
	defer tx.Rollback()
	var recordedFingerprint string
	var out Outcome
	out.ID = id
	err = tx.QueryRowContext(ctx, "SELECT o.operation,o.fingerprint,o.state,o.result,COALESCE(e.evidence,CAST('null' AS BLOB)) FROM operations o LEFT JOIN operation_evidence e ON e.id=o.id WHERE o.id=?", id).Scan(&out.Operation, &recordedFingerprint, &out.State, &out.Result, &out.Evidence)
	switch {
	case err == nil:
		if err = decodeOutcome(&out); err != nil {
			return decision, err
		}
		if recordedFingerprint != digest || out.Operation != operation {
			return decision, ErrIdentityConflict
		}
		decision.Outcome = out
		if out.State == Intent || out.State == Ambiguous {
			return decision, ErrUnresolved
		}
		if err = tx.Commit(); err != nil {
			return Decision{}, err
		}
		return decision, nil
	case !errors.Is(err, sql.ErrNoRows):
		return decision, err
	}
	var blocked int
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM operations o WHERE o.state IN ('intent','ambiguous') AND NOT EXISTS(SELECT 1 FROM operation_reconciliation r WHERE r.id=o.id) AND NOT (o.operation='workspace.remote_pty.open_owned.v1' AND EXISTS(SELECT 1 FROM pty_termination p WHERE p.id=o.id AND p.fingerprint=o.fingerprint)) AND NOT (o.operation='workspace.remote_exec.start' AND EXISTS(SELECT 1 FROM exec_termination x WHERE x.id=o.id AND x.fingerprint=o.fingerprint AND x.state='termination_confirmed')))").Scan(&blocked); err != nil {
		return decision, err
	}
	if blocked != 0 {
		return decision, ErrUnresolved
	}
	now := time.Now().UnixNano()
	if _, err = tx.ExecContext(ctx, "INSERT INTO operations(id,operation,fingerprint,state,result,created_ns,updated_ns) VALUES(?,?,?,?,?,?,?)", id, operation, digest, Intent, []byte("null"), now, now); err != nil {
		return decision, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO operation_evidence(id,evidence) VALUES(?,?)", id, evidenceJSON); err != nil {
		return decision, err
	}
	if err = tx.Commit(); err != nil {
		return decision, err
	}
	return Decision{Execute: true, Ticket: Ticket{id: id, fingerprint: digest, workspace: j.workspace, authority: j.authority}, Outcome: Outcome{ID: id, Operation: operation, State: Intent, Evidence: evidenceJSON}}, nil
}

// Finish must be called after the actual operation reaches a known outcome.
// Ambiguous is explicit and remains a write gate. An intent from a process
// crash is equally unresolved; automatic reconciliation is deliberately absent.
func (j *Journal) Finish(ctx context.Context, ticket Ticket, state State, result any) error {
	if ticket.id == "" || ticket.fingerprint == "" || ticket.workspace != j.workspace || ticket.authority != j.authority {
		return ErrInvalidTicket
	}
	if state != Committed && state != Rejected && state != Ambiguous {
		return errors.New("invalid terminal mutation state")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if len(raw) > maxResult {
		return errors.New("mutation result exceeds limit")
	}
	res, err := j.db.ExecContext(ctx, "UPDATE operations SET state=?,result=?,updated_ns=? WHERE id=? AND fingerprint=? AND state='intent' AND NOT EXISTS(SELECT 1 FROM operation_reconciliation r WHERE r.id=operations.id) AND NOT EXISTS(SELECT 1 FROM exec_termination x WHERE x.id=operations.id AND x.fingerprint=operations.fingerprint AND operations.operation='workspace.remote_exec.start')", state, raw, time.Now().UnixNano(), ticket.id, ticket.fingerprint)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrInvalidTicket
	}
	return nil
}
func (j *Journal) Get(ctx context.Context, id string) (Outcome, error) {
	out := Outcome{ID: id}
	err := j.db.QueryRowContext(ctx, "SELECT o.operation,o.state,o.result,COALESCE(e.evidence,CAST('null' AS BLOB)) FROM operations o LEFT JOIN operation_evidence e ON e.id=o.id WHERE o.id=?", id).Scan(&out.Operation, &out.State, &out.Result, &out.Evidence)
	if err != nil {
		return Outcome{}, fmt.Errorf("read mutation outcome: %w", err)
	}
	if err = decodeOutcome(&out); err != nil {
		return Outcome{}, err
	}
	return out, nil
}

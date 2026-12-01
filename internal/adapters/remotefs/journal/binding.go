package journal

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
)

// BindingSnapshot reads existing logical state without schema migration or
// creating a database. SQLite may maintain WAL/SHM sidecars for a read view.
type BindingSnapshot struct {
	Workspace       string `json:"workspace"`
	Authority       string `json:"authority"`
	Version         int    `json:"version"`
	Instance        string `json:"instance,omitempty"`
	Operations      int64  `json:"operations"`
	Unresolved      int64  `json:"unresolved"`
	UnclosedWriters int64  `json:"unclosedWriters,omitempty"`
}

func InspectBinding(ctx context.Context, dir string) (BindingSnapshot, error) {
	var out BindingSnapshot
	if err := validatePrivate(dir, true); err != nil {
		return out, err
	}
	name := filepath.Join(dir, "operations.sqlite3")
	if err := validatePrivate(name, false); err != nil {
		return out, err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(name + suffix); err == nil {
			if err = validatePrivate(name+suffix, false); err != nil {
				return out, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
	}
	u := sqlitefile.URL(name)
	q := u.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return out, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, "SELECT workspace,authority,version FROM journal_scope WHERE singleton=1").Scan(&out.Workspace, &out.Authority, &out.Version); err != nil {
		return out, err
	}
	if (out.Version != 1 && out.Version != 2 && out.Version != 3) || out.Workspace == "" || out.Authority == "" {
		return out, ErrScopeConflict
	}
	var present int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='journal_instance'").Scan(&present); err != nil {
		return out, err
	}
	if present != 0 {
		if err = tx.QueryRowContext(ctx, "SELECT id FROM journal_instance WHERE singleton=1").Scan(&out.Instance); err != nil {
			return out, err
		}
		id, e := uuid.Parse(out.Instance)
		if e != nil || id == uuid.Nil || id.String() != out.Instance {
			return out, ErrScopeConflict
		}
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM operations").Scan(&out.Operations); err != nil {
		return out, err
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='operation_reconciliation'").Scan(&present); err != nil {
		return out, err
	}
	query := "SELECT count(*) FROM operations o WHERE o.state IN ('intent','ambiguous')"
	if present != 0 {
		query += " AND NOT EXISTS(SELECT 1 FROM operation_reconciliation r WHERE r.id=o.id)"
	}
	for _, table := range []struct{ name, clause string }{
		{"pty_termination", " AND NOT (o.operation='workspace.remote_pty.open_owned.v1' AND EXISTS(SELECT 1 FROM pty_termination p WHERE p.id=o.id AND p.fingerprint=o.fingerprint))"},
		{"exec_termination", " AND NOT (o.operation='workspace.remote_exec.start' AND EXISTS(SELECT 1 FROM exec_termination x WHERE x.id=o.id AND x.fingerprint=o.fingerprint AND x.state='termination_confirmed'))"},
	} {
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table.name).Scan(&present); err != nil {
			return out, err
		}
		if present != 0 {
			query += table.clause
		}
	}
	if err = tx.QueryRowContext(ctx, query).Scan(&out.Unresolved); err != nil {
		return out, err
	}
	if out.Version == 3 {
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM writer_guards WHERE acknowledged_ns IS NULL").Scan(&out.UnclosedWriters); err != nil {
			return out, err
		}
	}
	return out, tx.Commit()
}

// Append the operator's adoption intent before publishing a missing marker.
// A crash after this record does not imply successful marker installation.
func (j *Journal) RecordBindingAdoption(ctx context.Context, observation, note, marker string) error {
	note = strings.TrimSpace(note)
	raw, decodeErr := hex.DecodeString(observation)
	if decodeErr != nil || len(raw) != 32 || strings.ToLower(observation) != observation || len(note) == 0 || len(note) > 1024 || strings.ContainsRune(note, 0) || marker == "" {
		return errors.New("invalid binding adoption evidence")
	}
	_, err := j.db.ExecContext(ctx, "INSERT INTO authority_binding_adoption(id,observation_sha256,note,marker,recorded_ns) VALUES(?,?,?,?,?)", uuid.NewString(), observation, note, marker, time.Now().UnixNano())
	return err
}

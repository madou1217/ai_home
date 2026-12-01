package journal

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"strings"
	"time"

	"github.com/google/uuid"
)

// WriterGuard records an exposed writable descriptor until its native close
// succeeds. It is separate from operation intent so active descriptors do not
// block the mutations that they own. A previous process's guard is uncertain.
type WriterGuard struct {
	ID                string `json:"id"`
	Path              string `json:"path"`
	ParentIdentity    string `json:"parentIdentity"`
	FileIdentity      string `json:"fileIdentity"`
	OpenedNS          int64  `json:"openedNs"`
	AcknowledgedNS    int64  `json:"acknowledgedNs,omitempty"`
	ObservationSHA256 string `json:"observationSha256,omitempty"`
	Note              string `json:"note,omitempty"`
}

func validWriterGuardID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && u.String() == id
}

func (j *Journal) BeginWriterGuard(ctx context.Context, id, name, parent, identity string) error {
	if !validWriterGuardID(id) || !fs.ValidPath(name) || name == "." || len(name) > 4096 || parent == "" || identity == "" || len(parent) > 256 || len(identity) > 256 {
		return errors.New("invalid writable descriptor evidence")
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Make the first guard and the anti-downgrade format transition atomic.
	if _, err = tx.ExecContext(ctx, "UPDATE journal_scope SET version=3 WHERE singleton=1 AND version IN (1,2)"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO writer_guards(id,path,parent_identity,file_identity,opened_ns) VALUES(?,?,?,?,?)", id, name, parent, identity, time.Now().UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}

func (j *Journal) CompleteWriterGuard(ctx context.Context, id string) error {
	return j.CompleteWriterGuards(ctx, []string{id})
}

// CompleteWriterGuards retires a bounded set of successfully closed native
// descriptors atomically. A commit error leaves the outcome uncertain,
// never a partially committed subset; the authority fences further writes.
func (j *Journal) CompleteWriterGuards(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > 1024 {
		return ErrInvalidTicket
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if !validWriterGuardID(id) {
			return ErrInvalidTicket
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM writer_guards WHERE id=? AND acknowledged_ns IS NULL", id)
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
	}
	return tx.Commit()
}

func (j *Journal) HasWriterGuards(ctx context.Context) (bool, error) {
	var present int
	err := j.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM writer_guards WHERE acknowledged_ns IS NULL)").Scan(&present)
	return present != 0, err
}

func (j *Journal) PendingWriterGuards(ctx context.Context) ([]WriterGuard, error) {
	const limit = 1024
	rows, err := j.db.QueryContext(ctx, "SELECT id,path,parent_identity,file_identity,opened_ns FROM writer_guards WHERE acknowledged_ns IS NULL ORDER BY id LIMIT 1025")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]WriterGuard, 0)
	for rows.Next() {
		var g WriterGuard
		if err = rows.Scan(&g.ID, &g.Path, &g.ParentIdentity, &g.FileIdentity, &g.OpenedNS); err != nil {
			return nil, err
		}
		out = append(out, g)
		if len(out) > limit {
			return nil, errors.New("too many unresolved writable descriptor records")
		}
	}
	return out, rows.Err()
}

// AcknowledgeWriterGuard preserves uncertain evidence and the operator's
// immutable review, rather than pretending that the native close succeeded.
func (j *Journal) AcknowledgeWriterGuard(ctx context.Context, id, digest, note string) error {
	raw, err := hex.DecodeString(digest)
	note = strings.TrimSpace(note)
	if !validWriterGuardID(id) || err != nil || len(raw) != 32 || strings.ToLower(digest) != digest || len(note) == 0 || len(note) > 1024 || strings.ContainsRune(note, 0) {
		return errors.New("invalid writable descriptor acknowledgement")
	}
	res, err := j.db.ExecContext(ctx, "UPDATE writer_guards SET acknowledged_ns=?,observation_sha256=?,note=? WHERE id=? AND acknowledged_ns IS NULL", time.Now().UnixNano(), digest, note, id)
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

func (j *Journal) WriterGuardAudit(ctx context.Context, after string, limit int) ([]WriterGuard, error) {
	if (after != "" && !validWriterGuardID(after)) || limit < 1 || limit > 256 {
		return nil, errors.New("invalid writer guard audit page")
	}
	rows, err := j.db.QueryContext(ctx, "SELECT id,path,parent_identity,file_identity,opened_ns,acknowledged_ns,observation_sha256,note FROM writer_guards WHERE acknowledged_ns IS NOT NULL AND id>? ORDER BY id LIMIT ?", after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]WriterGuard, 0)
	for rows.Next() {
		var g WriterGuard
		if err = rows.Scan(&g.ID, &g.Path, &g.ParentIdentity, &g.FileIdentity, &g.OpenedNS, &g.AcknowledgedNS, &g.ObservationSHA256, &g.Note); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

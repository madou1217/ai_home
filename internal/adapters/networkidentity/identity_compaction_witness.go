package networkidentity

import (
	"context"
	"database/sql"
	"errors"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

var ErrIdentityCompaction = errors.New("network_identity_compaction_invalid")
var ErrIdentityCompactionUncertain = errors.New("network_identity_compaction_outcome_uncertain: inspect witness; use exact compaction recovery, never retry blindly")

const compactionTransitionSchema = `CREATE TABLE IF NOT EXISTS witness_identity_compaction (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>1),
 before_digest TEXT NOT NULL,
 after_digest TEXT NOT NULL
 )`

// A distinct marker, with no admission/runtime/binding marker, prevents
// predecessor recovery commands from authorizing either image.
const outboxTransitionTable = "witness_outbox_migration"
const outboxTransitionSchema = `CREATE TABLE IF NOT EXISTS witness_outbox_migration (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>1),
 before_digest TEXT NOT NULL,
 after_digest TEXT NOT NULL
 )`
const exchangeTransitionTable = "witness_exchange_migration"
const exchangeTransitionSchema = `CREATE TABLE IF NOT EXISTS witness_exchange_migration (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>1),
 before_digest TEXT NOT NULL,
 after_digest TEXT NOT NULL
 )`
const dispositionTransitionTable = "witness_disposition_migration"
const compactionTransitionTable = "witness_identity_compaction"
const dispositionTransitionSchema = `CREATE TABLE IF NOT EXISTS witness_disposition_migration (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>1),
 before_digest TEXT NOT NULL,
 after_digest TEXT NOT NULL
 )`

func exactTransitionDDL(table string) (string, error) {
	switch table {
	case segmentCompactionTransitionTable:
		return segmentCompactionTransitionSchema, nil
	case segmentAuthorityTransitionTable:
		return segmentAuthorityTransitionSchema, nil
	case compactionTransitionTable:
		return compactionTransitionSchema, nil
	case dispositionTransitionTable:
		return dispositionTransitionSchema, nil
	case exchangeTransitionTable:
		return exchangeTransitionSchema, nil
	case outboxTransitionTable:
		return outboxTransitionSchema, nil
	case rolloverTransitionTable:
		return rolloverTransitionSchema, nil
	default:
		return "", ErrIdentityCompaction
	}
}
func (w *witnessOwner) beginIdentityCompaction(ctx context.Context, after string) error {
	return w.beginExactTransition(ctx, after, compactionTransitionTable)
}
func (w *witnessOwner) beginExactTransition(ctx context.Context, after, table string) error {
	ddl, e := exactTransitionDDL(table)
	if e != nil {
		return e
	}

	if w.record.State != "clean" || w.record.Revision >= 1<<63-2 || !wire.ValidBackupDigest(after) || after == w.record.Digest {
		return ErrIdentityCompaction
	}
	if e := w.validate(); e != nil {
		return e
	}
	tx, e := w.db.BeginTx(context.WithoutCancel(ctx), nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = verifyDurableSQLite(ctx, tx); e != nil {
		return e
	}
	present, e := receiptPublicationFenced(ctx, tx)
	if e != nil || !present {
		return ErrIdentityCompaction
	}
	if _, e = tx.ExecContext(ctx, ddl); e != nil {
		return e
	}
	if e = w.updateRecordTx(ctx, tx, "running", w.record.Digest); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "INSERT INTO main."+table+"(id,binding,revision,before_digest,after_digest) VALUES(1,?,?,?,?)", w.binding, w.record.Revision+1, w.record.Digest, after); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	w.record.State = "running"
	w.record.Revision++
	return w.validate()
}
func readCompactionTransition(ctx context.Context, w *witnessOwner) (string, error) {
	return readExactTransition(ctx, w, compactionTransitionTable)
}
func readExactTransition(ctx context.Context, w *witnessOwner, table string) (after string, err error) {
	if _, e := exactTransitionDDL(table); e != nil {
		return "", e
	}

	var n int
	if e := w.db.QueryRowContext(ctx, "SELECT count(*) FROM main."+table).Scan(&n); e != nil || n != 1 {
		return "", ErrIdentityCompaction
	}
	e := w.db.QueryRowContext(ctx, `SELECT CASE WHEN typeof(after_digest)='text' AND octet_length(after_digest)=64 THEN after_digest ELSE '' END FROM main.`+table+` WHERE id=1 AND typeof(binding)='text' AND binding=? AND typeof(revision)='integer' AND revision=? AND typeof(before_digest)='text' AND before_digest=?`, w.binding, w.record.Revision, w.record.Digest).Scan(&after)
	if e != nil || !wire.ValidBackupDigest(after) || after == w.record.Digest {
		return "", ErrIdentityCompaction
	}
	return after, nil
}
func (w *witnessOwner) finishIdentityCompaction(ctx context.Context, digest, after string) error {
	return w.finishExactTransition(ctx, digest, after, compactionTransitionTable)
}
func (w *witnessOwner) finishExactTransition(ctx context.Context, digest, after, table string) error {
	if _, e := exactTransitionDDL(table); e != nil {
		return e
	}

	if w.record.Revision == 1<<63-1 || !wire.ValidBackupDigest(after) || (digest != w.record.Digest && digest != after) {
		return ErrIdentityCompaction
	}
	e := w.runtimeTx(context.WithoutCancel(ctx), func(tx *sql.Tx, args []any) error {
		present, e := receiptPublicationFenced(ctx, tx)
		if e != nil || !present {
			return ErrIdentityCompaction
		}
		r, e := tx.ExecContext(ctx, `DELETE FROM main.`+table+` WHERE id=1 AND binding=? AND revision=? AND before_digest=? AND after_digest=?`, append(args, after)...)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil || n != 1 {
			return ErrIdentityCompaction
		}
		if _, e = tx.ExecContext(ctx, "DROP TABLE main."+table); e != nil {
			return e
		}
		return w.updateRecordTx(ctx, tx, "clean", digest)
	})
	if e == nil {
		w.record = wire.BackupWitnessStatus{Revision: w.record.Revision + 1, State: "clean", Digest: digest}
	}
	return e
}

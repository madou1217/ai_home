package networkidentity

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const segmentRepackPriorTable = "witness_segment_repack_prior"
const segmentRepackPriorSchema = `CREATE TABLE witness_segment_repack_prior (
 id INTEGER PRIMARY KEY CHECK(id=1),
 prior_head BLOB NOT NULL CHECK(typeof(prior_head)='blob' AND length(prior_head)<=32768),
 plan_digest TEXT NOT NULL CHECK(typeof(plan_digest)='text' AND length(plan_digest)=64)
 )`

func readSegmentRepackPrior(ctx context.Context, q schemaFenceQueryer, next segmentAuthorityHead, r wire.BackupWitnessStatus) (prior segmentAuthorityHead, plan string, err error) {
	if r.State != "running" || r.Revision <= 2 || next.RepackBase == "" || next.target().Revision != r.Revision-1 {
		return prior, "", ErrHistorySegments
	}
	var n int
	if e := q.QueryRowContext(ctx, "SELECT count(*) FROM main."+segmentRepackPriorTable).Scan(&n); e != nil || n != 1 {
		return prior, "", ErrHistorySegments
	}
	var raw []byte
	e := q.QueryRowContext(ctx, `SELECT CASE WHEN typeof(prior_head)='blob' AND length(prior_head)<=32768 THEN prior_head ELSE NULL END,CASE WHEN typeof(plan_digest)='text' AND length(plan_digest)=64 THEN plan_digest ELSE '' END FROM main.witness_segment_repack_prior WHERE id=1 AND typeof(id)='integer'`).Scan(&raw, &plan)
	if e != nil || json.Unmarshal(raw, &prior) != nil || !prior.valid() || !wire.ValidBackupDigest(plan) {
		return prior, "", ErrHistorySegments
	}
	canonical, e := json.Marshal(prior)
	if e != nil || !bytes.Equal(raw, canonical) || next.RepackFrom != prior.target().Digest || next.target().Revision <= prior.target().Revision || next.OldDirectory != prior.Primary || next.OldReplica != prior.Replica {
		return prior, "", ErrHistorySegments
	}
	base, e := next.repackRecord()
	if e != nil || base.CheckpointDigest != r.Digest {
		return prior, "", ErrHistorySegments
	}
	log, e := next.generations()
	if e != nil {
		return prior, "", e
	}
	for _, g := range log {
		if g.Source.CheckpointDigest != r.Digest {
			return prior, "", ErrHistorySegments
		}
	}
	return prior, plan, nil
}

// Repack is an explicit offline transition under the installation and
// witness leases. A concurrent SQLite writer is an error, not something
// to wait for after the caller's deadline. Pin the connection so a retry
// cannot silently select a connection with the original busy timeout.
func (w *witnessOwner) repackWitnessTx(ctx context.Context, change func(*sql.Tx) error) (committed bool, err error) {
	if e := ctx.Err(); e != nil {
		return false, e
	}
	if e := w.validate(); e != nil {
		return false, e
	}
	conn, e := w.db.Conn(ctx)
	if e != nil {
		return false, e
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if _, e = conn.ExecContext(ctx, "PRAGMA busy_timeout=0"); e != nil {
		return false, e
	}
	var timeout int
	if e = conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); e != nil || timeout != 0 {
		return false, ErrHistorySegments
	}
	tx, e := conn.BeginTx(ctx, nil)
	if e != nil {
		return false, e
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			err = errors.Join(err, e)
		}
	}()
	if e = verifyDurableSQLite(ctx, tx); e != nil {
		return false, e
	}
	if e = change(tx); e != nil {
		return false, e
	}
	if e = ctx.Err(); e != nil {
		return false, e
	}
	// If cancellation races the driver commit, any error is uncertain.
	// Only a nil Commit is a known durable transition.
	if e = tx.Commit(); e != nil {
		return false, e
	}
	return true, nil
}

func (w *witnessOwner) beginSegmentRepack(ctx context.Context, prior, next segmentAuthorityHead, plan, after string) error {
	if w.record.State != "clean" || w.record.Revision >= rolloverRevisionLimit || !prior.valid() || !next.valid() || !wire.ValidBackupDigest(plan) || !wire.ValidBackupDigest(after) || after == w.record.Digest || next.target().Revision != w.record.Revision {
		return ErrHistorySegments
	}
	running := w.record
	running.State = "running"
	running.Revision++
	committed, e := w.repackWitnessTx(ctx, func(tx *sql.Tx) error {
		present, e := receiptPublicationFenced(ctx, tx)
		if e != nil || !present {
			return ErrHistorySegments
		}
		actual, e := readSegmentAuthorityHead(ctx, tx)
		if e != nil || actual == nil || *actual != prior {
			return ErrHistorySegments
		}
		if e = rejectRepackMarker(ctx, tx); e != nil {
			return e
		}
		raw, e := json.Marshal(prior)
		if e != nil || len(raw) > 32768 {
			return ErrHistorySegments
		}
		if e = replaceSegmentHead(ctx, tx, prior, next); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, segmentRepackPriorSchema); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO main."+segmentRepackPriorTable+"(id,prior_head,plan_digest) VALUES(1,?,?)", raw, plan); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, segmentAuthorityTransitionSchema); e != nil {
			return e
		}
		if e = w.updateRecordTx(ctx, tx, "running", w.record.Digest); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO main."+segmentAuthorityTransitionTable+"(id,binding,revision,before_digest,after_digest) VALUES(1,?,?,?,?)", w.binding, w.record.Revision+1, w.record.Digest, after); e != nil {
			return e
		}
		p, d, e := readSegmentRepackPrior(ctx, tx, next, running)
		if e != nil || p != prior || d != plan {
			return ErrHistorySegments
		}
		if _, e = fencePageBudget(ctx, tx, schemaFenceWitnessLimit, 0); e != nil {
			return e
		}
		return ctx.Err()
	})
	if committed {
		w.record = running
	}
	if e != nil {
		return e
	}
	if !committed {
		return ErrHistorySegments
	}
	return w.validate()
}

func (w *witnessOwner) finishSegmentRepack(ctx context.Context, prior, next segmentAuthorityHead, plan, digest, after string) (bool, error) {
	if w.record.Revision >= 1<<63-1 || !wire.ValidBackupDigest(after) || after == w.record.Digest || (digest != w.record.Digest && digest != after) {
		return false, ErrHistorySegments
	}
	if w.record.State != "running" || w.record.Revision <= 1 {
		return false, ErrHistorySegments
	}
	committed, e := w.repackWitnessTx(ctx, func(tx *sql.Tx) error {
		args := []any{w.binding, w.record.Revision, w.record.Digest}
		var found int
		if e := tx.QueryRowContext(ctx, runningWitness, args...).Scan(&found); e != nil || found != 1 {
			return ErrHistorySegments
		}

		actual, e := readSegmentAuthorityHead(ctx, tx)
		if e != nil || actual == nil || *actual != next {
			return ErrHistorySegments
		}
		present, e := receiptPublicationFenced(ctx, tx)
		if e != nil || !present {
			return ErrHistorySegments
		}
		p, d, e := readSegmentRepackPrior(ctx, tx, next, w.record)
		if e != nil || p != prior || d != plan {
			return ErrHistorySegments
		}
		res, e := tx.ExecContext(ctx, "DELETE FROM main."+segmentAuthorityTransitionTable+" WHERE id=1 AND binding=? AND revision=? AND before_digest=? AND after_digest=?", append(args, after)...)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil || n != 1 {
			return ErrHistorySegments
		}
		if digest != after {
			if e = replaceSegmentHead(ctx, tx, next, prior); e != nil {
				return e
			}
		}
		for _, table := range []string{segmentRepackPriorTable, segmentAuthorityTransitionTable} {
			if _, e = tx.ExecContext(ctx, "DROP TABLE main."+table); e != nil {
				return e
			}
		}
		return w.updateRecordTx(ctx, tx, "clean", digest)
	})
	if committed {
		w.record = wire.BackupWitnessStatus{Revision: w.record.Revision + 1, State: "clean", Digest: digest}
	}
	return committed, e
}

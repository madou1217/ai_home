package networkidentity

import (
	"context"
	"encoding/json"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const rolloverTransitionTable = "witness_history_rollover"
const rolloverTransitionSchema = `CREATE TABLE IF NOT EXISTS witness_history_rollover (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>1),
 before_digest TEXT NOT NULL,
 after_digest TEXT NOT NULL,
 prior_revision INTEGER NOT NULL CHECK(typeof(prior_revision)='integer' AND prior_revision>0),
 prior_digest TEXT NOT NULL,
 candidate_digest TEXT NOT NULL
 )`

// The old unconditional publication trigger is restored in the SAME
// transaction as the single authorized insert and running marker.
// No committed state ever permits the legacy catalog publisher.
func (w *witnessOwner) beginRollover(ctx context.Context, prior wire.MetadataArchiveRecord, r wire.MetadataArchiveRecord, after string) error {
	if w.record.State != "clean" || w.record.Revision >= rolloverRevisionLimit || !boundedRolloverRecord(prior) || prior.Revision >= r.Revision || r.Revision != w.record.Revision || r.CheckpointDigest != w.record.Digest || !boundedRolloverRecord(r) || !wire.ValidBackupDigest(after) || after == w.record.Digest {
		return ErrHistoryRolloverPreview
	}
	if e := w.validate(); e != nil {
		return e
	}
	raw, e := json.Marshal(r)
	if e != nil {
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
		return ErrHistoryRolloverPreview
	}
	var n int
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM main.metadata_archive_catalog").Scan(&n); e != nil || n >= metadataArchiveLimit {
		return ErrHistoryRolloverPreview
	}
	if _, e = tx.ExecContext(ctx, "DROP TRIGGER main.receipt_migration_catalog_fence"); e != nil {
		return e
	}
	res, e := tx.ExecContext(ctx, `INSERT INTO main.metadata_archive_catalog(revision,record) SELECT revision,? FROM main.witness WHERE id=1 AND binding=? AND state='clean' AND revision=? AND digest=?`, raw, w.binding, r.Revision, r.CheckpointDigest)
	if e != nil {
		return e
	}
	changed, e := res.RowsAffected()
	if e != nil || changed != 1 {
		return ErrHistoryRolloverPreview
	}
	if _, e = tx.ExecContext(ctx, receiptPublicationFenceDDL); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, rolloverTransitionSchema); e != nil {
		return e
	}
	if e = w.updateRecordTx(ctx, tx, "running", w.record.Digest); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "INSERT INTO main."+rolloverTransitionTable+"(id,binding,revision,before_digest,after_digest,prior_revision,prior_digest,candidate_digest) VALUES(1,?,?,?,?,?,?,?)", w.binding, w.record.Revision+1, w.record.Digest, after, prior.Revision, prior.Digest, r.Digest); e != nil {
		return e
	}
	if _, e = fencePageBudget(ctx, tx, schemaFenceWitnessLimit, 0); e != nil {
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
func readRolloverTransition(ctx context.Context, w *witnessOwner) (string, wire.MetadataArchiveRecord, wire.MetadataArchiveRecord, error) {
	var old, next wire.MetadataArchiveRecord
	after, e := readExactTransition(ctx, w, rolloverTransitionTable)
	if e != nil {
		return "", old, next, e
	}
	var prior int64
	var priorDigest, candidateDigest string
	if e = w.db.QueryRowContext(ctx, "SELECT prior_revision,CASE WHEN typeof(prior_digest)='text' AND octet_length(prior_digest)=64 THEN prior_digest ELSE '' END,CASE WHEN typeof(candidate_digest)='text' AND octet_length(candidate_digest)=64 THEN candidate_digest ELSE '' END FROM main."+rolloverTransitionTable+" WHERE id=1 AND typeof(prior_revision)='integer'").Scan(&prior, &priorDigest, &candidateDigest); e != nil || prior <= 0 || prior >= w.record.Revision-1 {
		return "", old, next, ErrHistoryRolloverPreview
	}
	old, e = findArchive(ctx, w, prior)
	if e != nil || old.Digest != priorDigest || !wire.ValidBackupDigest(priorDigest) {
		return "", old, next, ErrHistoryRolloverPreview
	}
	next, e = findArchive(ctx, w, w.record.Revision-1)
	if e != nil || next.Digest != candidateDigest || !wire.ValidBackupDigest(candidateDigest) || next.CheckpointDigest != w.record.Digest || !boundedRolloverRecord(old) || !boundedRolloverRecord(next) {
		return "", old, next, ErrHistoryRolloverPreview
	}
	return after, old, next, nil
}

func verifyRolloverMarker(ctx context.Context, w *witnessOwner, after string, old, next wire.MetadataArchiveRecord) error {
	a, b, c, e := readRolloverTransition(ctx, w)
	if e != nil || a != after || b != old || c != next {
		return ErrHistoryRolloverPreview
	}
	return nil
}

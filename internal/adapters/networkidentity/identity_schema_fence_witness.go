package networkidentity

import (
	"context"
	"errors"
	"strings"
)

// A clean witness is not proof that every future marker statement can
// execute. Validate the shipped marker schema and empty clean-state
// markers before consuming admission. Do not initialize or repair them
// during preflight. Legacy enrolled witnesses may lack either marker table.
func verifyFenceWitnessSchema(ctx context.Context, w *witnessOwner) (err error) {
	var unsupported int
	if e := w.db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_list WHERE schema='main' AND type!='table'`).Scan(&unsupported); e != nil {
		return e
	}
	if unsupported != 0 {
		return ErrIdentitySchemaFence
	}
	if e := w.db.QueryRowContext(ctx, `SELECT count(*) FROM main.sqlite_schema WHERE (type='trigger' AND name!='receipt_migration_catalog_fence') OR
 (type='index' AND lower(tbl_name) IN ('witness','witness_admission','witness_runtime','witness_receipt_binding','witness_identity_compaction','witness_disposition_migration','witness_exchange_migration','witness_outbox_migration','witness_history_rollover','witness_segment_compaction','witness_segment_authority_transition','witness_segment_authority','witness_segment_repack_prior'))`).Scan(&unsupported); e != nil {
		return e
	}
	if unsupported != 0 {
		return ErrIdentitySchemaFence
	}
	if _, e := receiptPublicationFenced(ctx, w.db); e != nil {
		return e
	}
	expected := map[string]string{
		"witness":                        witnessSchema,
		"witness_admission":              admissionSchema,
		"witness_runtime":                runtimeCheckpointSchema,
		"witness_receipt_binding":        bindingTransitionSchema,
		"witness_identity_compaction":    compactionTransitionSchema,
		"witness_disposition_migration":  dispositionTransitionSchema,
		"witness_exchange_migration":     exchangeTransitionSchema,
		"witness_outbox_migration":       outboxTransitionSchema,
		"witness_history_rollover":       rolloverTransitionSchema,
		segmentAuthorityTransitionTable:  segmentAuthorityTransitionSchema,
		segmentCompactionTransitionTable: segmentCompactionTransitionSchema,
		segmentRepackPriorTable:          segmentRepackPriorSchema,
	}
	rows, e := w.db.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN length(sql)<=2048 THEN sql ELSE '' END
 FROM main.sqlite_schema WHERE lower(name) IN ('witness','witness_admission','witness_runtime','witness_receipt_binding','witness_identity_compaction','witness_disposition_migration','witness_exchange_migration','witness_outbox_migration','witness_history_rollover','witness_segment_authority_transition','witness_segment_compaction','witness_segment_repack_prior') LIMIT 13`)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	seen := map[string]bool{}
	for rows.Next() {
		var kind, name, target, ddl string
		if e = rows.Scan(&kind, &name, &target, &ddl); e != nil {
			return e
		}
		spec, ok := expected[name]
		canonical := strings.TrimSuffix(strings.TrimSpace(strings.Replace(spec, "CREATE TABLE IF NOT EXISTS ", "CREATE TABLE ", 1)), ";")
		if !ok || seen[name] || kind != "table" || target != name || ddl != canonical {
			return ErrIdentitySchemaFence
		}
		seen[name] = true
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if e = rows.Close(); e != nil {
		return e
	}
	if !seen["witness"] {
		return ErrIdentitySchemaFence
	}
	var n int
	if e = w.db.QueryRowContext(ctx, `SELECT count(*) FROM main.witness WHERE typeof(id)='integer' AND id=1
 AND typeof(binding)='text' AND binding=? AND typeof(revision)='integer' AND revision=?
 AND typeof(state)='text' AND state=? AND typeof(digest)='text' AND digest=?`, w.binding, w.record.Revision, w.record.State, w.record.Digest).Scan(&n); e != nil {
		return e
	}
	if n != 1 {
		return ErrIdentitySchemaFence
	}
	if e = w.db.QueryRowContext(ctx, "SELECT count(*) FROM main.witness").Scan(&n); e != nil {
		return e
	}
	if n != 1 {
		return ErrIdentitySchemaFence
	}
	// A clean fence precondition has no retained in-flight admission or
	// runtime marker. Require explicit investigation of stale markers
	// rather than silently consuming or deleting them as part of enable.
	for _, name := range []string{"witness_admission", "witness_runtime"} {
		if !seen[name] {
			continue
		}
		if e = w.db.QueryRowContext(ctx, "SELECT count(*) FROM main."+name).Scan(&n); e != nil {
			return e
		}
		if n != 0 {
			return ErrIdentitySchemaFence
		}
	}
	head, e := readSegmentAuthorityHead(ctx, w.db)
	if e != nil {
		return e
	}
	if (seen[segmentAuthorityTransitionTable] || seen[segmentCompactionTransitionTable]) && head == nil {
		return ErrHistorySegments
	}
	if seen[segmentRepackPriorTable] {
		if !seen[segmentAuthorityTransitionTable] || head == nil {
			return ErrHistorySegments
		}
		if _, _, e = readSegmentRepackPrior(ctx, w.db, *head, w.record); e != nil {
			return e
		}
	}
	markers := 0
	for _, m := range []string{compactionTransitionTable, dispositionTransitionTable, exchangeTransitionTable, outboxTransitionTable, rolloverTransitionTable, segmentAuthorityTransitionTable, segmentCompactionTransitionTable} {
		if seen[m] {
			markers++
		}
	}
	if head != nil && markers != 0 && !seen[segmentAuthorityTransitionTable] && !seen[segmentCompactionTransitionTable] {
		return ErrHistorySegments
	}
	if markers > 1 {
		return ErrIdentityCompaction
	}
	for _, marker := range []string{compactionTransitionTable, dispositionTransitionTable, exchangeTransitionTable, outboxTransitionTable, rolloverTransitionTable, segmentAuthorityTransitionTable, segmentCompactionTransitionTable} {
		if !seen[marker] {
			continue
		}
		if w.record.State != "running" {
			return ErrIdentityCompaction
		}
		if seen["witness_receipt_binding"] {
			if e = w.db.QueryRowContext(ctx, "SELECT count(*) FROM main.witness_receipt_binding").Scan(&n); e != nil || n != 0 {
				return ErrIdentityCompaction
			}
		}
		if marker == rolloverTransitionTable {
			_, _, _, e = readRolloverTransition(ctx, w)
			return e
		}
		_, e = readExactTransition(ctx, w, marker)
		return e
	}
	if w.record.State == "running" {
		if !seen["witness_receipt_binding"] {
			return ErrReceiptIndexRequired
		}
		_, e = readBindingTransition(ctx, w)
		return e
	}
	if seen["witness_receipt_binding"] {
		if e = w.db.QueryRowContext(ctx, "SELECT count(*) FROM main.witness_receipt_binding").Scan(&n); e != nil || n != 0 {
			return ErrReceiptIndexRequired
		}
	}
	return nil
}

package networkidentity

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// This is an offline, exact-checkpoint report. Unlike preview/apply it
// never classifies or copies the protected DB, including at capacity.
func HistoryRolloverCapacity(ctx context.Context, root, required, expected, replica string) (result wire.HistoryRolloverCapacity, err error) {
	if !wire.ValidBackupDigest(expected) || !filepath.IsAbs(replica) {
		return result, ErrHistoryRolloverPreview
	}
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close()) }()
		before, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest {
			return ErrHistoryRolloverPreview
		}
		b, e := bindingFromImage(ctx, source)
		if e != nil || b == nil || b.SegmentedHistory || !b.MigratedOutbox {
			return ErrHistoryRolloverPreview
		}
		if e = checkReceiptPublicationPolicy(ctx, w.witnessOwner, b); e != nil {
			return e
		}
		record, e := findArchive(ctx, w.witnessOwner, b.Revision)
		if e != nil || record.Digest != b.Digest {
			return ErrHistoryRolloverPreview
		}
		catalog, e := archiveCatalog(ctx, w.witnessOwner)
		if e != nil {
			return e
		}
		// Over-budget predecessors still need an actionable capacity report.
		// Never load an oversized index here; verify exact trusted bytes only
		// and explicitly withhold the full logical reconciliation assertion.
		bounded := boundedRolloverRecord(record) && before.IdentityBytes <= compactionIdentityLimit && before.IdentityBytes+before.MailboxBytes <= compactionCombinedLimit
		var idx *receiptIndex
		if bounded {
			cfg := ReceiptIndexConfig{Directory: b.Directory, Revision: b.Revision}
			idx, e = loadReceiptIndex(ctx, root, w.witnessOwner, cfg)
			if e != nil {
				return e
			}
			if !matchesReceiptBinding(b, &cfg, idx) {
				return ErrHistoryRolloverPreview
			}
		}
		pair, e := openMigrationReplicaPair(ctx, root, w.witnessOwner, *b, replica)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, pair.close()) }()
		if e = pair.verify(ctx); e != nil {
			return e
		}
		if bounded {
			if e = idx.reconcile(ctx, source); e != nil {
				return e
			}
		}
		var total int64
		for _, r := range catalog {
			total += r.Bytes
		}
		var rows int64
		for _, n := range record.Counts {
			rows += n
		}
		peak := func(m map[string]int64) int64 {
			var n int64
			for _, v := range m {
				n = max(n, v)
			}
			return n
		}
		var by [5]map[string]int64
		for i := range by {
			by[i] = make(map[string]int64)
		}
		if bounded {
			for k := range idx.history.disposition {
				by[0][k[0]]++
			}
			for k := range idx.history.exchange {
				by[1][k[0]]++
			}
			for k := range idx.history.confirmed {
				by[2][k[0]]++
			}
			for k := range idx.entries {
				by[3][k.sender]++
			}
			for k := range idx.history.outbox {
				by[4][k[0]]++
			}
		}
		wi, e := w.image.Stat()
		if e != nil {
			return e
		}
		result = wire.HistoryRolloverCapacity{Reconciled: bounded, CheckpointDigest: before.Digest, BoundRevision: b.Revision, BoundDigest: b.Digest, Counts: record.Counts, RegisteredArchiveBytes: total, WitnessWriteReserveBytes: 64 << 10, Warnings: []string{}}
		metric := func(name string, used, limit int64) {
			result.Metrics = append(result.Metrics, wire.CapacityMetric{Name: name, Used: used, Limit: limit})
			if used >= limit {
				result.Warnings = append(result.Warnings, name+":limit_reached")
			} else if used*5 >= limit*4 {
				result.Warnings = append(result.Warnings, name+":at_least_80_percent")
			}
		}
		metric("cumulative_archive_bytes", record.Bytes, rolloverByteLimit)
		metric("cumulative_rows", rows, rolloverRowLimit)
		metric("catalog_entries", int64(len(catalog)), metadataArchiveLimit)
		metric("witness_file_bytes", wi.Size(), schemaFenceWitnessLimit)
		metric("witness_rollover_preflight_bytes", wi.Size(), schemaFenceWitnessLimit-(64<<10))
		metric("identity_file_bytes", before.IdentityBytes, compactionIdentityLimit)
		metric("protected_combined_bytes", before.IdentityBytes+before.MailboxBytes, compactionCombinedLimit)
		names := [5]string{"disposition", "exchange", "confirmed", "receipt", "outbox"}
		totals := [5]int64{dispositionArchiveTotal, exchangeArchiveTotal, exchangeArchiveTotal, receiptArchiveTotal, outboxArchiveTotal}
		per := [5]int64{dispositionArchivePerIssuer, exchangeArchivePerPeer, exchangeArchivePerPeer, receiptArchivePerSender, outboxArchivePerIssuer}
		for i, name := range names {
			metric(name+"_archive_rows", record.Counts[i], totals[i])
			if bounded {
				metric(name+"_archive_peak_principal", peak(by[i]), per[i])
			}
		}
		if !bounded {
			result.Warnings = append(result.Warnings, "rollover_inputs:over_budget_reconciliation_not_performed")
		}
		if w.record.Revision >= rolloverRevisionLimit {
			result.Warnings = append(result.Warnings, "witness_revision:limit_reached")
		}
		if e = pair.verify(ctx); e != nil {
			return e
		}
		checked, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || checked != before {
			return ErrHistoryRolloverPreview
		}
		return ctx.Err()
	})
	if err != nil {
		result = wire.HistoryRolloverCapacity{}
	}
	return result, err
}

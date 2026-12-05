package networkidentity

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// Keep both directory leases throughout maintenance. For a write, keep all
// verified, synchronized file descriptors until the independent witness is
// finalized. The old monolith is not consulted by v10 maintenance.
func openSegmentMaintenance(ctx context.Context, root string, w *witnessOwner, source *os.File, durable bool) (h segmentAuthorityHead, proof fenceIdentityProof, pair *segmentAuthorityPair, idx *receiptIndex, err error) {
	fenced, p, e := inspectFenceImage(ctx, source)
	if e != nil || !fenced {
		return h, proof, nil, nil, ErrHistorySegments
	}
	b, e := bindingFromImage(ctx, source)
	if e != nil || b == nil || !b.SegmentedHistory || b.Revision >= w.record.Revision {
		return h, proof, nil, nil, ErrHistorySegments
	}
	if e = checkReceiptPublicationPolicy(ctx, w, b); e != nil {
		return h, proof, nil, nil, e
	}
	actual, e := readSegmentAuthorityHead(ctx, w.db)
	if e != nil || actual == nil || actual.target() != *b {
		return h, proof, nil, nil, ErrHistorySegments
	}
	q, e := openSegmentAuthorityPair(ctx, root, w, *actual)
	if e != nil {
		return h, proof, nil, nil, e
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, q.close())
		}
	}()
	index, e := q.load(ctx, w, *actual, durable)
	if e != nil {
		return h, proof, nil, nil, e
	}
	return *actual, p, q, index, nil
}

func (p *segmentAuthorityPair) memberCounts() (n [2]int64) {
	for i := range n {
		n[i] = int64(p.verifiedMembers[i])
		for _, c := range p.children {
			n[i] += int64(c.verifiedMembers[i])
		}
	}
	return n
}

// Capacity is an exact, read-only report. It never promotes the witness,
// creates candidate files, classifies records or consumes runtime admission.
func SegmentAuthorityCapacity(ctx context.Context, root, required, expected string) (result wire.HistoryRolloverCapacity, err error) {
	if !wire.ValidBackupDigest(expected) {
		return result, ErrHistorySegments
	}
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close()) }()
		before, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest {
			return ErrHistorySegments
		}
		h, _, pair, idx, e := openSegmentMaintenance(ctx, root, w.witnessOwner, source, false)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, pair.close()) }()
		bounded := before.IdentityBytes <= compactionIdentityLimit && before.IdentityBytes+before.MailboxBytes <= compactionCombinedLimit
		if bounded {
			if e = idx.reconcile(ctx, source); e != nil {
				return e
			}
		}
		log, e := h.generations()
		if e != nil {
			return e
		}
		counts := pair.record.Counts
		size := pair.record.Bytes
		var appendedBytes int64
		for _, g := range log {
			size += g.Source.Bytes
			appendedBytes += g.Source.Bytes
			for i, n := range g.Source.Counts {
				counts[i] += n
			}
		}
		catalog, e := archiveCatalog(ctx, w.witnessOwner)
		if e != nil {
			return e
		}
		registered := appendedBytes
		for _, r := range catalog {
			registered += r.Bytes
		}
		raw, e := json.Marshal(h)
		if e != nil {
			return e
		}
		wi, e := w.image.Stat()
		if e != nil {
			return e
		}
		result = wire.HistoryRolloverCapacity{Reconciled: bounded, CheckpointDigest: before.Digest, BoundRevision: h.target().Revision, BoundDigest: h.target().Digest, Counts: counts, RegisteredArchiveBytes: registered, WitnessWriteReserveBytes: 512 << 10, Warnings: []string{}}
		metric := func(name string, used, limit int64) {
			result.Metrics = append(result.Metrics, wire.CapacityMetric{Name: name, Used: used, Limit: limit})
			if used >= limit {
				result.Warnings = append(result.Warnings, name+":limit_reached")
			} else if used >= limit-limit/5 {
				result.Warnings = append(result.Warnings, name+":at_least_80_percent")
			}
		}
		var rows int64
		for _, n := range counts {
			rows += n
		}
		metric("cumulative_archive_bytes", size, segmentAppendTotalBytes)
		metric("cumulative_rows", rows, segmentAppendTotalRows)
		metric("generation_count", int64(len(log)+1), segmentAppendGenerationLimit)
		members := pair.memberCounts()
		metric("primary_pinned_members", members[0], segmentAppendPinnedLimit)
		metric("replica_pinned_members", members[1], segmentAppendPinnedLimit)
		metric("append_log_bytes", int64(len(h.AppendLog)), segmentDirectoryLogBytes)
		metric("authority_head_bytes", int64(len(raw)), 32768)
		metric("legacy_catalog_entries", int64(len(catalog)), metadataArchiveLimit)
		metric("witness_file_bytes", wi.Size(), schemaFenceWitnessLimit)
		metric("witness_preflight_bytes", wi.Size(), schemaFenceWitnessLimit-(512<<10))
		metric("identity_file_bytes", before.IdentityBytes, compactionIdentityLimit)
		metric("protected_combined_bytes", before.IdentityBytes+before.MailboxBytes, compactionCombinedLimit)
		var by [5]map[string]int64
		for i := range by {
			by[i] = make(map[string]int64)
		}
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
		for i, name := range []string{"disposition", "exchange", "confirmed", "receipt", "outbox"} {
			var peak int64
			for _, n := range by[i] {
				peak = max(peak, n)
			}
			metric(name+"_archive_peak_principal", peak, segmentAppendPrincipalLimit)
		}
		if !bounded {
			result.Warnings = append(result.Warnings, "protected_input:over_budget_reconciliation_not_performed")
		}
		if w.record.Revision >= rolloverRevisionLimit {
			result.Warnings = append(result.Warnings, "witness_revision:limit_reached")
		}
		if bounded {
			page, free, e := compactionPageStats(ctx, source)
			if e != nil {
				return e
			}
			result.Metrics = append(result.Metrics, wire.CapacityMetric{Name: "identity_freelist_bytes", Used: page * free, Limit: before.IdentityBytes})
		}
		checked, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		return ctx.Err()
	})
	if err != nil {
		result = wire.HistoryRolloverCapacity{}
	}
	return result, err
}

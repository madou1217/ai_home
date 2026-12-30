package networkidentity

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
)

// Build one GLOBAL locator stream from all actually selected generations.
// Each original archive is independently parsed and indexed using the legacy
// codec. Only generation is changed in the new locator domain. Sorting uses
// <=2048 entries per batch and the existing authenticated two-way merge;
// duplicates are errors, including equal original rows at different locations.
func buildHierarchicalRootExpected(ctx context.Context, scratch, binding string, pair *segmentAuthorityPair, head segmentAuthorityHead, side int) (result *runtimeHistoryDisk, err error) {
	log, e := head.generations()
	if e != nil || len(log)+1 > segmentAppendGenerationLimit {
		return nil, errors.Join(ErrClipboardHierarchicalRoot, e)
	}
	global := hierarchicalIndexBuilder{sort: streamingGeneration{ctx: ctx, root: scratch}, part: 1}
	defer func() {
		err = errors.Join(err, global.sort.close(), ctx.Err())
		if err != nil && result != nil {
			err = errors.Join(err, result.close())
			result = nil
		}
	}()
	for generation := 0; generation <= len(log); generation++ {
		selected := pair
		if generation > 0 {
			selected = pair.child(log[generation-1].Source)
		}
		local, _, e := buildHierarchicalLocatorRun(ctx, selected, side, binding)
		if e != nil {
			return nil, e
		}
		e = func() (err error) {
			defer func() { err = errors.Join(err, local.close()) }()
			for i := int64(0); i < local.count; i++ {
				key, payload, e := local.read(ctx, i)
				if e != nil {
					return e
				}
				row, e := hierarchicalLocatorRow(payload)
				if e != nil || row.Generation != 1 {
					return errors.Join(ErrClipboardHierarchicalIntegrity, e)
				}
				row.Generation = int64(generation + 1)
				if !row.valid() {
					return ErrClipboardHierarchicalFormat
				}
				if global.sort.rows == nil {
					global.sort.rows = make([]streamingRuntimeRow, 0, streamingGenerationRows)
				}
				global.sort.rows = append(global.sort.rows, streamingRuntimeRow{key, hierarchicalLocatorPayload(row)})
				global.sort.inputRows++
				if global.sort.inputRows == streamingGenerationRows {
					if e = global.sort.flush(); e != nil {
						return e
					}
				}
			}
			return ctx.Err()
		}()
		if e != nil {
			return nil, e
		}
	}
	return global.finish()
}

func writeHierarchicalRootIndexes(ctx context.Context, binding string, run *runtimeHistoryDisk, store *hierarchicalRootStore) (roots [7]ClipboardHierarchicalRef, counts [7]int64, err error) {
	var position int64
	for laneID, lane := range clipboardHierarchicalLanes {
		branches := make([]ClipboardHierarchicalBranch, 0, 1)
		var lower *string
		for {
			entries := make([]ClipboardHierarchicalIndexEntry, 0, streamingGenerationRows)
			for len(entries) < streamingGenerationRows && position < run.count {
				key, payload, e := run.read(ctx, position)
				if e != nil {
					return roots, counts, e
				}
				if int(key[0]) != laneID+1 {
					break
				}
				row, e := hierarchicalLocatorRow(payload)
				if e != nil {
					return roots, counts, e
				}
				entries = append(entries, ClipboardHierarchicalIndexEntry{hex.EncodeToString(key[:]), row})
				position++
				counts[laneID]++
			}
			var upper *string
			if position < run.count {
				key, _, e := run.read(ctx, position)
				if e != nil || int(key[0]) < laneID+1 {
					return roots, counts, errors.Join(ErrClipboardHierarchicalIntegrity, e)
				}
				if int(key[0]) == laneID+1 {
					s := hex.EncodeToString(key[:])
					upper = &s
				}
			}
			header := ClipboardHierarchicalShardHeader{clipboardHierarchicalFormat + "/index-shard", binding, lane, lower, upper, int64(len(entries))}
			raw, ref, e := EncodeClipboardHierarchicalShard(header, entries)
			if e != nil {
				return roots, counts, e
			}
			if e = store.put(ctx, raw, ref); e != nil {
				return roots, counts, e
			}
			branches = append(branches, ClipboardHierarchicalBranch{Upper: upper, Child: ref})
			// The initial bounded import does not silently grow the existing
			// page or object budget. A larger executable envelope is separate.
			if len(branches) > clipboardHierarchicalFanout {
				return roots, counts, ErrClipboardHierarchicalLimit
			}
			if upper == nil {
				break
			}
			lower = upper
		}
		page := ClipboardHierarchicalPage{Binding: binding, Lane: lane, Branches: branches}
		raw, ref, e := EncodeClipboardHierarchicalPage(page)
		if e != nil {
			return roots, counts, e
		}
		if e = store.put(ctx, raw, ref); e != nil {
			return roots, counts, e
		}
		roots[laneID] = ref
	}
	if position != run.count {
		return roots, counts, ErrClipboardHierarchicalIntegrity
	}
	return roots, counts, ctx.Err()
}

func hierarchicalRootTotals(seal hierarchicalStageSeal, records [7]int64, rawBytes, outboxHigh, provenance int64) (ClipboardHierarchicalRootTotals, error) {
	t := ClipboardHierarchicalRootTotals{Counts: seal.Counts, Generations: int64(len(seal.Units)), Epochs: 1, RawArchiveBytes: rawBytes, OutboxHigh: outboxHigh, ProvenanceItems: provenance}
	for i, n := range records {
		t.IndexRecords[i] = strconv.FormatInt(n, 10)
		if i < 5 {
			want, e := hierarchicalRootDecimal(seal.Counts[i])
			if e != nil || want != n || n > segmentAppendTotalRows-t.UniqueRows {
				return t, ErrClipboardHierarchicalIntegrity
			}
			t.UniqueRows += n
		}
	}
	if !t.valid() {
		return t, ErrClipboardHierarchicalIntegrity
	}
	return t, nil
}

// F2 independently parses candidate archive bytes, not persistent indexes or
// the source's cached projection. The legacy verifier checks headers, all LF
// bytes, complete archive digest, per-part digests/line counts and re-splitting.
func buildHierarchicalRootCandidateExpected(ctx context.Context, g *hierarchicalRootGraph) (result *runtimeHistoryDisk, err error) {
	global := hierarchicalIndexBuilder{sort: streamingGeneration{ctx: ctx, root: g.store.dirs[g.side].path}, part: 1}
	defer func() {
		err = errors.Join(err, global.sort.close(), ctx.Err())
		if err != nil && result != nil {
			err = errors.Join(err, result.close())
			result = nil
		}
	}()
	for generation, unit := range g.units {
		e := func() (err error) {
			dir := g.store.dirs[g.side]
			builder := hierarchicalIndexBuilder{sort: streamingGeneration{ctx: ctx, root: dir.path}}
			defer func() { err = errors.Join(err, builder.sort.close()) }()
			index, e := newSegmentDiskIndex(ctx, dir.path, unit.archive.LegacySource)
			if e != nil {
				return e
			}
			defer func() { err = errors.Join(err, index.file.Close()) }()
			parser := &archiveLookupParser{ctx: ctx, binding: g.root.Binding, record: unit.archive.LegacySource, key: archiveLookupKey{kind: 3}, diskIndex: index, rowSink: builder.add}
			ordinal := 0
			read := func(ctx context.Context, d *archiveDirectory, path string, limit int64) ([]byte, error) {
				ref := unit.archive.Manifest
				if path != segmentManifestFilename(d, unit.archive.LegacySource.Revision) {
					ordinal++
					if ordinal > len(unit.parts) || path != segmentFilename(d, unit.archive.LegacySource.Revision, ordinal) {
						return nil, ErrClipboardHierarchicalIntegrity
					}
					ref = unit.parts[ordinal-1]
				}
				if ref.ByteLength > limit {
					return nil, ErrClipboardHierarchicalLimit
				}
				raw, e := g.store.readSide(ctx, ref, g.side)
				if e != nil {
					return nil, e
				}
				if ref.Kind == "legacy-part" {
					if e = builder.beginPart(ordinal, raw); e != nil {
						return nil, e
					}
				}
				return raw, nil
			}
			if _, e = verifyHistorySegmentsUsingReader(ctx, dir, g.root.Binding, unit.archive.LegacySource, parser, read); e != nil {
				return e
			}
			local, e := builder.finish()
			if e != nil {
				return e
			}
			defer func() { err = errors.Join(err, local.close()) }()
			for i := int64(0); i < local.count; i++ {
				key, payload, e := local.read(ctx, i)
				if e != nil {
					return e
				}
				row, e := hierarchicalLocatorRow(payload)
				if e != nil || row.Generation != 1 {
					return errors.Join(ErrClipboardHierarchicalIntegrity, e)
				}
				row.Generation = int64(generation + 1)
				if global.sort.rows == nil {
					global.sort.rows = make([]streamingRuntimeRow, 0, streamingGenerationRows)
				}
				global.sort.rows = append(global.sort.rows, streamingRuntimeRow{key, hierarchicalLocatorPayload(row)})
				global.sort.inputRows++
				if global.sort.inputRows == streamingGenerationRows {
					if e = global.sort.flush(); e != nil {
						return e
					}
				}
			}
			return ctx.Err()
		}()
		if e != nil {
			return nil, e
		}
	}
	return global.finish()
}

func findHierarchicalRootExpected(ctx context.Context, run *runtimeHistoryDisk, key segmentIndexKey) (ClipboardHierarchicalRowRef, error) {
	lo, hi := int64(0), run.count
	for lo < hi {
		mid := lo + (hi-lo)/2
		k, payload, e := run.read(ctx, mid)
		if e != nil {
			return ClipboardHierarchicalRowRef{}, e
		}
		comparison := bytes.Compare(k[:], key[:])
		if comparison == 0 {
			return hierarchicalLocatorRow(payload)
		}
		if comparison < 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return ClipboardHierarchicalRowRef{}, ErrClipboardHierarchicalIntegrity
}

// F3 compares the actual A shard stream against independently derived E
// streams from both the source and candidate. F4's joins use that verified
// global stream, never a provenance object or a self-described row count.
func verifyHierarchicalRootIndexes(ctx context.Context, g *hierarchicalRootGraph, expectedSource, expectedCandidate *runtimeHistoryDisk, sourcePair *segmentAuthorityPair, head segmentAuthorityHead) (counts [7]int64, high int64, err error) {
	var position int64
	for lane, name := range clipboardHierarchicalLanes {
		it, e := g.store.iterator(ctx, g.side, g.root.Indexes.lanes()[lane], g.root.Binding, name)
		if e != nil {
			return counts, high, e
		}
		var principal string
		var principalCount int64
		for {
			leaf, e := it.Next()
			if e == io.EOF {
				if !it.Stats().Complete {
					return counts, high, ErrClipboardHierarchicalIntegrity
				}
				break
			}
			if e != nil {
				return counts, high, e
			}
			raw, e := g.store.readSide(ctx, leaf.Reference, g.side)
			if e != nil {
				return counts, high, e
			}
			e = ScanClipboardHierarchicalShard(ctx, raw, leaf.Reference, g.root.Binding, name, leaf.Lower, leaf.Upper, func(entry ClipboardHierarchicalIndexEntry) error {
				if position >= expectedSource.count || position >= expectedCandidate.count {
					return ErrClipboardHierarchicalIntegrity
				}
				key, payload, e := expectedSource.read(ctx, position)
				if e != nil {
					return e
				}
				otherKey, otherPayload, e := expectedCandidate.read(ctx, position)
				if e != nil || key != otherKey || payload != otherPayload || hex.EncodeToString(key[:]) != entry.Key || payload != hierarchicalLocatorPayload(entry.Row) {
					return errors.Join(ErrClipboardHierarchicalIntegrity, e)
				}
				candidateRaw, e := g.row(ctx, entry.Row)
				if e != nil {
					return e
				}
				sourceRaw, e := hierarchicalRootSourceRow(ctx, sourcePair, head, 1-g.side, entry.Row)
				if e != nil || !bytes.Equal(candidateRaw, sourceRaw) {
					return errors.Join(ErrClipboardHierarchicalIntegrity, e)
				}
				kind, values, e := decodeHierarchicalRootRow(candidateRaw)
				if e != nil {
					return e
				}
				derivedKey, e := hierarchicalRootRowKey(kind, lane, values)
				if e != nil || derivedKey != key {
					return errors.Join(ErrClipboardHierarchicalIntegrity, e)
				}
				if lane < 5 {
					node := values[0].(string)
					if node != principal {
						principal, principalCount = node, 0
					}
					limit, e := hierarchicalRootDecimal(g.store.policy.Caps.MaxPrincipalRows[lane])
					if e != nil || principalCount >= limit {
						return ErrClipboardHierarchicalLimit
					}
					principalCount++
				}
				if kind == 2 {
					parentKey, e := makeSegmentIndexKey(1, values[0].(string), values[1].(string))
					if e != nil {
						return e
					}
					parent, e := findHierarchicalRootExpected(ctx, expectedCandidate, parentKey)
					if e != nil {
						return e
					}
					parentRaw, e := g.row(ctx, parent)
					if e != nil {
						return e
					}
					parentKind, parentValues, e := decodeHierarchicalRootRow(parentRaw)
					if e != nil || parentKind != 1 || parentValues[0] != values[0] || parentValues[1] != values[1] || parentValues[2].(int64) != 0 {
						return errors.Join(ErrClipboardHierarchicalIntegrity, e)
					}
				}
				if kind == 4 {
					seq := values[2].(int64)
					for _, auxiliary := range []segmentIndexKey{runtimeSeqKey(seq), runtimePageKey(values[0].(string), seq)} {
						ref, e := findHierarchicalRootExpected(ctx, expectedCandidate, auxiliary)
						if e != nil || ref != entry.Row {
							return errors.Join(ErrClipboardHierarchicalIntegrity, e)
						}
					}
					if seq > high {
						high = seq
					}
				}
				position++
				counts[lane]++
				return nil
			})
			if e != nil {
				return counts, high, e
			}
		}
	}
	if position != expectedSource.count || position != expectedCandidate.count {
		return counts, high, ErrClipboardHierarchicalIntegrity
	}
	for lane, n := range counts {
		if strconv.FormatInt(n, 10) != g.root.Totals.IndexRecords[lane] {
			return counts, high, ErrClipboardHierarchicalIntegrity
		}
	}
	if high != g.root.Totals.OutboxHigh {
		return counts, high, ErrClipboardHierarchicalIntegrity
	}
	return counts, high, ctx.Err()
}

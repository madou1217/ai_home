package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strconv"
)

// This slice derives locator runs from one registered legacy archive only.
// Unit=1 is local to this audit, NOT a newly admitted authority generation.
// The generic private sorter is shared with W6, but payloads retain complete
// locators rather than projecting away the original historical fields.
type hierarchicalIndexBuilder struct {
	sort   streamingGeneration
	part   int64
	data   []byte
	offset int64
}

func (b *hierarchicalIndexBuilder) beginPart(ordinal int, raw []byte) error {
	if int64(ordinal) != b.part+1 || b.offset != int64(len(b.data)) {
		return ErrHistorySegments
	}
	b.part = int64(ordinal)
	b.data = raw
	b.offset = 0
	if ordinal == 1 {
		n := bytes.IndexByte(raw, '\n')
		if n < 0 {
			return ErrHistorySegments
		}
		b.offset = int64(n + 1) // parser independently validates the exact header
	}
	return nil
}

func (b *hierarchicalIndexBuilder) add(kind int, v []any, raw []byte) error {
	if kind < 0 || kind >= 5 || b.part <= 0 {
		return ErrHistorySegments
	}
	length := int64(len(raw) + 1)
	if b.offset < 0 || length > int64(len(b.data))-b.offset || b.data[b.offset+length-1] != '\n' || !bytes.Equal(b.data[b.offset:b.offset+length-1], raw) {
		return ErrHistorySegments
	}
	sum := sha256.Sum256(raw)
	row := ClipboardHierarchicalRowRef{1, b.part, b.offset, length, hex.EncodeToString(sum[:])}
	if !row.valid() {
		return ErrClipboardHierarchicalFormat
	}
	payload := hierarchicalLocatorPayload(row)
	node := v[0].(string)
	var id string
	if kind == 0 {
		id = strconv.FormatInt(v[1].(int64), 10)
	} else {
		id = v[1].(string)
	}
	key, e := makeSegmentIndexKey(kind, node, id)
	if e != nil {
		return e
	}
	if b.sort.rows == nil {
		b.sort.rows = make([]streamingRuntimeRow, 0, streamingGenerationRows*3)
	}
	b.sort.rows = append(b.sort.rows, streamingRuntimeRow{key, payload})
	if kind == 4 {
		seq := v[2].(int64)
		b.sort.rows = append(b.sort.rows, streamingRuntimeRow{runtimeSeqKey(seq), payload}, streamingRuntimeRow{runtimePageKey(node, seq), payload})
	}
	b.offset += length
	b.sort.inputRows++
	if b.sort.inputRows == streamingGenerationRows {
		return b.sort.flush()
	}
	return b.sort.ctx.Err()
}

func (b *hierarchicalIndexBuilder) finish() (result *runtimeHistoryDisk, err error) {
	if b.part == 0 || b.offset != int64(len(b.data)) {
		return nil, ErrHistorySegments
	}
	if e := b.sort.flush(); e != nil {
		return nil, e
	}
	defer func() {
		if err != nil && result != nil {
			err = errors.Join(err, result.close())
			result = nil
		}
	}()
	for i, run := range b.sort.levels {
		if run == nil {
			continue
		}
		b.sort.levels[i] = nil
		if result == nil {
			result = run
			continue
		}
		merged, e := mergeStreamingRuntimePair(b.sort.ctx, b.sort.root, result, run)
		closeErr := errors.Join(result.close(), run.close())
		result = merged
		if e != nil || closeErr != nil {
			return result, errors.Join(e, closeErr)
		}
	}
	if result == nil {
		result, err = newStreamingRuntimeRun(b.sort.root)
	}
	return result, err
}

// All new objects in this audit are disposable and process-owned. There is no
// installed object namespace, cache reuse, format registration or root switch.
// References bind bytes; offsets/names below are private selectors, not trust.
type hierarchicalAuditObjects struct {
	file    *os.File
	end     int64
	objects map[ClipboardHierarchicalRef]int64
}

func newHierarchicalAuditObjects(root string) (*hierarchicalAuditObjects, error) {
	f, e := CreatePrivateSpool(root)
	if e != nil {
		return nil, e
	}
	return &hierarchicalAuditObjects{file: f, objects: make(map[ClipboardHierarchicalRef]int64)}, nil
}
func (s *hierarchicalAuditObjects) put(ctx context.Context, raw []byte, ref ClipboardHierarchicalRef) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if !clipboardHierarchicalValidRef(ref, ref.Kind) || int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(ref.Kind, raw) != ref.ObjectDigest {
		return ErrClipboardHierarchicalIntegrity
	}
	if _, exists := s.objects[ref]; exists {
		return ErrClipboardHierarchicalIntegrity
	}
	// Single legacy archive: <=65536 source rows, <=3 entries/row, batches
	// <=2048 plus seven empty lanes and seven directory roots fit 128 refs.
	if len(s.objects) >= 128 || ref.ByteLength > runtimeDiskMaxBytes-s.end {
		return ErrClipboardHierarchicalLimit
	}
	n, e := s.file.WriteAt(raw, s.end)
	if e != nil {
		return e
	}
	if n != len(raw) {
		return io.ErrShortWrite
	}
	s.objects[ref] = s.end
	s.end += ref.ByteLength
	return nil
}
func (s *hierarchicalAuditObjects) open(ctx context.Context, ref ClipboardHierarchicalRef) (io.ReadCloser, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	off, ok := s.objects[ref]
	if !ok || !clipboardHierarchicalValidRef(ref, ref.Kind) {
		return nil, ErrClipboardHierarchicalIntegrity
	}
	return io.NopCloser(io.NewSectionReader(s.file, off, ref.ByteLength)), nil
}
func (s *hierarchicalAuditObjects) read(ctx context.Context, ref ClipboardHierarchicalRef) (raw []byte, err error) {
	r, e := s.open(ctx, ref)
	if e != nil {
		return nil, e
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	raw = make([]byte, int(ref.ByteLength))
	err = clipboardHierarchicalReadFull(ctx, r, raw)
	return raw, err
}

func buildHierarchicalAuditObjects(ctx context.Context, binding string, run *runtimeHistoryDisk, objects *hierarchicalAuditObjects) (roots [7]ClipboardHierarchicalRef, err error) {
	var position int64
	for laneID, lane := range clipboardHierarchicalLanes {
		var branches []ClipboardHierarchicalBranch
		var lower *string
		for {
			entries := make([]ClipboardHierarchicalIndexEntry, 0, streamingGenerationRows)
			for len(entries) < streamingGenerationRows && position < run.count {
				k, p, e := run.read(ctx, position)
				if e != nil {
					return roots, e
				}
				if int(k[0]) != laneID+1 {
					break
				}
				row, e := hierarchicalLocatorRow(p)
				if e != nil {
					return roots, e
				}
				entries = append(entries, ClipboardHierarchicalIndexEntry{hex.EncodeToString(k[:]), row})
				position++
			}
			var upper *string
			if position < run.count {
				k, _, e := run.read(ctx, position)
				if e != nil {
					return roots, e
				}
				if int(k[0]) < laneID+1 {
					return roots, ErrClipboardHierarchicalIntegrity
				}
				if int(k[0]) == laneID+1 {
					v := hex.EncodeToString(k[:])
					upper = &v
				}
			}
			header := ClipboardHierarchicalShardHeader{clipboardHierarchicalFormat + "/index-shard", binding, lane, lower, upper, int64(len(entries))}
			raw, ref, e := EncodeClipboardHierarchicalShard(header, entries)
			if e != nil {
				return roots, e
			}
			if e = objects.put(ctx, raw, ref); e != nil {
				return roots, e
			}
			branches = append(branches, ClipboardHierarchicalBranch{Upper: upper, Child: ref})
			if len(branches) > clipboardHierarchicalFanout {
				return roots, ErrClipboardHierarchicalLimit
			}
			if upper == nil {
				break
			}
			lower = upper
		}
		page := ClipboardHierarchicalPage{Binding: binding, Lane: lane, Branches: branches}
		raw, ref, e := EncodeClipboardHierarchicalPage(page)
		if e != nil {
			return roots, e
		}
		if e = objects.put(ctx, raw, ref); e != nil {
			return roots, e
		}
		roots[laneID] = ref
	}
	if position != run.count {
		return roots, ErrClipboardHierarchicalIntegrity
	}
	return roots, ctx.Err()
}

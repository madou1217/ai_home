package networkidentity

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"github.com/madou1217/ai_home/core/network"
	"hash/maphash"
	"io"
	"os"
	"strconv"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// Fixed-width private scratch hash table. Only the verified parser can
// populate it, never a supplied database or a previous cached index.
// Keep the load <= 1/2; bound probes and fail closed, even on collision.
// The file is unlink-on-open / delete-on-close, not a published authority.
const segmentIndexSlotBytes = 144
const segmentIndexKeyBytes = 104 // type + 71 byte node + 32 byte ID
const segmentIndexMaxBytes int64 = 640 << 20
const segmentIndexProbeLimit = 128
const segmentLookupBatchLimit = 128

type segmentDiskIndex struct {
	file  *os.File
	seed  maphash.Seed
	slots uint64
	ctx   context.Context
}
type segmentIndexKey [segmentIndexKeyBytes]byte
type segmentIndexSlot [segmentIndexSlotBytes]byte

func newSegmentDiskIndex(ctx context.Context, dir string, r wire.MetadataArchiveRecord) (s *segmentDiskIndex, err error) {
	if !validArchiveRecord(r) {
		return nil, ErrHistorySegments
	}
	// At most one extra counter per outbox row; all other rows use one slot.
	n := r.Counts[4]
	for _, v := range r.Counts {
		n += v
	}
	slots := uint64(2)
	for slots < uint64(2*n) {
		slots *= 2
	}
	size := int64(slots) * segmentIndexSlotBytes
	if size > segmentIndexMaxBytes {
		return nil, ErrHistorySegments
	}
	f, e := CreatePrivateSpool(dir)
	if e != nil {
		return nil, e
	}
	defer func() {
		if s == nil {
			err = errors.Join(err, f.Close())
		}
	}()
	// The existing spool API creates an exclusive private unlink-on-open
	// (Unix) or delete-on-close (Windows) handle; linked-file validators
	// intentionally reject its Unix link count of zero.
	if e = f.Truncate(size); e != nil {
		return nil, e
	}
	return &segmentDiskIndex{f, maphash.MakeSeed(), slots, ctx}, nil
}
func makeSegmentIndexKey(kind int, node, id string) (segmentIndexKey, error) {
	var k segmentIndexKey
	if kind < 0 || kind > 5 || len(node) != 71 || !network.ValidNodeID(network.NodeID(node)) || len(id) > 32 || strings.IndexByte(id, 0) >= 0 {
		return k, ErrHistorySegments
	}
	if kind == 5 {
		if id != "" {
			return k, ErrHistorySegments
		}
	} else {
		if _, e := newArchiveLookupKey(metadataQueries[kind].name, node, id); e != nil {
			return k, e
		}
	}
	k[0] = byte(kind + 1)
	copy(k[1:72], node)
	copy(k[72:], id)
	return k, nil
}
func (s *segmentDiskIndex) find(k segmentIndexKey) (slot segmentIndexSlot, offset int64, found bool, err error) {
	start := maphash.Bytes(s.seed, k[:]) & (s.slots - 1)
	for i := uint64(0); i < min(s.slots, segmentIndexProbeLimit); i++ {
		if e := s.ctx.Err(); e != nil {
			return slot, 0, false, e
		}
		offset = int64((start+i)&(s.slots-1)) * segmentIndexSlotBytes
		n, e := s.file.ReadAt(slot[:], offset)
		if e != nil || n != len(slot) {
			return slot, 0, false, errors.Join(ErrHistorySegments, e)
		}
		if slot[0] == 0 {
			if slot != (segmentIndexSlot{}) {
				return slot, 0, false, ErrHistorySegments
			}
			return slot, offset, false, nil
		}
		if segmentIndexKey(slot[:segmentIndexKeyBytes]) == k {
			return slot, offset, true, nil
		}
	}
	return slot, 0, false, ErrHistorySegments
}
func (s *segmentDiskIndex) put(k segmentIndexKey, digest [32]byte, value int64, replace bool) error {
	slot, off, found, e := s.find(k)
	if e != nil {
		return e
	}
	if found != replace {
		return ErrHistorySegments
	}
	copy(slot[:segmentIndexKeyBytes], k[:])
	copy(slot[segmentIndexKeyBytes:136], digest[:])
	binary.BigEndian.PutUint64(slot[136:], uint64(value))
	n, e := s.file.WriteAt(slot[:], off)
	if e == nil && n != len(slot) {
		e = io.ErrShortWrite
	}
	return e
}
func (s *segmentDiskIndex) add(kind int, v []any, raw []byte) error {
	node := v[0].(string)
	var id string
	if kind == 0 {
		id = strconv.FormatInt(v[1].(int64), 10)
	} else {
		id = v[1].(string)
	}
	k, e := makeSegmentIndexKey(kind, node, id)
	if e != nil {
		return e
	}
	var value int64
	switch kind {
	case 1:
		value = v[2].(int64)
	case 2:
		parentKey, e := makeSegmentIndexKey(1, node, id)
		if e != nil {
			return e
		}
		parent, _, found, e := s.find(parentKey)
		if e != nil {
			return e
		}
		if !found || binary.BigEndian.Uint64(parent[136:]) != 0 {
			return ErrHistorySegments
		}
	case 4:
		counter, e := makeSegmentIndexKey(5, node, "")
		if e != nil {
			return e
		}
		slot, _, found, e := s.find(counter)
		if e != nil {
			return e
		}
		count := binary.BigEndian.Uint64(slot[136:])
		if count >= 16384 {
			return ErrHistorySegments
		}
		if e = s.put(counter, [32]byte{}, int64(count+1), found); e != nil {
			return e
		}
	}
	return s.put(k, sha256.Sum256(raw), value, false)
}
func (s *segmentDiskIndex) lookup(r wire.MetadataArchiveRecord, k archiveLookupKey) (wire.MetadataArchiveLookup, error) {
	key, e := makeSegmentIndexKey(k.kind, k.node, k.id)
	if e != nil {
		return wire.MetadataArchiveLookup{}, e
	}
	slot, _, found, e := s.find(key)
	if e != nil {
		return wire.MetadataArchiveLookup{}, e
	}
	result := wire.MetadataArchiveLookup{Revision: r.Revision, ArchiveDigest: r.Digest, Kind: metadataQueries[k.kind].name, NodeID: k.node, Key: k.id, Found: found}
	if found {
		result.RowDigest = hex.EncodeToString(slot[segmentIndexKeyBytes:136])
	}
	return result, nil
}

// LookupHistorySegments is historical membership only. A miss cannot be
// used for admission. No results escape before full catalog anchored
// validation and all cleanup; no persistent scratch index is trusted.
func LookupHistorySegments(ctx context.Context, root, required, dir string, rev int64, queries []wire.HistorySegmentQuery) (result []wire.MetadataArchiveLookup, err error) {
	if len(queries) == 0 || len(queries) > segmentLookupBatchLimit || rev <= 0 {
		return nil, ErrHistorySegments
	}
	keys := make([]archiveLookupKey, len(queries))
	for i, q := range queries {
		k, e := newArchiveLookupKey(q.Kind, q.NodeID, q.Key)
		if e != nil {
			return nil, e
		}
		keys[i] = k
	}
	err = withMetadataArchiveWitness(ctx, root, required, func(_ os.FileInfo, _ *os.File, w *witnessOwner) (e error) {
		r, e := findArchive(ctx, w, rev)
		if e != nil {
			return e
		}
		d, e := openArchiveDirectory(root, w.path, dir)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, d.lease.Close()) }()
		idx, e := newSegmentDiskIndex(ctx, d.path, r)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, idx.file.Close()) }()
		parser := &archiveLookupParser{ctx: ctx, binding: w.binding, record: r, key: archiveLookupKey{kind: 3}, diskIndex: idx}
		if _, e = verifyHistorySegmentsWithParser(ctx, d, w.binding, r, parser); e != nil {
			return e
		}
		results := make([]wire.MetadataArchiveLookup, 0, len(keys))
		for _, k := range keys {
			row, e := idx.lookup(r, k)
			if e != nil {
				return e
			}
			results = append(results, row)
		}
		if e = d.validate(); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		result = results
		return nil
	})
	if err != nil {
		return nil, err
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return result, nil
}

package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const segmentChainFormat = "aih-clipboard-history-chain/1"
const segmentChainLimit = 32
const segmentChainBytesLimit int64 = 512 << 20      // per copy, summed across chosen generations
const segmentChainIndexBytesLimit int64 = 640 << 20 // both live scratch files

type segmentChainDelta struct {
	prior          *segmentDiskIndex
	previousCounts [5]int64
	priorSeq       int64
	seen, added    [5]int64
	bytes          int64
	highSeq        int64
	hash           hash.Hash
}

func newSegmentChainDelta(prior *segmentDiskIndex, counts [5]int64, seq int64) *segmentChainDelta {
	h := sha256.New()
	h.Write([]byte("aih-clipboard-history-delta/1\x00"))
	return &segmentChainDelta{prior: prior, previousCounts: counts, priorSeq: seq, highSeq: seq, hash: h}
}
func (d *segmentChainDelta) row(kind int, v []any, raw []byte) error {
	var id string
	if kind == 0 {
		id = strconv.FormatInt(v[1].(int64), 10)
	} else {
		id = v[1].(string)
	}
	k, e := makeSegmentIndexKey(kind, v[0].(string), id)
	if e != nil {
		return e
	}
	if d.prior != nil {
		slot, _, found, e := d.prior.find(k)
		if e != nil {
			return e
		}
		if found {
			digest := sha256.Sum256(raw)
			if !bytes.Equal(slot[segmentIndexKeyBytes:136], digest[:]) {
				return ErrHistorySegments
			}
			d.seen[kind]++
			if d.seen[kind] > d.previousCounts[kind] {
				return ErrHistorySegments
			}
			return nil
		}
	}
	if kind == 4 {
		seq := v[2].(int64)
		if seq <= d.priorSeq {
			return ErrHistorySegments
		}
		if seq > d.highSeq {
			d.highSeq = seq
		}
	}
	d.added[kind]++
	d.bytes += int64(len(raw)) + 1
	d.hash.Write(raw)
	d.hash.Write([]byte{'\n'})
	return nil
}
func (d *segmentChainDelta) finish(r wire.MetadataArchiveRecord) error {
	if d.seen != d.previousCounts {
		return ErrHistorySegments
	}
	for i, n := range r.Counts {
		if d.seen[i]+d.added[i] != n {
			return ErrHistorySegments
		}
	}
	// A later generation must actually extend the chain.
	if d.prior != nil && d.added == [5]int64{} {
		return ErrHistorySegments
	}
	return nil
}
func segmentIndexSize(r wire.MetadataArchiveRecord) int64 {
	n := r.Counts[4]
	for _, v := range r.Counts {
		n += v
	}
	slots := int64(2)
	for slots < 2*n {
		slots *= 2
	}
	return slots * segmentIndexSlotBytes
}
func segmentChainCommitment(binding string, g wire.HistorySegmentGeneration) (string, error) {
	g.Digest = ""
	encoded, e := json.Marshal(g)
	if e != nil {
		return "", e
	}
	h := sha256.New()
	h.Write([]byte(segmentChainFormat + "\x00"))
	// JSON framing prevents concatenation ambiguity even if binding changes format.
	framed, e := json.Marshal(binding)
	if e != nil {
		return "", e
	}
	h.Write(framed)
	h.Write([]byte{'\n'})
	h.Write(encoded)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Preview/verify deliberately do not register or mutate the witness. Each
// chosen generation is already independently cataloged; the resulting
// digest is an installation-bound candidate, not a new durable authority.
// All generations must be verified in two separate, leased directories.
func VerifyHistorySegmentChain(ctx context.Context, root, required, primary, replica, approved string, revisions []int64) (result wire.HistorySegmentChain, err error) {
	if len(revisions) == 0 || len(revisions) > segmentChainLimit || (approved != "" && !wire.ValidBackupDigest(approved)) {
		return result, ErrHistorySegments
	}
	var last int64
	for _, rev := range revisions {
		if rev <= last {
			return result, ErrHistorySegments
		}
		last = rev
	}
	err = withSchemaFenceWitness(ctx, root, required, func(_ os.FileInfo, _ *os.File, fw *fenceWitness) (e error) {
		w := fw.witnessOwner
		if w.record.State != "clean" {
			return ErrHistorySegments
		}
		catalog, e := archiveCatalog(ctx, w)
		if e != nil {
			return e
		}
		records := make([]wire.MetadataArchiveRecord, 0, len(revisions))
		var bytesUsed, priorSize int64
		for _, rev := range revisions {
			var found bool
			for _, r := range catalog {
				if r.Revision == rev {
					// A member reader may read one sentinel byte beyond its
					// bound to detect concurrent growth. The first such read
					// aborts; conservatively reserve one per generation.
					bytesUsed += r.Bytes + 2*segmentManifestLimit + 1
					size := segmentIndexSize(r)
					if bytesUsed > segmentChainBytesLimit || size+priorSize > segmentChainIndexBytesLimit || 2*size > segmentChainIndexBytesLimit {
						return ErrHistorySegments
					}
					priorSize = size
					records = append(records, r)
					found = true
					break
				}
			}
			if !found {
				return ErrHistorySegments
			}
		}
		a, e := openArchiveDirectory(root, w.path, primary)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, a.lease.Close()) }()
		b, e := openArchiveDirectory(root, w.path, replica)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, b.lease.Close()) }()
		if e = independentSegmentDirs(a, b); e != nil {
			return e
		}
		var prior, current *segmentDiskIndex
		defer func() {
			if prior != nil {
				e = errors.Join(e, prior.file.Close())
			}
			if current != nil {
				e = errors.Join(e, current.file.Close())
			}
		}()
		chain := wire.HistorySegmentChain{Format: segmentChainFormat, Generations: make([]wire.HistorySegmentGeneration, 0, len(records))}
		previousDigest := fmt.Sprintf("%064x", 0)
		var counts [5]int64
		var seq int64
		for _, r := range records {
			current, e = newSegmentDiskIndex(ctx, a.path, r)
			if e != nil {
				return e
			}
			delta := newSegmentChainDelta(prior, counts, seq)
			p := &archiveLookupParser{ctx: ctx, binding: w.binding, record: r, key: archiveLookupKey{kind: 3}, diskIndex: current, rowSink: delta.row}
			m, e := verifyHistorySegmentsWithParser(ctx, a, w.binding, r, p)
			if e != nil {
				return e
			}
			if e = delta.finish(r); e != nil {
				return e
			}
			// Verify the second copy using the same bounded disk path, but after
			// releasing the predecessor scratch; never keep three indexes open.
			if prior != nil {
				e = prior.file.Close()
				prior = nil
				if e != nil {
					return e
				}
			}
			// Re-use the prior slot for the replica verifier. The total budget
			// explicitly accounts for two equal-sized current indexes below.
			if 2*segmentIndexSize(r) > segmentChainIndexBytesLimit {
				return ErrHistorySegments
			}
			prior, e = newSegmentDiskIndex(ctx, b.path, r)
			if e != nil {
				return e
			}
			replicaParser := &archiveLookupParser{ctx: ctx, binding: w.binding, record: r, key: archiveLookupKey{kind: 3}, diskIndex: prior}
			replicaManifest, e := verifyHistorySegmentsWithParser(ctx, b, w.binding, r, replicaParser)
			if e != nil {
				return e
			}
			first, e := encodeSegmentManifest(m)
			if e != nil {
				return e
			}
			second, e := encodeSegmentManifest(replicaManifest)
			if e != nil || !bytes.Equal(first, second) {
				return ErrHistorySegments
			}
			e = prior.file.Close()
			prior = nil
			if e != nil {
				return e
			}
			sum := sha256.Sum256(first)
			g := wire.HistorySegmentGeneration{Source: r, ManifestDigest: hex.EncodeToString(sum[:]), PreviousDigest: previousDigest, DeltaCounts: delta.added, DeltaBytes: delta.bytes, DeltaDigest: hex.EncodeToString(delta.hash.Sum(nil))}
			g.Digest, e = segmentChainCommitment(w.binding, g)
			if e != nil {
				return e
			}
			chain.Generations = append(chain.Generations, g)
			previousDigest = g.Digest
			counts = r.Counts
			seq = delta.highSeq
			prior = current
			current = nil
		}
		chain.Digest = previousDigest
		if approved != "" && chain.Digest != approved {
			return ErrHistorySegments
		}
		if e = a.validate(); e != nil {
			return e
		}
		if e = b.validate(); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		result = chain
		return nil
	})
	if err != nil {
		return wire.HistorySegmentChain{}, err
	}
	if e := ctx.Err(); e != nil {
		return wire.HistorySegmentChain{}, e
	}
	return result, nil
}

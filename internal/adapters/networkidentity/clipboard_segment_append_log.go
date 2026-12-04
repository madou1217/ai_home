package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// The append log is bounded and included in the independently stored
// canonical head. Older v10 readers reject the extra field on canonical
// re-encoding, including while the exact transition is running.
const segmentAppendGenerationLimit = 16
const segmentAppendTotalBytes int64 = 64 << 20
const segmentAppendTotalRows int64 = 262144
const segmentAppendPrincipalLimit = 65536
const segmentAppendPinnedLimit = 80

func segmentAppendCommitment(binding string, g wire.HistorySegmentGeneration) (string, error) {
	g.Digest = ""
	raw, e := json.Marshal(g)
	if e != nil {
		return "", e
	}
	b, e := json.Marshal(binding)
	if e != nil {
		return "", e
	}
	h := sha256.New()
	h.Write([]byte("aih-clipboard-history-append/1\x00"))
	h.Write(b)
	h.Write([]byte{'\n'})
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil)), nil
}
func (h segmentAuthorityHead) generations() ([]wire.HistorySegmentGeneration, error) {
	if h.AppendLog == "" {
		return nil, nil
	}
	if len(h.AppendLog) > 16384 {
		return nil, ErrHistorySegments
	}
	var log []wire.HistorySegmentGeneration
	if json.Unmarshal([]byte(h.AppendLog), &log) != nil || len(log) == 0 || len(log) >= segmentAppendGenerationLimit {
		return nil, ErrHistorySegments
	}
	raw, e := json.Marshal(log)
	if e != nil || !bytes.Equal(raw, []byte(h.AppendLog)) {
		return nil, ErrHistorySegments
	}
	rev, prev := h.Revision, h.ChainDigest
	var rows, size int64
	for _, g := range log {
		r := g.Source
		if !boundedRolloverRecord(r) || r.Revision <= rev || g.PreviousDigest != prev || g.DeltaCounts != r.Counts || g.DeltaCounts == [5]int64{} || g.DeltaBytes <= 0 || g.DeltaBytes >= r.Bytes || !wire.ValidBackupDigest(g.ManifestDigest) || !wire.ValidBackupDigest(g.DeltaDigest) || !wire.ValidBackupDigest(g.Digest) {
			return nil, ErrHistorySegments
		}
		for _, n := range r.Counts {
			rows += n
		}
		size += r.Bytes
		if rows > segmentAppendTotalRows || size > segmentAppendTotalBytes {
			return nil, ErrHistorySegments
		}
		rev, prev = r.Revision, g.Digest
	}
	return log, nil
}

// Bind a pending append to the exact independently witnessed admission,
// not merely to a syntactically valid chain prefix.
func (h segmentAuthorityHead) pendingAppend(revision int64, checkpoint string) bool {
	log, e := h.generations()
	if e != nil || len(log) == 0 {
		return false
	}
	last := log[len(log)-1].Source
	return last.Revision == revision && last.CheckpointDigest == checkpoint
}
func (h segmentAuthorityHead) previous() (segmentAuthorityHead, error) {
	log, e := h.generations()
	if e != nil || len(log) == 0 {
		return segmentAuthorityHead{}, ErrHistorySegments
	}
	h.AppendLog = ""
	if len(log) > 1 {
		raw, e := json.Marshal(log[:len(log)-1])
		if e != nil {
			return segmentAuthorityHead{}, e
		}
		h.AppendLog = string(raw)
	}
	return h, nil
}
func (h segmentAuthorityHead) extend(g wire.HistorySegmentGeneration) (segmentAuthorityHead, error) {
	log, e := h.generations()
	if e != nil {
		return segmentAuthorityHead{}, e
	}
	raw, e := json.Marshal(append(log, g))
	if e != nil {
		return segmentAuthorityHead{}, e
	}
	h.AppendLog = string(raw)
	if !h.valid() {
		return segmentAuthorityHead{}, ErrHistorySegments
	}
	encoded, e := json.Marshal(h)
	if e != nil || len(encoded) > 32768 {
		return segmentAuthorityHead{}, ErrHistorySegments
	}
	return h, nil
}
func replaceSegmentHead(ctx context.Context, tx *sql.Tx, old, next segmentAuthorityHead) error {
	a, e := json.Marshal(old)
	if e != nil {
		return e
	}
	b, e := json.Marshal(next)
	if e != nil {
		return e
	}
	if !next.valid() || len(b) > 32768 {
		return ErrHistorySegments
	}
	res, e := tx.ExecContext(ctx, "UPDATE main.witness_segment_authority SET record=? WHERE id=1 AND record=?", b, a)
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if e != nil || n != 1 {
		return ErrHistorySegments
	}
	return nil
}
func (p *segmentAuthorityPair) closeMembers() (err error) {
	for i := range p.pinned {
		for _, m := range p.pinned[i] {
			err = errors.Join(err, m.file.Close())
		}
		p.pinned[i] = nil
	}
	return err
}
func (p *segmentAuthorityPair) child(r wire.MetadataArchiveRecord) *segmentAuthorityPair {
	if p.children == nil {
		p.children = make(map[int64]*segmentAuthorityPair)
	}
	child := p.children[r.Revision]
	if child == nil {
		child = &segmentAuthorityPair{dirs: p.dirs, record: r}
		p.children[r.Revision] = child
	}
	return child
}
func (p *segmentAuthorityPair) budget(h segmentAuthorityHead) error {
	log, e := h.generations()
	if e != nil {
		return e
	}
	size := p.record.Bytes
	var rows int64
	for _, n := range p.record.Counts {
		rows += n
	}
	for _, g := range log {
		size += g.Source.Bytes
		for _, n := range g.Source.Counts {
			rows += n
		}
	}
	if rows > segmentAppendTotalRows || size > segmentAppendTotalBytes {
		return ErrHistorySegments
	}
	return nil
}
func mergeMap[K comparable, V any](dst *map[K]V, src map[K]V) error {
	if *dst == nil {
		*dst = make(map[K]V, len(src))
	}
	for k, v := range src {
		if _, exists := (*dst)[k]; exists {
			return ErrHistorySegments
		}
		(*dst)[k] = v
	}
	return nil
}

// Only used on newly reconstructed maps, never on a live Store.
func mergeSegmentTyped(dst, src *receiptIndex) error {
	if e := mergeMap(&dst.entries, src.entries); e != nil {
		return e
	}
	if e := mergeMap(&dst.history.disposition, src.history.disposition); e != nil {
		return e
	}
	if e := mergeMap(&dst.history.exchange, src.history.exchange); e != nil {
		return e
	}
	if e := mergeMap(&dst.history.confirmed, src.history.confirmed); e != nil {
		return e
	}
	return mergeMap(&dst.history.outbox, src.history.outbox)
}
func validateSegmentTyped(ctx context.Context, idx *receiptIndex) error {
	total := len(idx.entries) + len(idx.history.disposition) + len(idx.history.exchange) + len(idx.history.confirmed) + len(idx.history.outbox)
	if total > int(segmentAppendTotalRows) {
		return ErrHistorySegments
	}
	var counts [5]map[string]int
	for i := range counts {
		counts[i] = make(map[string]int)
	}
	bump := func(kind int, node string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		counts[kind][node]++
		if counts[kind][node] > segmentAppendPrincipalLimit {
			return ErrHistorySegments
		}
		return nil
	}
	for k := range idx.entries {
		if e := bump(3, k.sender); e != nil {
			return e
		}
	}
	for k := range idx.history.disposition {
		if e := bump(0, k[0]); e != nil {
			return e
		}
	}
	for k := range idx.history.exchange {
		if e := bump(1, k[0]); e != nil {
			return e
		}
	}
	for k := range idx.history.confirmed {
		if e := bump(2, k[0]); e != nil {
			return e
		}
		if v, ok := idx.history.exchange[k]; !ok || v != 0 {
			return ErrHistorySegments
		}
	}
	seqs := make(map[int64]struct{}, len(idx.history.outbox))
	for k, v := range idx.history.outbox {
		if e := bump(4, k[0]); e != nil {
			return e
		}
		if _, ok := seqs[v.seq]; ok {
			return ErrHistorySegments
		}
		seqs[v.seq] = struct{}{}
	}
	return ctx.Err()
}
func (p *segmentAuthorityPair) remainingPins(forPair *segmentAuthorityPair) (remaining [2]int) {
	for i := range remaining {
		used := len(p.pinned[i])
		for _, child := range p.children {
			used += len(child.pinned[i])
		}
		remaining[i] = segmentAppendPinnedLimit - used + len(forPair.pinned[i])
	}
	return remaining
}
func (p *segmentAuthorityPair) load(ctx context.Context, w *witnessOwner, h segmentAuthorityHead, durable bool) (*receiptIndex, error) {
	if e := p.budget(h); e != nil {
		return nil, e
	}
	idx, _, e := p.loadGeneration(ctx, w, h.ChainDigest, strings.Repeat("0", 64), durable, p.remainingPins(p))
	if e != nil {
		return nil, e
	}
	log, e := h.generations()
	if e != nil {
		return nil, e
	}
	for _, g := range log {
		if g.Source.Revision > w.record.Revision {
			return nil, ErrHistorySegments
		}
		child := p.child(g.Source)
		part, actual, e := child.loadGeneration(ctx, w, g.Digest, g.PreviousDigest, durable, p.remainingPins(child))
		if e != nil || actual != g {
			return nil, ErrHistorySegments
		}
		if e = mergeSegmentTyped(idx, part); e != nil {
			return nil, e
		}
		if durable {
			for i := range p.dirs {
				n := len(p.pinned[i])
				for _, c := range p.children {
					n += len(c.pinned[i])
				}
				if n > segmentAppendPinnedLimit {
					return nil, ErrHistorySegments
				}
			}
		}
	}
	if e = validateSegmentTyped(ctx, idx); e != nil {
		return nil, e
	}
	idx.digest = h.target().Digest
	return idx, nil
}

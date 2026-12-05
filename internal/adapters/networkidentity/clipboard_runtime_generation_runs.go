package networkidentity

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Each certified generation is converted to a sorted private authenticated
// run, then its maps become unreachable. The merge retains at most one
// record per generation. Neither a run nor the merged index is a reusable
// persisted authority.
func buildGenerationRun(ctx context.Context, root string, idx *receiptIndex) (*runtimeHistoryDisk, error) {
	h := &idx.history
	h.outboxSequences = make(map[int64]struct{}, len(h.outbox))
	h.outboxByIssuer = make(map[string][]externalOutboxRow)
	for k, v := range h.outbox {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if _, hit := h.outboxSequences[v.seq]; hit || v.seq <= 0 {
			return nil, ErrHistoryIndex
		}
		h.outboxSequences[v.seq] = struct{}{}
		h.outboxByIssuer[k[0]] = append(h.outboxByIssuer[k[0]], externalOutboxRow{k[1], v})
	}
	for _, rows := range h.outboxByIssuer {
		sort.Slice(rows, func(i, j int) bool { return rows[i].value.seq > rows[j].value.seq })
	}
	return idx.buildRuntimeRun(ctx, root)
}

func mergeGenerationRuns(ctx context.Context, root string, runs []*runtimeHistoryDisk, expected [5]int64) (result *runtimeHistoryDisk, high int64, err error) {
	if len(runs) == 0 || len(runs) > segmentAppendGenerationLimit {
		return nil, 0, ErrHistoryIndex
	}
	f, e := CreatePrivateSpool(root)
	if e != nil {
		return nil, 0, e
	}
	d := &runtimeHistoryDisk{file: f}
	defer func() {
		if result == nil {
			err = errors.Join(err, d.close())
		}
	}()
	if _, e = rand.Read(d.secret[:]); e != nil {
		return nil, 0, e
	}
	type head struct {
		k    segmentIndexKey
		p    runtimeDiskPayload
		next int64
		ok   bool
	}
	heads := make([]head, len(runs))
	advance := func(i int) error {
		h := &heads[i]
		if h.next == runs[i].count {
			h.ok = false
			return nil
		}
		k, p, e := runs[i].read(ctx, h.next)
		if e != nil {
			return e
		}
		h.k, h.p, h.ok = k, p, true
		h.next++
		return nil
	}
	for i := range heads {
		if e = advance(i); e != nil {
			return nil, 0, e
		}
	}
	var last segmentIndexKey
	var run, seqCount, pageCount int64
	for {
		if e = ctx.Err(); e != nil {
			return nil, 0, e
		}
		best := -1
		for i, h := range heads {
			if h.ok && (best < 0 || bytes.Compare(h.k[:], heads[best].k[:]) < 0) {
				best = i
			}
		}
		if best < 0 {
			break
		}
		h := heads[best]
		k, p := h.k, h.p
		if d.count > 0 && bytes.Compare(last[:], k[:]) >= 0 {
			return nil, 0, ErrHistoryIndex
		}
		switch {
		case k[0] >= 1 && k[0] <= 5:
			kind := int(k[0] - 1)
			if d.count == 0 || !bytes.Equal(last[:72], k[:72]) {
				run = 0
			}
			run++
			if run > segmentAppendPrincipalLimit {
				return nil, 0, ErrHistoryIndex
			}
			d.counts[kind]++
			d.peaks[kind] = max(d.peaks[kind], run)
			if kind == 4 {
				v, e := decodeRuntimeOutbox(p)
				if e != nil {
					return nil, 0, e
				}
				high = max(high, v.seq)
			}
		case k[0] == 6:
			seqCount++
		case k[0] == 7:
			pageCount++
		default:
			return nil, 0, ErrHistoryIndex
		}
		if e = d.write(ctx, k, p); e != nil {
			return nil, 0, e
		}
		last = k
		if e = advance(best); e != nil {
			return nil, 0, e
		}
	}
	if d.counts != expected || seqCount != expected[4] || pageCount != expected[4] {
		return nil, 0, ErrHistoryIndex
	}
	// Verify every merged record before allowing any admission; exact
	// cross-generation confirmation parent and secondary indexes.
	for i := int64(0); i < d.count; i++ {
		k, p, e := d.read(ctx, i)
		if e != nil {
			return nil, 0, e
		}
		if k[0] == 3 {
			node, id := runtimeHistoryKey(k)
			parent, hit, e := d.lookup(ctx, 1, node, id)
			if e != nil || !hit || getRuntimeInt(parent[:], 0) != 0 {
				return nil, 0, ErrHistoryIndex
			}
		}
		if k[0] == 5 {
			node, id := runtimeHistoryKey(k)
			v, e := decodeRuntimeOutbox(p)
			if e != nil {
				return nil, 0, e
			}
			if _, hit, e := d.find(ctx, runtimeSeqKey(v.seq)); e != nil || !hit {
				return nil, 0, ErrHistoryIndex
			}
			pv, hit, e := d.find(ctx, runtimePageKey(node, v.seq))
			if e != nil || !hit || string(pv[:32]) != id {
				return nil, 0, ErrHistoryIndex
			}
		}
	}
	if e = ctx.Err(); e != nil {
		return nil, 0, e
	}
	return d, high, nil
}

func runtimeHistoryKey(k segmentIndexKey) (string, string) {
	return string(k[1:72]), strings.TrimRight(string(k[72:]), "\x00")
}
func (d *runtimeHistoryDisk) eachKind(ctx context.Context, kind int, fn func(string, string, runtimeDiskPayload) error) error {
	if kind < 0 || kind >= 5 {
		return ErrHistoryIndex
	}
	var base int64
	for i := 0; i < kind; i++ {
		base += d.counts[i]
	}
	for i := base; i < base+d.counts[kind]; i++ {
		k, p, e := d.read(ctx, i)
		if e != nil {
			return e
		}
		if k[0] != byte(kind+1) {
			return ErrHistoryIndex
		}
		node, id := runtimeHistoryKey(k)
		if e = fn(node, id, p); e != nil {
			return e
		}
	}
	return ctx.Err()
}
func (p *segmentAuthorityPair) loadRuntimeRuns(ctx context.Context, root string, w *witnessOwner, h segmentAuthorityHead, durable bool) (idx *receiptIndex, err error) {
	if e := p.budget(h); e != nil {
		return nil, e
	}
	log, e := h.generations()
	if e != nil {
		return nil, e
	}
	runs := make([]*runtimeHistoryDisk, 0, len(log)+1)
	defer func() {
		for _, d := range runs {
			err = errors.Join(err, d.close())
		}
		err = errors.Join(err, ctx.Err())
		if err != nil && idx != nil {
			err = errors.Join(err, idx.closeRuntimeDisk())
			idx = nil
		}
	}()
	expected := p.record.Counts
	first, _, e := p.loadGeneration(ctx, w, h.ChainDigest, strings.Repeat("0", 64), durable, p.remainingPins(p))
	if e != nil {
		return nil, e
	}
	run, e := buildGenerationRun(ctx, root, first)
	if e != nil {
		return nil, e
	}
	runs = append(runs, run)
	first = nil
	for _, g := range log {
		if g.Source.Revision > w.record.Revision {
			return nil, ErrHistorySegments
		}
		child := p.child(g.Source)
		part, actual, e := child.loadGeneration(ctx, w, g.Digest, g.PreviousDigest, durable, p.remainingPins(child))
		if e != nil || actual != g {
			return nil, ErrHistorySegments
		}
		run, e := buildGenerationRun(ctx, root, part)
		if e != nil {
			return nil, e
		}
		runs = append(runs, run)
		for i, n := range g.Source.Counts {
			expected[i] += n
		}
	}
	if durable {
		if e := p.validatePinned(ctx); e != nil {
			return nil, e
		}
	}
	d, high, e := mergeGenerationRuns(ctx, root, runs, expected)
	if e != nil {
		return nil, e
	}
	return &receiptIndex{digest: h.target().Digest, history: historyIndex{disk: d, outboxHigh: high}}, nil
}
func (h *historyIndex) reconcileDiskDispositions(ctx context.Context, check func(string, int64) error) error {
	// Cursor keys sort lexically, not numerically. Check max per issuer.
	var current string
	var high int64
	e := h.disk.eachKind(ctx, 0, func(node, id string, _ runtimeDiskPayload) error {
		c, e := strconv.ParseInt(id, 10, 64)
		if e != nil || c <= 0 {
			return ErrHistoryIndex
		}
		if current != "" && current != node {
			if e = check(current, high); e != nil {
				return e
			}
			high = 0
		}
		current = node
		high = max(high, c)
		return nil
	})
	if e != nil {
		return e
	}
	if current != "" {
		return check(current, high)
	}
	return nil
}

// Revalidate both copies (same pinned handles for durable maintenance)
// and global semantics without keeping a second cumulative map or index.
func (p *segmentAuthorityPair) verifyRuntimeRuns(ctx context.Context, root string, w *witnessOwner, h segmentAuthorityHead, durable bool) error {
	idx, e := p.loadRuntimeRuns(ctx, root, w, h, durable)
	if e != nil {
		return e
	}
	return errors.Join(idx.closeRuntimeDisk(), ctx.Err())
}

// Predict against the exact authenticated predecessor and the private
// canonical delta; never stage candidate members before disjointness,
// global sequence/quotas and the predicted local image have been checked.
func verifyPredictedSegmentAppend(ctx context.Context, root string, f *os.File, prior, delta *receiptIndex, plan segmentAppendPlan) (err error) {
	if prior == nil || prior.history.disk == nil {
		return ErrHistoryIndex
	}
	run, e := buildGenerationRun(ctx, root, delta)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, run.close()) }()
	expected := prior.history.disk.counts
	for i, n := range plan.generation.Source.Counts {
		expected[i] += n
	}
	d, high, e := mergeGenerationRuns(ctx, root, []*runtimeHistoryDisk{prior.history.disk, run}, expected)
	if e != nil {
		return e
	}
	idx := &receiptIndex{digest: plan.head.target().Digest, history: historyIndex{disk: d, outboxHigh: high}}
	defer func() { err = errors.Join(err, idx.closeRuntimeDisk()) }()
	return verifySegmentAppendImage(ctx, f, plan.head, idx)
}

package networkidentity

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"sort"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// These limits bound retained row data and open sort runs, not process RSS.
// Binary compaction avoids assuming that all accepted generations have only
// 32 batches; legacy archive limits remain enforced by the existing parser.
const streamingGenerationRows = 2048
const streamingGenerationLevels = 32

type streamingRuntimeRow struct {
	key     segmentIndexKey
	payload runtimeDiskPayload
}

type streamingGeneration struct {
	ctx       context.Context
	root      string
	rows      []streamingRuntimeRow
	inputRows int
	counts    [5]int64
	levels    [streamingGenerationLevels]*runtimeHistoryDisk
}

func newStreamingRuntimeRun(root string) (result *runtimeHistoryDisk, err error) {
	f, e := CreatePrivateSpool(root)
	if e != nil {
		return nil, e
	}
	d := &runtimeHistoryDisk{file: f}
	defer func() {
		if result == nil {
			err = errors.Join(err, d.close())
		}
	}()
	if _, e = rand.Read(d.secret[:]); e != nil {
		return nil, e
	}
	return d, nil
}

func (b *streamingGeneration) close() (err error) {
	for i, d := range b.levels {
		if d != nil {
			b.levels[i] = nil
			err = errors.Join(err, d.close())
		}
	}
	clear(b.rows)
	b.rows = nil
	return err
}

// add receives already canonical, ordered, privately indexed parser rows.
// No raw bytes or slices owned by the parser escape this call.
func (b *streamingGeneration) add(kind int, v []any, _ []byte) error {
	if e := b.ctx.Err(); e != nil {
		return e
	}
	if kind < 0 || kind >= len(b.counts) {
		return ErrHistoryIndex
	}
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
	var p runtimeDiskPayload
	switch kind {
	case 0:
		sum, e := historyDispositionDigest(v)
		if e != nil {
			return e
		}
		copy(p[:32], sum[:])
	case 1:
		putRuntimeInt(p[:], 0, v[2].(int64))
	case 2:
		c := confirmedEntry(v)
		for i, n := range []int64{c.le, c.pe, c.lg, c.pg, c.expiry} {
			putRuntimeInt(p[:], i, n)
		}
	case 3:
		copy(p[:32], v[2].([]byte))
		putRuntimeInt(p[32:], 0, v[3].(int64))
	case 4:
		p, e = encodeRuntimeOutbox(outboxEntry(v))
		if e != nil {
			return e
		}
	}
	if b.rows == nil {
		b.rows = make([]streamingRuntimeRow, 0, streamingGenerationRows*3)
	}
	b.rows = append(b.rows, streamingRuntimeRow{key, p})
	if kind == 4 {
		seq := v[2].(int64)
		var page runtimeDiskPayload
		copy(page[:32], id)
		b.rows = append(b.rows,
			streamingRuntimeRow{key: runtimeSeqKey(seq)},
			streamingRuntimeRow{runtimePageKey(node, seq), page},
		)
	}
	b.counts[kind]++
	b.inputRows++
	if b.inputRows == streamingGenerationRows {
		return b.flush()
	}
	return nil
}

func (b *streamingGeneration) flush() (err error) {
	if b.inputRows == 0 {
		return b.ctx.Err()
	}
	sort.Slice(b.rows, func(i, j int) bool {
		return bytes.Compare(b.rows[i].key[:], b.rows[j].key[:]) < 0
	})
	run, e := newStreamingRuntimeRun(b.root)
	if e != nil {
		return e
	}
	defer func() {
		if run != nil {
			err = errors.Join(err, run.close())
		}
	}()
	for i, row := range b.rows {
		if i > 0 && bytes.Compare(b.rows[i-1].key[:], row.key[:]) >= 0 {
			return ErrHistoryIndex
		}
		if e = run.write(b.ctx, row.key, row.payload); e != nil {
			return e
		}
	}
	if e = run.finishWrites(b.ctx); e != nil {
		return e
	}
	clear(b.rows)
	b.rows = b.rows[:0]
	b.inputRows = 0
	// An occupied level owns a run of the same batch weight. Compact pairs
	// without applying whole-generation joins before their parents arrive.
	for level := range b.levels {
		if b.levels[level] == nil {
			b.levels[level] = run
			run = nil
			return nil
		}
		prior := b.levels[level]
		merged, mergeErr := mergeStreamingRuntimePair(b.ctx, b.root, prior, run)
		if mergeErr != nil {
			return mergeErr
		}
		b.levels[level] = nil
		closeErr := errors.Join(prior.close(), run.close())
		run = merged
		if closeErr != nil {
			return closeErr
		}
	}
	return ErrHistoryIndex
}

// This intermediate merge only orders authenticated records and rejects
// duplicates. Whole-generation counts and joins are checked by the existing
// mergeGenerationRuns after every row and both source replicas are verified.
func mergeStreamingRuntimePair(ctx context.Context, root string, a, b *runtimeHistoryDisk) (result *runtimeHistoryDisk, err error) {
	d, e := newStreamingRuntimeRun(root)
	if e != nil {
		return nil, e
	}
	defer func() {
		if result == nil {
			err = errors.Join(err, d.close())
		}
	}()
	type cursor struct {
		key     segmentIndexKey
		payload runtimeDiskPayload
		next    int64
		ready   bool
	}
	runs := [2]*runtimeHistoryDisk{a, b}
	var heads [2]cursor
	advance := func(i int) error {
		h := &heads[i]
		if h.next == runs[i].count {
			h.ready = false
			return nil
		}
		h.key, h.payload, e = runs[i].read(ctx, h.next)
		if e != nil {
			return e
		}
		h.next++
		h.ready = true
		return nil
	}
	for i := range heads {
		if e = advance(i); e != nil {
			return nil, e
		}
	}
	var last segmentIndexKey
	for heads[0].ready || heads[1].ready {
		best := 0
		if !heads[0].ready || (heads[1].ready && bytes.Compare(heads[1].key[:], heads[0].key[:]) < 0) {
			best = 1
		}
		h := heads[best]
		if d.count > 0 && bytes.Compare(last[:], h.key[:]) >= 0 {
			return nil, ErrHistoryIndex
		}
		if e = d.write(ctx, h.key, h.payload); e != nil {
			return nil, e
		}
		last = h.key
		if e = advance(best); e != nil {
			return nil, e
		}
	}
	if e = d.finishWrites(ctx); e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	return d, nil
}

func (b *streamingGeneration) finish(expected [5]int64) (*runtimeHistoryDisk, error) {
	if b.counts != expected {
		return nil, ErrHistoryIndex
	}
	if e := b.flush(); e != nil {
		return nil, e
	}
	runs := make([]*runtimeHistoryDisk, 0, len(b.levels))
	for _, run := range b.levels {
		if run != nil {
			runs = append(runs, run)
		}
	}
	// The initial authority may legitimately contain an empty archive.
	if len(runs) == 0 {
		run, e := newStreamingRuntimeRun(b.root)
		if e != nil {
			return nil, e
		}
		b.levels[0] = run
		runs = append(runs, run)
	}
	result, _, e := mergeGenerationRuns(b.ctx, b.root, runs, expected)
	return result, e
}

func (p *segmentAuthorityPair) loadStreamingGeneration(ctx context.Context, root string, w *witnessOwner, expected, previous string, durable bool, maxPins [2]int) (result *runtimeHistoryDisk, generation wire.HistorySegmentGeneration, err error) {
	builder := streamingGeneration{ctx: ctx, root: root}
	defer func() {
		err = errors.Join(err, builder.close(), ctx.Err())
		if err != nil {
			if result != nil {
				err = errors.Join(err, result.close())
			}
			result = nil
			generation = wire.HistorySegmentGeneration{}
		}
	}()
	_, generation, err = p.loadGenerationWithSink(ctx, w, expected, previous, durable, maxPins, root, builder.add)
	if err != nil {
		return nil, wire.HistorySegmentGeneration{}, err
	}
	result, err = builder.finish(p.record.Counts)
	return result, generation, err
}

package networkidentity

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"sort"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// A disposable, process-owned, authenticated sorted index. Every read,
// including a binary-search miss, authenticates the record and its offset.
// Never trust a persisted cache or treat a failed read as absence.
const runtimeDiskPayloadBytes = 96
const runtimeDiskDataBytes = segmentIndexKeyBytes + runtimeDiskPayloadBytes
const runtimeDiskRecordBytes = runtimeDiskDataBytes + sha256.Size
const runtimeDiskMaxBytes int64 = 256 << 20

type runtimeDiskPayload [runtimeDiskPayloadBytes]byte
type runtimeHistoryDisk struct {
	file          *os.File
	secret        [32]byte
	count         int64
	counts, peaks [5]int64
	writer        *runtimeDiskWriter
	writeErr      error
	closed        bool
}

func (d *runtimeHistoryDisk) close() error {
	if d == nil {
		return nil
	}
	err := d.writeErr
	if d.writer != nil {
		err = d.flushWrites(d.writer.ctx)
	}
	d.clearWriter()
	clear(d.secret[:])
	d.closed = true
	return errors.Join(err, d.file.Close())
}
func (d *runtimeHistoryDisk) tag(offset int64, data []byte) []byte {
	h := hmac.New(sha256.New, d.secret[:])
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(offset))
	h.Write(b[:])
	h.Write(data)
	return h.Sum(nil)
}
func (d *runtimeHistoryDisk) write(ctx context.Context, k segmentIndexKey, p runtimeDiskPayload) error {
	if e := ctx.Err(); e != nil {
		return d.failWrite(e)
	}
	if d.writeErr != nil {
		return d.writeErr
	}
	if d.closed {
		return d.failWrite(os.ErrClosed)
	}
	if d.count >= runtimeDiskMaxBytes/runtimeDiskRecordBytes {
		return d.failWrite(ErrHistoryIndex)
	}
	var b [runtimeDiskRecordBytes]byte
	copy(b[:segmentIndexKeyBytes], k[:])
	copy(b[segmentIndexKeyBytes:runtimeDiskDataBytes], p[:])
	off := d.count * runtimeDiskRecordBytes
	copy(b[runtimeDiskDataBytes:], d.tag(off, b[:runtimeDiskDataBytes]))
	if e := d.bufferRecord(ctx, &b); e != nil {
		return e
	}
	// Count accepted records (including pending bytes) for the same quota
	// and offsets. A completed builder must finishWrites before publication.
	d.count++
	return nil
}
func (d *runtimeHistoryDisk) read(ctx context.Context, i int64) (k segmentIndexKey, p runtimeDiskPayload, err error) {
	if e := ctx.Err(); e != nil {
		return k, p, e
	}
	if i < 0 || i >= d.count {
		return k, p, ErrHistoryIndex
	}
	if e := d.flushWrites(ctx); e != nil {
		return k, p, e
	}
	var b [runtimeDiskRecordBytes]byte
	off := i * runtimeDiskRecordBytes
	n, e := d.file.ReadAt(b[:], off)
	if e != nil || n != len(b) || !hmac.Equal(b[runtimeDiskDataBytes:], d.tag(off, b[:runtimeDiskDataBytes])) {
		return k, p, errors.Join(ErrHistoryIndex, e)
	}
	copy(k[:], b[:segmentIndexKeyBytes])
	copy(p[:], b[segmentIndexKeyBytes:runtimeDiskDataBytes])
	return k, p, nil
}
func (d *runtimeHistoryDisk) lower(ctx context.Context, key segmentIndexKey) (int64, error) {
	lo, hi := int64(0), d.count
	for lo < hi {
		mid := lo + (hi-lo)/2
		k, _, e := d.read(ctx, mid)
		if e != nil {
			return 0, e
		}
		if bytes.Compare(k[:], key[:]) < 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, ctx.Err()
}
func (d *runtimeHistoryDisk) find(ctx context.Context, key segmentIndexKey) (p runtimeDiskPayload, hit bool, err error) {
	i, e := d.lower(ctx, key)
	if e != nil {
		return p, false, e
	}
	if i == d.count {
		return p, false, nil
	}
	k, p, e := d.read(ctx, i)
	return p, e == nil && k == key, e
}
func (d *runtimeHistoryDisk) lookup(ctx context.Context, kind int, node, id string) (runtimeDiskPayload, bool, error) {
	k, e := makeSegmentIndexKey(kind, node, id)
	if e != nil {
		return runtimeDiskPayload{}, false, e
	}
	return d.find(ctx, k)
}
func putRuntimeInt(p []byte, i int, v int64) { binary.BigEndian.PutUint64(p[i*8:], uint64(v)) }
func getRuntimeInt(p []byte, i int) int64    { return int64(binary.BigEndian.Uint64(p[i*8:])) }
func encodeRuntimeOutbox(v outboxIndexEntry) (p runtimeDiskPayload, err error) {
	copy(p[:32], v.digest[:])
	for i, n := range []int64{v.seq, v.epoch, v.expiry, v.attempts, v.revision, v.cursor} {
		putRuntimeInt(p[32:], i, n)
	}
	switch {
	case v.state == "accepted" && v.reason == "":
		p[80] = 1
	case v.state == "expired" && v.reason == "expired_unconfirmed":
		p[80] = 2
	case v.state == "retired" && v.reason == "retired_unconfirmed":
		p[80] = 3
	default:
		return p, ErrHistoryIndex
	}
	return p, nil
}
func decodeRuntimeOutbox(p runtimeDiskPayload) (v outboxIndexEntry, err error) {
	copy(v.digest[:], p[:32])
	v.seq = getRuntimeInt(p[32:], 0)
	v.epoch = getRuntimeInt(p[32:], 1)
	v.expiry = getRuntimeInt(p[32:], 2)
	v.attempts = getRuntimeInt(p[32:], 3)
	v.revision = getRuntimeInt(p[32:], 4)
	v.cursor = getRuntimeInt(p[32:], 5)
	switch p[80] {
	case 1:
		v.state = "accepted"
	case 2:
		v.state = "expired"
		v.reason = "expired_unconfirmed"
	case 3:
		v.state = "retired"
		v.reason = "retired_unconfirmed"
	default:
		return v, ErrHistoryIndex
	}
	return v, nil
}
func runtimeSeqKey(seq int64) (k segmentIndexKey) {
	k[0] = 6
	binary.BigEndian.PutUint64(k[1:], uint64(seq))
	return
}
func runtimePageKey(issuer string, seq int64) (k segmentIndexKey) {
	k[0] = 7
	copy(k[1:72], issuer)
	binary.BigEndian.PutUint64(k[72:], uint64(seq))
	return
}
func (d *runtimeHistoryDisk) page(ctx context.Context, issuer string, before int64) ([]externalOutboxRow, error) {
	key := runtimePageKey(issuer, before)
	// A first page includes MaxInt64, unlike a continuation.
	if before == 0 {
		binary.BigEndian.PutUint64(key[72:], uint64(1)<<63)
	}
	i, e := d.lower(ctx, key)
	if e != nil {
		return nil, e
	}
	out := make([]externalOutboxRow, 0, wire.OutboxPageSize+1)
	for i--; i >= 0 && len(out) < wire.OutboxPageSize+1; i-- {
		k, p, e := d.read(ctx, i)
		if e != nil {
			return nil, e
		}
		if k[0] != 7 || string(k[1:72]) != issuer {
			break
		}
		seq := int64(binary.BigEndian.Uint64(k[72:]))
		id := string(p[:32])
		value, hit, e := d.lookup(ctx, 4, issuer, id)
		if e != nil {
			return nil, e
		}
		if !hit {
			return nil, ErrHistoryIndex
		}
		v, e := decodeRuntimeOutbox(value)
		if e != nil || v.seq != seq {
			return nil, ErrHistoryIndex
		}
		out = append(out, externalOutboxRow{id, v})
	}
	return out, ctx.Err()
}
func sortedRuntimeGroup[K comparable, V any](ctx context.Context, d *runtimeHistoryDisk, kind int, m map[K]V, key func(K) (string, string), value func(V) (runtimeDiskPayload, error)) error {
	// Sort only this group's keys. The original reconciled maps are still
	// bounded during startup, and all are released after construction.
	type entry struct {
		k        segmentIndexKey
		original K
	}
	keys := make([]entry, 0, len(m))
	for k := range m {
		if e := ctx.Err(); e != nil {
			return e
		}
		n, id := key(k)
		encoded, e := makeSegmentIndexKey(kind, n, id)
		if e != nil {
			return e
		}
		keys = append(keys, entry{encoded, k})
	}
	sort.Slice(keys, func(i, j int) bool { return bytes.Compare(keys[i].k[:], keys[j].k[:]) < 0 })
	var last segmentIndexKey
	var run int64
	for i, x := range keys {
		if i > 0 && bytes.Compare(last[:], x.k[:]) >= 0 {
			return ErrHistoryIndex
		}
		if i == 0 || !bytes.Equal(last[1:72], x.k[1:72]) {
			run = 0
		}
		run++
		d.peaks[kind] = max(d.peaks[kind], run)
		p, e := value(m[x.original])
		if e != nil {
			return e
		}
		if e = d.write(ctx, x.k, p); e != nil {
			return e
		}
		last = x.k
	}
	d.counts[kind] = int64(len(keys))
	return nil
}
func (idx *receiptIndex) spillRuntime(ctx context.Context, root string) (err error) {
	h := &idx.history
	if !h.segmented || h.disk != nil || !idx.migrated || !idx.complete || !h.migratedExchanges || !h.migratedDispositions || !h.migratedOutbox {
		return ErrHistoryIndex
	}
	d, e := idx.buildRuntimeRun(ctx, root)
	if e != nil {
		return e
	}
	idx.releaseRuntimeMaps(d)
	return nil
}
func (idx *receiptIndex) buildRuntimeRun(ctx context.Context, root string) (result *runtimeHistoryDisk, err error) {
	h := &idx.history
	total := len(idx.entries) + len(h.disposition) + len(h.exchange) + len(h.confirmed) + 3*len(h.outbox)
	if int64(total) > runtimeDiskMaxBytes/runtimeDiskRecordBytes {
		return nil, ErrHistoryIndex
	}
	f, e := CreatePrivateSpool(root)
	if e != nil {
		return nil, e
	}
	d := &runtimeHistoryDisk{file: f}
	keep := false
	defer func() {
		if !keep {
			err = errors.Join(err, d.close())
		}
	}()
	if _, e = rand.Read(d.secret[:]); e != nil {
		return nil, e
	}
	pair := func(k [2]string) (string, string) { return k[0], k[1] }
	if e = sortedRuntimeGroup(ctx, d, 0, h.disposition, pair, func(v [32]byte) (p runtimeDiskPayload, e error) { copy(p[:32], v[:]); return }); e != nil {
		return nil, e
	}
	if e = sortedRuntimeGroup(ctx, d, 1, h.exchange, pair, func(v int64) (p runtimeDiskPayload, e error) { putRuntimeInt(p[:], 0, v); return }); e != nil {
		return nil, e
	}
	if e = sortedRuntimeGroup(ctx, d, 2, h.confirmed, pair, func(v confirmedIndexEntry) (p runtimeDiskPayload, e error) {
		for i, n := range []int64{v.le, v.pe, v.lg, v.pg, v.expiry} {
			putRuntimeInt(p[:], i, n)
		}
		return
	}); e != nil {
		return nil, e
	}
	if e = sortedRuntimeGroup(ctx, d, 3, idx.entries, func(k receiptIndexKey) (string, string) { return k.sender, k.id }, func(v receiptIndexEntry) (p runtimeDiskPayload, e error) {
		copy(p[:32], v.digest[:])
		putRuntimeInt(p[32:], 0, v.expiry)
		return
	}); e != nil {
		return nil, e
	}
	if e = sortedRuntimeGroup(ctx, d, 4, h.outbox, pair, encodeRuntimeOutbox); e != nil {
		return nil, e
	}
	seqs := make([]int64, 0, len(h.outboxSequences))
	for n := range h.outboxSequences {
		seqs = append(seqs, n)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	for _, n := range seqs {
		if e = d.write(ctx, runtimeSeqKey(n), runtimeDiskPayload{}); e != nil {
			return nil, e
		}
	}
	issuers := make([]string, 0, len(h.outboxByIssuer))
	for n := range h.outboxByIssuer {
		issuers = append(issuers, n)
	}
	sort.Strings(issuers)
	for _, issuer := range issuers {
		rows := h.outboxByIssuer[issuer]
		for i := len(rows) - 1; i >= 0; i-- {
			v := rows[i]
			var p runtimeDiskPayload
			copy(p[:32], v.id)
			if e = d.write(ctx, runtimePageKey(issuer, v.value.seq), p); e != nil {
				return nil, e
			}
		}
	}
	if d.count != int64(total) {
		return nil, ErrHistoryIndex
	}
	if e = d.finishWrites(ctx); e != nil {
		return nil, e
	}
	// Verify the exact complete file before releasing the authoritative maps.
	var last segmentIndexKey
	for i := int64(0); i < d.count; i++ {
		k, _, e := d.read(ctx, i)
		if e != nil {
			return nil, e
		}
		if i > 0 && bytes.Compare(last[:], k[:]) >= 0 {
			return nil, ErrHistoryIndex
		}
		last = k
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	keep = true
	return d, nil
}
func (idx *receiptIndex) releaseRuntimeMaps(d *runtimeHistoryDisk) {
	h := &idx.history
	h.disk = d
	idx.entries = nil
	h.disposition = nil
	h.exchange = nil
	h.confirmed = nil
	h.outbox = nil
	h.outboxSequences = nil
	h.outboxByIssuer = nil
}

func (idx *receiptIndex) closeRuntimeDisk() error {
	if idx == nil {
		return nil
	}
	return idx.history.disk.close()
}
func (idx *receiptIndex) receipt(ctx context.Context, sender, id string) (v receiptIndexEntry, hit bool, err error) {
	if idx.history.disk == nil {
		v, hit = idx.entries[receiptIndexKey{sender, id}]
		return
	}
	p, hit, e := idx.history.disk.lookup(ctx, 3, sender, id)
	if e != nil || !hit {
		return v, false, e
	}
	copy(v.digest[:], p[:32])
	v.expiry = getRuntimeInt(p[32:], 0)
	return v, true, nil
}
func (h *historyIndex) exchangeValue(ctx context.Context, node, id string) (int64, bool, error) {
	if h == nil {
		return 0, false, nil
	}
	if h.disk == nil {
		v, ok := h.exchange[[2]string{node, id}]
		return v, ok, nil
	}
	p, ok, e := h.disk.lookup(ctx, 1, node, id)
	return getRuntimeInt(p[:], 0), ok, e
}
func (h *historyIndex) dispositionValue(ctx context.Context, node string, cursor int64) (bool, error) {
	if h == nil {
		return false, nil
	}
	id := strconv.FormatInt(cursor, 10)
	if h.disk == nil {
		_, ok := h.disposition[[2]string{node, id}]
		return ok, nil
	}
	_, ok, e := h.disk.lookup(ctx, 0, node, id)
	return ok, e
}
func (h *historyIndex) confirmedValue(ctx context.Context, node, id string) (v confirmedIndexEntry, hit bool, err error) {
	if h == nil {
		return
	}
	if h.disk == nil {
		v, hit = h.confirmed[[2]string{node, id}]
		return
	}
	p, hit, e := h.disk.lookup(ctx, 2, node, id)
	if e != nil || !hit {
		return v, false, e
	}
	return confirmedIndexEntry{getRuntimeInt(p[:], 0), getRuntimeInt(p[:], 1), getRuntimeInt(p[:], 2), getRuntimeInt(p[:], 3), getRuntimeInt(p[:], 4)}, true, nil
}
func (h *historyIndex) outboxValue(ctx context.Context, node, id string) (v outboxIndexEntry, hit bool, err error) {
	if h == nil {
		return
	}
	if h.disk == nil {
		v, hit = h.outbox[[2]string{node, id}]
		return
	}
	p, hit, e := h.disk.lookup(ctx, 4, node, id)
	if e != nil || !hit {
		return v, false, e
	}
	v, e = decodeRuntimeOutbox(p)
	return v, e == nil, e
}
func (h *historyIndex) hasSequence(ctx context.Context, seq int64) (bool, error) {
	if h.disk == nil {
		_, ok := h.outboxSequences[seq]
		return ok, nil
	}
	_, ok, e := h.disk.find(ctx, runtimeSeqKey(seq))
	return ok, e
}

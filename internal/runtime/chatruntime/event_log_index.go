package chatruntime

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	eventIdxMagic      = "AIHIDX01"
	eventIdxVersion    = uint32(1)
	eventIdxHeaderSize = 32
	eventIdxEntrySize  = 40
	eventIdxExt        = ".idx"

	idxFlagTimelineItem      uint32 = 1 << 0
	idxFlagTimelineFull      uint32 = 1 << 1
	idxFlagTimelineDelta     uint32 = 1 << 2
	idxFlagTimelineCompleted uint32 = 1 << 3
	idxFlagTurnBoundary      uint32 = 1 << 4
	idxFlagTurnQueued        uint32 = 1 << 5
	idxFlagTurnMetrics       uint32 = 1 << 6
	idxFlagPrewarm           uint32 = 1 << 7
)

type itemHash128 struct {
	lo uint64
	hi uint64
}

func computeItemHash128(itemID string) itemHash128 {
	trimmed := strings.TrimSpace(itemID)
	if trimmed == "" {
		return itemHash128{}
	}
	sum := sha256.Sum256([]byte(trimmed))
	return itemHash128{
		lo: binary.LittleEndian.Uint64(sum[0:8]),
		hi: binary.LittleEndian.Uint64(sum[8:16]),
	}
}

type eventIdxEntry struct {
	seq      int64
	offset   int64
	length   uint32
	flags    uint32
	itemHash itemHash128
}

func buildIdxEntry(ev EventEnvelope, offset int64, length uint32) eventIdxEntry {
	var flags uint32
	switch {
	case strings.HasPrefix(ev.Type, "timeline.item."):
		flags |= idxFlagTimelineItem
		switch ev.Type {
		case "timeline.item.started", "timeline.item.updated":
			flags |= idxFlagTimelineFull
		case "timeline.item.completed":
			flags |= idxFlagTimelineFull | idxFlagTimelineCompleted
		case "timeline.item.delta":
			flags |= idxFlagTimelineDelta
		}
	case strings.HasPrefix(ev.Type, "runtime.prewarm."):
		flags |= idxFlagPrewarm
	}
	if _, ok := turnBoundaryTypes[ev.Type]; ok {
		flags |= idxFlagTurnBoundary
	}
	if ev.Type == "turn.queued" {
		flags |= idxFlagTurnQueued
	}
	if ev.Type == "turn.metrics.updated" {
		flags |= idxFlagTurnMetrics
	}
	return eventIdxEntry{
		seq:      ev.Seq,
		offset:   offset,
		length:   length,
		flags:    flags,
		itemHash: computeItemHash128(ev.ItemID),
	}
}

func encodeIdxHeader(dst []byte) {
	clear(dst[:eventIdxHeaderSize])
	copy(dst[0:8], eventIdxMagic)
	binary.LittleEndian.PutUint32(dst[8:12], eventIdxVersion)
	binary.LittleEndian.PutUint32(dst[12:16], eventIdxEntrySize)
}

func decodeIdxHeader(src []byte) bool {
	if len(src) < eventIdxHeaderSize {
		return false
	}
	if string(src[0:8]) != eventIdxMagic {
		return false
	}
	return binary.LittleEndian.Uint32(src[8:12]) == eventIdxVersion &&
		binary.LittleEndian.Uint32(src[12:16]) == eventIdxEntrySize
}

func encodeIdxEntry(dst []byte, e eventIdxEntry) {
	binary.LittleEndian.PutUint64(dst[0:8], uint64(e.seq))
	binary.LittleEndian.PutUint64(dst[8:16], uint64(e.offset))
	binary.LittleEndian.PutUint32(dst[16:20], e.length)
	binary.LittleEndian.PutUint32(dst[20:24], e.flags)
	binary.LittleEndian.PutUint64(dst[24:32], e.itemHash.lo)
	binary.LittleEndian.PutUint64(dst[32:40], e.itemHash.hi)
}

func decodeIdxEntry(src []byte) eventIdxEntry {
	return eventIdxEntry{
		seq:    int64(binary.LittleEndian.Uint64(src[0:8])),
		offset: int64(binary.LittleEndian.Uint64(src[8:16])),
		length: binary.LittleEndian.Uint32(src[16:20]),
		flags:  binary.LittleEndian.Uint32(src[20:24]),
		itemHash: itemHash128{
			lo: binary.LittleEndian.Uint64(src[24:32]),
			hi: binary.LittleEndian.Uint64(src[32:40]),
		},
	}
}

func writeIndexFile(idxPath string, entries []eventIdxEntry) error {
	tmp := idxPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	var hdr [eventIdxHeaderSize]byte
	encodeIdxHeader(hdr[:])
	if _, err := f.Write(hdr[:]); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if len(entries) > 0 {
		buf := make([]byte, len(entries)*eventIdxEntrySize)
		for i, e := range entries {
			encodeIdxEntry(buf[i*eventIdxEntrySize:], e)
		}
		if _, err := f.Write(buf); err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return err
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, idxPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(filepath.Dir(idxPath))
}

func appendIndexFile(idxPath string, entries []eventIdxEntry, sync bool) (origSize int64, created bool, err error) {
	if len(entries) == 0 {
		return 0, false, nil
	}
	if info, statErr := os.Stat(idxPath); statErr == nil {
		origSize = info.Size()
		if origSize < eventIdxHeaderSize || (origSize-eventIdxHeaderSize)%eventIdxEntrySize != 0 {
			// Corrupt sidecar: rebuild will happen lazily on next load.
			return origSize, false, nil
		}
	} else if os.IsNotExist(statErr) {
		created = true
	} else {
		return 0, false, statErr
	}
	f, err := os.OpenFile(idxPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return origSize, created, err
	}
	var buf bytes.Buffer
	if created {
		var hdr [eventIdxHeaderSize]byte
		encodeIdxHeader(hdr[:])
		buf.Write(hdr[:])
	}
	raw := make([]byte, len(entries)*eventIdxEntrySize)
	for i, e := range entries {
		encodeIdxEntry(raw[i*eventIdxEntrySize:], e)
	}
	buf.Write(raw)
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return origSize, created, err
	}
	if sync {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return origSize, created, err
		}
	}
	if err := f.Close(); err != nil {
		return origSize, created, err
	}
	if created {
		_ = syncDir(filepath.Dir(idxPath))
	}
	return origSize, created, nil
}

func readIndexFileRaw(idxPath string) ([]eventIdxEntry, bool) {
	data, err := os.ReadFile(idxPath)
	if err != nil || !decodeIdxHeader(data) {
		return nil, false
	}
	body := data[eventIdxHeaderSize:]
	if len(body)%eventIdxEntrySize != 0 {
		return nil, false
	}
	n := len(body) / eventIdxEntrySize
	entries := make([]eventIdxEntry, n)
	for i := 0; i < n; i++ {
		entries[i] = decodeIdxEntry(body[i*eventIdxEntrySize:])
		if i > 0 && entries[i].offset < entries[i-1].offset+int64(entries[i-1].length) {
			return nil, false
		}
	}
	return entries, true
}

func scanIndexFromOffset(hotPath string, startOffset int64) ([]eventIdxEntry, int64, error) {
	f, err := os.Open(hotPath)
	if err != nil {
		return nil, startOffset, err
	}
	defer f.Close()
	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return nil, startOffset, err
		}
	}
	br := bufio.NewReaderSize(f, 64*1024)
	entries := make([]eventIdxEntry, 0, 64)
	offset := startOffset
	for {
		line, readErr := br.ReadBytes('\n')
		lineLen := int64(len(line))
		if lineLen > 0 {
			hasNL := line[len(line)-1] == '\n'
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 && len(trimmed) <= maxEventLineBytes && hasNL {
				if ev, dErr := decodeEventLine(trimmed); dErr == nil {
					entries = append(entries, buildIdxEntry(ev, offset, uint32(lineLen)))
				}
			}
			if hasNL {
				offset += lineLen
			} else {
				break
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return entries, offset, readErr
		}
	}
	return entries, offset, nil
}

func loadOrRebuildIndex(hotPath, idxPath string, metrics *eventLogMetrics) ([]eventIdxEntry, error) {
	info, err := os.Stat(hotPath)
	if err != nil {
		return nil, err
	}
	fileSize := info.Size()
	if existing, ok := readIndexFileRaw(idxPath); ok {
		var indexedEnd int64
		if len(existing) > 0 {
			last := existing[len(existing)-1]
			indexedEnd = last.offset + int64(last.length)
		}
		if indexedEnd == fileSize {
			if metrics != nil {
				metrics.IndexHits.Add(1)
			}
			return existing, nil
		}
		if indexedEnd < fileSize {
			tail, _, scanErr := scanIndexFromOffset(hotPath, indexedEnd)
			if scanErr == nil {
				if metrics != nil {
					metrics.IndexRebuilds.Add(1)
				}
				merged := append(existing, tail...)
				if len(tail) > 0 {
					_, _, _ = appendIndexFile(idxPath, tail, false)
				}
				return merged, nil
			}
		}
	}
	// Missing, corrupt, or ahead of hotPath: full rebuild.
	entries, _, err := scanIndexFromOffset(hotPath, 0)
	if err != nil {
		return nil, err
	}
	if metrics != nil {
		metrics.IndexRebuilds.Add(1)
	}
	_ = writeIndexFile(idxPath, entries)
	return entries, nil
}

func preadEventAt(f *os.File, e eventIdxEntry) (EventEnvelope, error) {
	if e.length == 0 || int64(e.length) > maxEventLineBytes+2 {
		return EventEnvelope{}, errors.New("event index entry length invalid")
	}
	buf := make([]byte, e.length)
	n, err := f.ReadAt(buf, e.offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return EventEnvelope{}, err
	}
	trimmed := bytes.TrimSpace(buf[:n])
	return decodeEventLine(trimmed)
}

func indexedReadBounds(entries []eventIdxEntry) EventBounds {
	out := EventBounds{Count: int64(len(entries))}
	if len(entries) > 0 {
		first := entries[0].seq
		out.FirstSeq = &first
		out.LastSeq = entries[len(entries)-1].seq
	}
	return out
}

func indexedEntriesSortedBySeq(entries []eventIdxEntry) bool {
	for i := 1; i < len(entries); i++ {
		if entries[i].seq < entries[i-1].seq {
			return false
		}
	}
	return true
}

func indexedReadRange(hotPath string, entries []eventIdxEntry, after int64, through *int64, limit int) ([]EventEnvelope, error) {
	if len(entries) == 0 || limit <= 0 {
		return []EventEnvelope{}, nil
	}
	hasThrough := through != nil && *through >= 0
	startIdx := 0
	if indexedEntriesSortedBySeq(entries) {
		// Binary search for first entry with seq > after.
		lo, hi := 0, len(entries)
		for lo < hi {
			mid := (lo + hi) / 2
			if entries[mid].seq <= after {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		startIdx = lo
	}
	f, err := os.Open(hotPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := make([]EventEnvelope, 0, min(limit, len(entries)-startIdx))
	for i := startIdx; i < len(entries); i++ {
		e := entries[i]
		if e.seq <= after {
			continue
		}
		if hasThrough && e.seq > *through {
			if indexedEntriesSortedBySeq(entries) {
				break
			}
			continue
		}
		ev, err := preadEventAt(f, e)
		if err != nil {
			continue
		}
		out = append(out, ev)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func indexedLastMatching(hotPath string, entries []eventIdxEntry, flagMask uint32, pred func(EventEnvelope) bool) (*EventEnvelope, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	var f *os.File
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if flagMask != 0 && e.flags&flagMask == 0 {
			continue
		}
		if f == nil {
			var err error
			f, err = os.Open(hotPath)
			if err != nil {
				return nil, err
			}
		}
		ev, err := preadEventAt(f, e)
		if err != nil {
			continue
		}
		if pred == nil || pred(ev) {
			return &ev, nil
		}
	}
	return nil, nil
}

func indexedFirstMatching(hotPath string, entries []eventIdxEntry, flagMask uint32, pred func(EventEnvelope) bool) (*EventEnvelope, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	var f *os.File
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if flagMask != 0 && e.flags&flagMask == 0 {
			continue
		}
		if f == nil {
			var err error
			f, err = os.Open(hotPath)
			if err != nil {
				return nil, err
			}
		}
		ev, err := preadEventAt(f, e)
		if err != nil {
			continue
		}
		if pred == nil || pred(ev) {
			return &ev, nil
		}
	}
	return nil, nil
}

func indexedLatestItemEvent(hotPath string, entries []eventIdxEntry, itemID string, flagMask uint32) (*EventEnvelope, error) {
	target := strings.TrimSpace(itemID)
	if target == "" || len(entries) == 0 {
		return nil, nil
	}
	hash := computeItemHash128(target)
	var f *os.File
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.flags&flagMask == 0 || e.itemHash != hash {
			continue
		}
		if f == nil {
			var err error
			f, err = os.Open(hotPath)
			if err != nil {
				return nil, err
			}
		}
		ev, err := preadEventAt(f, e)
		if err != nil {
			continue
		}
		if strings.TrimSpace(ev.ItemID) == target {
			return &ev, nil
		}
	}
	return nil, nil
}

// indexedTimelineScan performs reverse timeline pagination over compact 40-byte index entries
// and only preads the surviving JSONL lines (skipping superseded deltas in chatProjection mode).
func indexedTimelineScan(hotPath string, entries []eventIdxEntry, before string, size, pages int, mode timelineReadMode, next func([]EventEnvelope) bool) (bool, error) {
	firstSeqByHash := make(map[itemHash128]int64)
	lastFullByHash := make(map[itemHash128]int64)
	var zeroHash itemHash128
	for _, e := range entries {
		if e.flags&idxFlagTimelineItem == 0 || e.itemHash == zeroHash {
			continue
		}
		if prev, ok := firstSeqByHash[e.itemHash]; !ok || e.seq < prev {
			firstSeqByHash[e.itemHash] = e.seq
		}
		if mode == chatProjection && e.flags&idxFlagTimelineFull != 0 {
			if e.seq > lastFullByHash[e.itemHash] {
				lastFullByHash[e.itemHash] = e.seq
			}
		}
	}

	f, err := os.Open(hotPath)
	if err != nil {
		return false, err
	}
	defer f.Close()

	beforeTrimmed := strings.TrimSpace(before)
	hasBefore := false
	var beforeSeq int64
	if beforeTrimmed != "" {
		bHash := computeItemHash128(beforeTrimmed)
		found := false
		for _, e := range entries {
			if e.flags&idxFlagTimelineItem == 0 || e.itemHash != bHash {
				continue
			}
			ev, rErr := preadEventAt(f, e)
			if rErr != nil || strings.TrimSpace(ev.ItemID) != beforeTrimmed {
				continue
			}
			if !found || ev.Seq < beforeSeq {
				beforeSeq = ev.Seq
				found = true
			}
		}
		if !found {
			return false, NewError("chat_timeline_cursor_not_found", 400, nil)
		}
		hasBefore = true
	}

	type hashSeq struct {
		hash     itemHash128
		firstSeq int64
	}
	candidates := make([]hashSeq, 0, len(firstSeqByHash))
	for h, fs := range firstSeqByHash {
		if hasBefore && fs >= beforeSeq {
			continue
		}
		candidates = append(candidates, hashSeq{hash: h, firstSeq: fs})
	}
	slices.SortFunc(candidates, func(a, b hashSeq) int {
		return cmp.Compare(b.firstSeq, a.firstSeq)
	})

	want := size*pages + 1
	selectedHashes := make(map[itemHash128]struct{}, min(len(candidates), want))
	var minSeq int64
	if len(candidates) > 0 {
		limitIdx := min(len(candidates), want)
		cutoffSeq := candidates[limitIdx-1].firstSeq
		for _, c := range candidates {
			if len(selectedHashes) < want || c.firstSeq == cutoffSeq {
				selectedHashes[c.hash] = struct{}{}
				minSeq = c.firstSeq
			} else {
				break
			}
		}
	}
	if len(selectedHashes) == 0 {
		return false, nil
	}

	subset := make([]EventEnvelope, 0, len(selectedHashes)*2)
	for _, e := range entries {
		if e.flags&idxFlagTimelineItem == 0 || e.seq < minSeq {
			continue
		}
		if _, ok := selectedHashes[e.itemHash]; !ok {
			continue
		}
		if mode == chatProjection && e.flags&idxFlagTimelineDelta != 0 && e.seq <= lastFullByHash[e.itemHash] {
			continue
		}
		ev, rErr := preadEventAt(f, e)
		if rErr != nil {
			continue
		}
		subset = append(subset, ev)
	}

	// Reuse exact canonical key selection & event filtering for 100% parity.
	keys, err := timelineKeysFromEvents(subset, beforeTrimmed, want)
	if err != nil {
		return false, err
	}
	for len(keys) > 0 && pages > 0 {
		n := min(size, len(keys))
		pageEvents := timelineEventsFromSlice(subset, keys[:n], mode)
		keys = keys[n:]
		if !next(pageEvents) {
			break
		}
		pages--
	}
	return len(keys) > 0, nil
}

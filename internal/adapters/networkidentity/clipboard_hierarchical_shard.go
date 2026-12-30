package networkidentity

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/core/network"
)

const clipboardHierarchicalShardRows = 32768

var clipboardHierarchicalLanes = [...]string{
	"primary-disposition", "primary-exchange", "primary-confirmed", "primary-receipt", "primary-outbox", "aux-seq", "aux-page",
}

// ClipboardHierarchicalRowRef locates the COMPLETE original canonical row,
// including its LF, within a selected unit. It is not a history projection or
// an approval of the generation. Generation is resolved by the caller's root.
type ClipboardHierarchicalRowRef struct {
	Generation int64  `json:"generation,string"`
	Part       int64  `json:"part,string"`
	Offset     int64  `json:"offset,string"`
	Length     int64  `json:"length,string"`
	RowDigest  string `json:"rowDigest"`
}

type ClipboardHierarchicalIndexEntry struct {
	Key string                      `json:"key"`
	Row ClipboardHierarchicalRowRef `json:"row"`
}

type ClipboardHierarchicalShardHeader struct {
	Format  string  `json:"format"`
	Binding string  `json:"binding"`
	Lane    string  `json:"lane"`
	Lower   *string `json:"lower"`
	Upper   *string `json:"upper"`
	Records int64   `json:"records,string"`
}

func (r ClipboardHierarchicalRowRef) valid() bool {
	return r.Generation > 0 && r.Part > 0 && r.Offset >= 0 && r.Length > 0 &&
		r.Length <= metadataLookupLineLimit+1 && r.Offset <= segmentByteLimit-r.Length &&
		clipboardHierarchicalHex(r.RowDigest, 64, true)
}

// Shard keys enforce the lane-specific predicates; directory range keys alone
// deliberately do not. In particular scratch counter/tag6 is NOT aux-seq.
func clipboardHierarchicalShardKey(lane, key string) bool {
	if !clipboardHierarchicalHex(key, segmentIndexKeyBytes*2, false) {
		return false
	}
	raw, _ := hex.DecodeString(key)
	laneID := -1
	for i, name := range clipboardHierarchicalLanes {
		if lane == name {
			laneID = i
			break
		}
	}
	if laneID < 0 || raw[0] != byte(laneID+1) {
		return false
	}
	if laneID == 5 {
		seq := binary.BigEndian.Uint64(raw[1:9])
		return seq > 0 && seq <= 1<<63-1 && bytes.Equal(raw[9:], make([]byte, 95))
	}
	if !network.ValidNodeID(network.NodeID(raw[1:72])) {
		return false
	}
	if laneID == 6 {
		seq := binary.BigEndian.Uint64(raw[72:80])
		return seq > 0 && seq <= 1<<63-1 && bytes.Equal(raw[80:], make([]byte, 24))
	}
	id := string(raw[72:])
	if laneID == 0 {
		id = strings.TrimRight(id, "\x00")
		n, e := strconv.ParseInt(id, 10, 64)
		return e == nil && n > 0 && strconv.FormatInt(n, 10) == id
	}
	_, e := newArchiveLookupKey(metadataQueries[laneID].name, string(raw[1:72]), id)
	return e == nil
}

func (h ClipboardHierarchicalShardHeader) valid() bool {
	return h.Format == clipboardHierarchicalFormat+"/index-shard" &&
		clipboardHierarchicalHex(h.Binding, 64, true) && clipboardHierarchicalLane(h.Lane) &&
		h.Records >= 0 && h.Records <= clipboardHierarchicalShardRows &&
		(h.Lower == nil || clipboardHierarchicalShardKey(h.Lane, *h.Lower)) &&
		(h.Upper == nil || clipboardHierarchicalShardKey(h.Lane, *h.Upper)) &&
		(h.Lower == nil || h.Upper == nil || *h.Lower < *h.Upper) &&
		(h.Records != 0 || h.Lower == nil && h.Upper == nil)
}

func clipboardHierarchicalShardEntry(h ClipboardHierarchicalShardHeader, entry ClipboardHierarchicalIndexEntry, last string) bool {
	return entry.Row.valid() && clipboardHierarchicalShardKey(h.Lane, entry.Key) &&
		(last == "" || last < entry.Key) && (h.Lower == nil || *h.Lower <= entry.Key) &&
		(h.Upper == nil || entry.Key < *h.Upper)
}

func EncodeClipboardHierarchicalShard(h ClipboardHierarchicalShardHeader, entries []ClipboardHierarchicalIndexEntry) ([]byte, ClipboardHierarchicalRef, error) {
	if !h.valid() || int64(len(entries)) != h.Records {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	if e := encoder.Encode(h); e != nil {
		return nil, ClipboardHierarchicalRef{}, e
	}
	last := ""
	for _, entry := range entries {
		if !clipboardHierarchicalShardEntry(h, entry, last) {
			return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
		}
		if e := encoder.Encode(entry); e != nil {
			return nil, ClipboardHierarchicalRef{}, e
		}
		if int64(b.Len()) > clipboardHierarchicalRefLimit("index-shard") {
			return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalLimit
		}
		last = entry.Key
	}
	raw := b.Bytes()
	ref := ClipboardHierarchicalRef{Kind: "index-shard", ObjectDigest: clipboardHierarchicalDigest("index-shard", raw), ByteLength: int64(len(raw))}
	return raw, ref, nil
}

// ScanClipboardHierarchicalShard authenticates the entire bounded object before
// emitting entries, then checks every canonical JSONL row and exact EOF. A sink
// can receive a prefix on failure; nothing it consumes is admitted until this
// returns nil AND the caller completes its independent E/A comparison.
func ScanClipboardHierarchicalShard(ctx context.Context, raw []byte, ref ClipboardHierarchicalRef, binding, lane string, lower, upper *string, sink func(ClipboardHierarchicalIndexEntry) error) error {
	if ctx == nil || sink == nil || !clipboardHierarchicalValidRef(ref, "index-shard") {
		return ErrClipboardHierarchicalFormat
	}
	if int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(ref.Kind, raw) != ref.ObjectDigest {
		return ErrClipboardHierarchicalIntegrity
	}
	line := func() ([]byte, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		n := bytes.IndexByte(raw, '\n')
		// All new shard rows have fixed fields; their encoding is <2048B.
		if n < 0 || n > 2048 {
			return nil, ErrClipboardHierarchicalFormat
		}
		p := raw[:n+1]
		raw = raw[n+1:]
		return p, nil
	}
	header, e := line()
	if e != nil {
		return e
	}
	var h ClipboardHierarchicalShardHeader
	if clipboardHierarchicalJSON(header) != nil || clipboardHierarchicalDecode(header, &h) != nil || !h.valid() {
		return ErrClipboardHierarchicalFormat
	}
	canon, e := json.Marshal(h)
	if e != nil || !bytes.Equal(header, append(canon, '\n')) || h.Binding != binding || h.Lane != lane || !sameHierarchicalBoundary(h.Lower, lower) || !sameHierarchicalBoundary(h.Upper, upper) {
		return ErrClipboardHierarchicalFormat
	}
	last := ""
	for i := int64(0); i < h.Records; i++ {
		p, e := line()
		if e != nil {
			return e
		}
		var entry ClipboardHierarchicalIndexEntry
		if clipboardHierarchicalJSON(p) != nil || clipboardHierarchicalDecode(p, &entry) != nil || !clipboardHierarchicalShardEntry(h, entry, last) {
			return ErrClipboardHierarchicalFormat
		}
		canon, e := json.Marshal(entry)
		if e != nil || !bytes.Equal(p, append(canon, '\n')) {
			return ErrClipboardHierarchicalFormat
		}
		if e = sink(entry); e != nil {
			return e
		}
		last = entry.Key
	}
	if len(raw) != 0 {
		return ErrClipboardHierarchicalFormat
	}
	return ctx.Err()
}

func sameHierarchicalBoundary(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// The private sort record is an operation-owned authenticated scratch value,
// not another persisted history representation. Unused bytes stay zero.
func hierarchicalLocatorPayload(r ClipboardHierarchicalRowRef) runtimeDiskPayload {
	var p runtimeDiskPayload
	for i, n := range []int64{r.Generation, r.Part, r.Offset, r.Length} {
		putRuntimeInt(p[:], i, n)
	}
	digest, _ := hex.DecodeString(r.RowDigest)
	copy(p[32:64], digest)
	return p
}
func hierarchicalLocatorRow(p runtimeDiskPayload) (ClipboardHierarchicalRowRef, error) {
	r := ClipboardHierarchicalRowRef{getRuntimeInt(p[:], 0), getRuntimeInt(p[:], 1), getRuntimeInt(p[:], 2), getRuntimeInt(p[:], 3), hex.EncodeToString(p[32:64])}
	if !r.valid() || !bytes.Equal(p[64:], make([]byte, 32)) {
		return ClipboardHierarchicalRowRef{}, ErrClipboardHierarchicalFormat
	}
	return r, nil
}

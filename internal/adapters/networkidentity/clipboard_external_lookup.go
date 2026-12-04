package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

// Bounded streaming parser for the existing canonical JSONL format. The
// verifier hashes exactly the same chunks sent to Write; no second read or
// early return on a matching row. Results escape only after full SHA and
// lease/path validation. A single row is bounded by the export's 4096-byte
// approval limit (base64 plus fixed-size metadata).
const metadataLookupLineLimit = 8192

type archiveLookupKey struct {
	kind   int
	node   string
	id     string
	cursor int64
}

func newArchiveLookupKey(kind, node, id string) (archiveLookupKey, error) {
	if !network.ValidNodeID(network.NodeID(node)) {
		return archiveLookupKey{}, errMetadataArchive
	}
	for i, spec := range metadataQueries {
		if spec.name != kind {
			continue
		}
		k := archiveLookupKey{kind: i, node: node, id: id}
		switch spec.types[1] {
		case 'i':
			n, e := strconv.ParseInt(id, 10, 64)
			if e != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
				return archiveLookupKey{}, errMetadataArchive
			}
			k.cursor = n
		default:
			if !archiveField(id, spec.types[1]) {
				return archiveLookupKey{}, errMetadataArchive
			}
		}
		return k, nil
	}
	return archiveLookupKey{}, errMetadataArchive
}

type archiveLookupParser struct {
	ctx              context.Context
	binding          string
	record           wire.MetadataArchiveRecord
	key              archiveLookupKey
	buf              []byte
	header           bool
	counts           [5]int64
	lastKind         int
	lastNode, lastID string
	lastNumber       int64
	nodeRows         int
	// Bounded by the independently cataloged global row caps. Exchange
	// membership is needed for confirmed-history joins; outbox order is seq,
	// not its independent (issuer,message_id) uniqueness key.
	exchange           map[[2]string]int64
	outbox             map[[2]string]struct{}
	outboxIssuerCounts map[string]int
	found              bool
	rowDigest          string
	// Only the selected receipt tuple is retained for cross-store comparison.
	receiptDigest [32]byte
	receiptExpiry int64
	receiptSink   func(string, string, []byte, int64) error
	historySink   func(int, []any) error
	diskIndex     *segmentDiskIndex
	rowSink       func(int, []any, []byte) error
}
type metadataLookupHeader struct {
	Format     string `json:"format"`
	Binding    string `json:"binding"`
	Revision   int64  `json:"revision,string"`
	Checkpoint string `json:"checkpoint"`
}
type metadataLookupRow struct {
	Table  string            `json:"table"`
	Values []json.RawMessage `json:"values"`
}

func (p *archiveLookupParser) Write(b []byte) (int, error) {
	original := len(b)
	for len(b) > 0 {
		if e := p.ctx.Err(); e != nil {
			return 0, e
		}
		n := bytes.IndexByte(b, '\n')
		if n < 0 {
			if len(b) > metadataLookupLineLimit-len(p.buf) {
				return 0, errMetadataArchive
			}
			p.buf = append(p.buf, b...)
			break
		}
		if n > metadataLookupLineLimit-len(p.buf) {
			return 0, errMetadataArchive
		}
		p.buf = append(p.buf, b[:n]...)
		if e := p.line(p.buf); e != nil {
			return 0, e
		}
		p.buf = p.buf[:0]
		b = b[n+1:]
	}
	return original, nil
}
func (p *archiveLookupParser) line(raw []byte) error {
	if !p.header {
		expected := metadataLookupHeader{"aih-clipboard-metadata-archive/1", p.binding, p.record.Revision, p.record.CheckpointDigest}
		canon, e := json.Marshal(expected)
		if e != nil || !bytes.Equal(raw, canon) {
			return errMetadataArchive
		}
		p.header = true
		return nil
	}
	var row metadataLookupRow
	if json.Unmarshal(raw, &row) != nil {
		return errMetadataArchive
	}
	kind := -1
	for i, spec := range metadataQueries {
		if row.Table == spec.name {
			kind = i
			break
		}
	}
	if kind < 0 || kind < p.lastKind {
		return errMetadataArchive
	}
	spec := metadataQueries[kind]
	if len(row.Values) != len(spec.types) || p.counts[kind] >= p.record.Counts[kind] {
		return errMetadataArchive
	}
	values := make([]any, len(spec.types))
	for i, t := range []byte(spec.types) {
		switch t {
		case 'i':
			var n int64
			if json.Unmarshal(row.Values[i], &n) != nil {
				return errMetadataArchive
			}
			values[i] = n
		case 'd', 'a':
			var v []byte
			if json.Unmarshal(row.Values[i], &v) != nil {
				return errMetadataArchive
			}
			values[i] = v
		default:
			var v string
			if json.Unmarshal(row.Values[i], &v) != nil {
				return errMetadataArchive
			}
			values[i] = v
		}
		if !archiveField(values[i], t) {
			return errMetadataArchive
		}
	}
	if !validMetadataArchiveRow(row.Table, values) {
		return errMetadataArchive
	}
	// Re-encode the typed values: rejects null integers, duplicate fields,
	// alternate encodings, noncanonical base64, and unknown fields.
	canon, e := json.Marshal(struct {
		Table  string `json:"table"`
		Values []any  `json:"values"`
	}{row.Table, values})
	if e != nil || !bytes.Equal(raw, canon) {
		return errMetadataArchive
	}
	if !p.checkOrder(kind, values) {
		return errMetadataArchive
	}
	if p.diskIndex != nil {
		if e = p.diskIndex.add(kind, values, raw); e != nil {
			return e
		}
	}
	if p.rowSink != nil {
		if e = p.rowSink(kind, values, raw); e != nil {
			return e
		}
	}
	p.counts[kind]++
	if p.historySink != nil {
		if e = p.historySink(kind, values); e != nil {
			return e
		}
	}

	if kind == 3 && p.receiptSink != nil {
		if e = p.receiptSink(values[0].(string), values[1].(string), values[2].([]byte), values[3].(int64)); e != nil {
			return e
		}
	}

	if kind != p.key.kind || values[0].(string) != p.key.node {
		return nil
	}
	if kind == 0 {
		if values[1].(int64) != p.key.cursor {
			return nil
		}
	} else if values[1].(string) != p.key.id {
		return nil
	}
	if p.found {
		return errMetadataArchive
	}
	p.found = true
	sum := sha256.Sum256(raw)
	p.rowDigest = hex.EncodeToString(sum[:])
	if kind == 3 {
		copy(p.receiptDigest[:], values[2].([]byte))
		p.receiptExpiry = values[3].(int64)
	}
	return nil
}

// Match the exporter ordering for every row, including unrelated keys.
func (p *archiveLookupParser) checkOrder(kind int, v []any) bool {
	if kind != p.lastKind {
		p.lastNode, p.lastID = "", ""
		p.lastNumber = 0
		p.nodeRows = 0
		p.lastKind = kind
	}
	node := v[0].(string)
	if kind == 4 {
		seq := v[2].(int64)
		if seq <= p.lastNumber {
			return false
		}
		p.lastNumber = seq
		if p.diskIndex != nil {
			return true
		}
		if p.outbox == nil {
			p.outbox = make(map[[2]string]struct{})
			p.outboxIssuerCounts = make(map[string]int)
		}
		k := [2]string{node, v[1].(string)}
		if _, ok := p.outbox[k]; ok {
			return false
		}
		if p.outboxIssuerCounts[node] >= 16384 {
			return false
		}
		p.outbox[k] = struct{}{}
		p.outboxIssuerCounts[node]++
		return true
	}
	if node < p.lastNode {
		return false
	}
	if node != p.lastNode {
		p.lastNode = node
		p.lastID = ""
		p.lastNumber = 0
		p.nodeRows = 0
	}
	if p.nodeRows >= 16384 {
		return false
	}
	p.nodeRows++
	if kind == 0 {
		cursor := v[1].(int64)
		if cursor <= p.lastNumber {
			return false
		}
		p.lastNumber = cursor
		return true
	}
	id := v[1].(string)
	if id <= p.lastID {
		return false
	}
	p.lastID = id
	if p.diskIndex != nil {
		return true
	}
	k := [2]string{node, id}
	switch kind {
	case 1:
		if p.exchange == nil {
			p.exchange = make(map[[2]string]int64)
		}
		p.exchange[k] = v[2].(int64)
	case 2:
		epoch, ok := p.exchange[k]
		if !ok || epoch != 0 {
			return false
		}
	}
	return true
}

func (p *archiveLookupParser) finish() (wire.MetadataArchiveLookup, error) {
	if !p.header || len(p.buf) != 0 || p.counts != p.record.Counts {
		return wire.MetadataArchiveLookup{}, errMetadataArchive
	}
	if e := p.ctx.Err(); e != nil {
		return wire.MetadataArchiveLookup{}, e
	}
	return wire.MetadataArchiveLookup{Revision: p.record.Revision, ArchiveDigest: p.record.Digest, Kind: metadataQueries[p.key.kind].name, NodeID: p.key.node, Key: p.key.id, Found: p.found, RowDigest: p.rowDigest}, nil
}

func lookupRegisteredMetadata(ctx context.Context, root, dir string, w *witnessOwner, rev int64, key archiveLookupKey) (parser *archiveLookupParser, result wire.MetadataArchiveLookup, err error) {
	record, e := findArchive(ctx, w, rev)
	if e != nil {
		return nil, result, e
	}
	d, e := openArchiveDirectory(root, w.path, dir)
	if e != nil {
		return nil, result, e
	}
	defer func() {
		err = errors.Join(err, d.lease.Close())
		if err != nil {
			parser = nil
			result = wire.MetadataArchiveLookup{}
		}
	}()
	p := &archiveLookupParser{ctx: ctx, binding: w.binding, record: record, key: key}
	if e = verifyArchiveFile(ctx, d, record, p); e != nil {
		return nil, result, e
	}
	result, e = p.finish()
	if e != nil {
		return nil, result, e
	}
	return p, result, nil
}

// LookupMetadataArchive authenticates membership in precisely one registered
// historical snapshot. It cannot establish current completeness, even on a
// miss. It does not open the protected database or change startup authority.
func LookupMetadataArchive(ctx context.Context, root, required, dir string, rev int64, kind, node, id string) (result wire.MetadataArchiveLookup, err error) {
	key, e := newArchiveLookupKey(kind, node, id)
	if e != nil || rev <= 0 {
		return result, errMetadataArchive
	}
	err = withMetadataArchiveWitness(ctx, root, required, func(_ os.FileInfo, _ *os.File, w *witnessOwner) (e error) {
		_, result, e = lookupRegisteredMetadata(ctx, root, dir, w, rev, key)
		return e
	})
	if err != nil {
		return wire.MetadataArchiveLookup{}, err
	}
	return result, nil
}

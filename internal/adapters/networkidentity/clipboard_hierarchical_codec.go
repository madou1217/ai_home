package networkidentity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// This is the directory-byte slice of the w7-pc1 candidate, not a registered
// storage layout or an authority/admission implementation. Leaf payloads,
// index-shard records and the independent F0-F5 verification remain separate.
const (
	clipboardHierarchicalFormat    = "w7-pc1"
	clipboardHierarchicalPageBytes = 65536
	clipboardHierarchicalFanout    = 128
	clipboardHierarchicalLevels    = 8
)

var (
	ErrClipboardHierarchicalFormat    = errors.New("clipboard_hierarchical_format_invalid")
	ErrClipboardHierarchicalLimit     = errors.New("clipboard_hierarchical_resource_limit")
	ErrClipboardHierarchicalIntegrity = errors.New("clipboard_hierarchical_integrity_invalid")
	ErrClipboardHierarchicalClosed    = errors.New("clipboard_hierarchical_iterator_closed")
)

// ClipboardHierarchicalRef uses the new domain-separated digest, not a legacy
// archive/row/manifest digest. ByteLength is a canonical decimal JSON string.
// A well-formed reference alone authenticates neither a root nor its payload.
type ClipboardHierarchicalRef struct {
	Kind         string `json:"kind"`
	ObjectDigest string `json:"objectDigest"`
	ByteLength   int64  `json:"byteLength,string"`
}

type ClipboardHierarchicalPoint struct {
	Key   string                   `json:"key"`
	Value ClipboardHierarchicalRef `json:"value"`
}

type ClipboardHierarchicalBranch struct {
	Upper *string                  `json:"upper"`
	Child ClipboardHierarchicalRef `json:"child"`
}

// ClipboardHierarchicalPage is an in-memory sum type. Set exactly one of Tree
// (authority/provenance/segments) and Lane (one of the seven index namespaces).
// Point leaves require a non-nil Points slice; every other page requires a
// non-nil Branches slice. The unused slice must be nil. Bounds are half-open;
// nil denotes the corresponding infinity, never a data key. Inputs must not
// be mutated concurrently with encoding.
type ClipboardHierarchicalPage struct {
	Binding  string
	Tree     string
	Lane     string
	Level    int64
	Lower    *string
	Upper    *string
	Points   []ClipboardHierarchicalPoint
	Branches []ClipboardHierarchicalBranch
}

type clipboardHierarchicalPageWire struct {
	Format  string          `json:"format"`
	Binding string          `json:"binding"`
	Tree    string          `json:"tree"`
	Level   int64           `json:"level,string"`
	Lower   *string         `json:"lower"`
	Upper   *string         `json:"upper"`
	Entries json.RawMessage `json:"entries"`
}

type clipboardHierarchicalIndexPageWire struct {
	Format  string          `json:"format"`
	Binding string          `json:"binding"`
	Lane    string          `json:"lane"`
	Level   int64           `json:"level,string"`
	Lower   *string         `json:"lower"`
	Upper   *string         `json:"upper"`
	Entries json.RawMessage `json:"entries"`
}

func clipboardHierarchicalHex(s string, size int, nonzero bool) bool {
	if len(s) != size {
		return false
	}
	anyNonzero := false
	for i := range s {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
		anyNonzero = anyNonzero || c != '0'
	}
	return !nonzero || anyNonzero
}

func clipboardHierarchicalRefLimit(kind string) int64 {
	switch kind {
	case "root", "source-anchor", "copy-set", "policy", "page", "index-page", "unit", "archive", "provenance-item":
		return clipboardHierarchicalPageBytes
	case "index-shard":
		return 16 << 20
	case "legacy-head":
		return 32768
	case "legacy-catalog-record":
		return 4096
	case "legacy-manifest":
		return 512 << 10
	case "legacy-part":
		return 2 << 20
	default:
		return 0
	}
}

func clipboardHierarchicalValidRef(ref ClipboardHierarchicalRef, kind string) bool {
	limit := clipboardHierarchicalRefLimit(kind)
	return limit != 0 && ref.Kind == kind && ref.ByteLength > 0 && ref.ByteLength <= limit &&
		clipboardHierarchicalHex(ref.ObjectDigest, 64, true)
}

func clipboardHierarchicalDigest(kind string, raw []byte) string {
	h := sha256.New()
	h.Write([]byte(clipboardHierarchicalFormat + "\x00" + kind + "\x00"))
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

func clipboardHierarchicalLane(lane string) bool {
	switch lane {
	case "primary-disposition", "primary-exchange", "primary-confirmed", "primary-receipt", "primary-outbox", "aux-seq", "aux-page":
		return true
	default:
		return false
	}
}

func (p ClipboardHierarchicalPage) kind() string {
	if p.Tree != "" && p.Lane == "" {
		switch p.Tree {
		case "authority", "provenance", "segments":
			return "page"
		}
	}
	if p.Tree == "" && clipboardHierarchicalLane(p.Lane) {
		return "index-page"
	}
	return ""
}

func (p ClipboardHierarchicalPage) validKey(key string) bool {
	if p.Lane != "" {
		// Directory boundaries are K104 byte strings, not row records. Lane
		// tag/padding and legacy key predicates must be checked by the shard
		// codec; do not silently turn this directory parser into that proof.
		return clipboardHierarchicalHex(key, 208, false)
	}
	if p.Tree == "provenance" {
		return clipboardHierarchicalHex(key, 64, true)
	}
	if !clipboardHierarchicalHex(key, 16, true) {
		return false
	}
	n, err := strconv.ParseUint(key, 16, 63)
	return err == nil && n > 0
}

func clipboardHierarchicalSameBound(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func (p ClipboardHierarchicalPage) validate() error {
	if p.kind() == "" || !clipboardHierarchicalHex(p.Binding, 64, true) || p.Level < 0 || p.Level >= clipboardHierarchicalLevels {
		return ErrClipboardHierarchicalFormat
	}
	if p.Lower != nil && !p.validKey(*p.Lower) || p.Upper != nil && !p.validKey(*p.Upper) ||
		p.Lower != nil && p.Upper != nil && *p.Lower >= *p.Upper {
		return ErrClipboardHierarchicalFormat
	}
	if p.Tree != "" && p.Level == 0 {
		if p.Points == nil || p.Branches != nil || len(p.Points) > clipboardHierarchicalFanout {
			return ErrClipboardHierarchicalFormat
		}
		if len(p.Points) == 0 && (p.Lower != nil || p.Upper != nil || p.Tree == "segments") {
			return ErrClipboardHierarchicalFormat
		}
		kind := map[string]string{"authority": "unit", "provenance": "provenance-item", "segments": "legacy-part"}[p.Tree]
		for i, entry := range p.Points {
			if !p.validKey(entry.Key) || !clipboardHierarchicalValidRef(entry.Value, kind) ||
				p.Tree == "provenance" && entry.Key != entry.Value.ObjectDigest ||
				p.Lower != nil && entry.Key < *p.Lower || p.Upper != nil && entry.Key >= *p.Upper ||
				i > 0 && p.Points[i-1].Key >= entry.Key {
				return ErrClipboardHierarchicalFormat
			}
		}
		return nil
	}
	if p.Points != nil || p.Branches == nil || len(p.Branches) == 0 || len(p.Branches) > clipboardHierarchicalFanout {
		return ErrClipboardHierarchicalFormat
	}
	kind := p.kind()
	if p.Lane != "" && p.Level == 0 {
		kind = "index-shard"
	}
	lower := p.Lower
	for i, entry := range p.Branches {
		if !clipboardHierarchicalValidRef(entry.Child, kind) || entry.Upper != nil && !p.validKey(*entry.Upper) ||
			entry.Upper == nil && i != len(p.Branches)-1 ||
			lower != nil && entry.Upper != nil && *lower >= *entry.Upper {
			return ErrClipboardHierarchicalFormat
		}
		if i == len(p.Branches)-1 && !clipboardHierarchicalSameBound(entry.Upper, p.Upper) {
			return ErrClipboardHierarchicalFormat
		}
		lower = entry.Upper
	}
	return nil
}

// clipboardHierarchicalJSON checks duplicate keys before typed decoding. Token,
// nesting, member and array limits bound parser work as well as encoded bytes.
// Only new directory objects enter here, never legacy payloads with old codecs.
func clipboardHierarchicalJSON(raw []byte) error {
	if len(raw) == 0 || len(raw) > clipboardHierarchicalPageBytes {
		return ErrClipboardHierarchicalLimit
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	tokens := 4096
	var value func(int) error
	value = func(depth int) error {
		if depth > 16 || tokens == 0 {
			return ErrClipboardHierarchicalLimit
		}
		tokens--
		t, err := d.Token()
		if err != nil {
			return ErrClipboardHierarchicalFormat
		}
		switch t {
		case json.Delim('{'):
			seen := make(map[string]struct{}, 8)
			for d.More() {
				if len(seen) == 16 || tokens == 0 {
					return ErrClipboardHierarchicalLimit
				}
				tokens--
				t, err := d.Token()
				key, ok := t.(string)
				if err != nil || !ok {
					return ErrClipboardHierarchicalFormat
				}
				if _, duplicate := seen[key]; duplicate {
					return ErrClipboardHierarchicalFormat
				}
				seen[key] = struct{}{}
				if err := value(depth + 1); err != nil {
					return err
				}
			}
			if tokens == 0 {
				return ErrClipboardHierarchicalLimit
			}
			tokens--
			end, err := d.Token()
			if err != nil || end != json.Delim('}') {
				return ErrClipboardHierarchicalFormat
			}
		case json.Delim('['):
			count := 0
			for d.More() {
				if count == clipboardHierarchicalFanout {
					return ErrClipboardHierarchicalLimit
				}
				count++
				if err := value(depth + 1); err != nil {
					return err
				}
			}
			if tokens == 0 {
				return ErrClipboardHierarchicalLimit
			}
			tokens--
			end, err := d.Token()
			if err != nil || end != json.Delim(']') {
				return ErrClipboardHierarchicalFormat
			}
		default:
			if _, number := t.(json.Number); number {
				return ErrClipboardHierarchicalFormat
			}
			if _, delim := t.(json.Delim); delim {
				return ErrClipboardHierarchicalFormat
			}
		}
		return nil
	}
	if err := value(0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrClipboardHierarchicalFormat
	}
	return nil
}

func clipboardHierarchicalDecode(raw []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return ErrClipboardHierarchicalFormat
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return ErrClipboardHierarchicalFormat
	}
	return nil
}

// EncodeClipboardHierarchicalPage emits exactly canonical JSON plus one LF.
// It neither writes a file nor installs/registers a format or authority root.
func EncodeClipboardHierarchicalPage(p ClipboardHierarchicalPage) ([]byte, ClipboardHierarchicalRef, error) {
	if err := p.validate(); err != nil {
		return nil, ClipboardHierarchicalRef{}, err
	}
	var entries []byte
	var err error
	if p.Points != nil {
		entries, err = json.Marshal(p.Points)
	} else {
		entries, err = json.Marshal(p.Branches)
	}
	if err != nil {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	kind := p.kind()
	var raw []byte
	if kind == "page" {
		raw, err = json.Marshal(clipboardHierarchicalPageWire{clipboardHierarchicalFormat + "/page", p.Binding, p.Tree, p.Level, p.Lower, p.Upper, entries})
	} else {
		raw, err = json.Marshal(clipboardHierarchicalIndexPageWire{clipboardHierarchicalFormat + "/index-page", p.Binding, p.Lane, p.Level, p.Lower, p.Upper, entries})
	}
	if err != nil {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	if len(raw) >= clipboardHierarchicalPageBytes {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalLimit
	}
	raw = append(raw, '\n')
	return raw, ClipboardHierarchicalRef{kind, clipboardHierarchicalDigest(kind, raw), int64(len(raw))}, nil
}

// DecodeClipboardHierarchicalPage checks exact length, the new digest domain,
// bounded duplicate-aware JSON, all local invariants and byte-for-byte typed
// canonical encoding. It owns decoded fields; it does not retain the input.
// Caller-supplied references still require independent root authentication.
func DecodeClipboardHierarchicalPage(raw []byte, ref ClipboardHierarchicalRef) (ClipboardHierarchicalPage, error) {
	var p ClipboardHierarchicalPage
	if (ref.Kind != "page" && ref.Kind != "index-page") || !clipboardHierarchicalValidRef(ref, ref.Kind) {
		return p, ErrClipboardHierarchicalFormat
	}
	if len(raw) != int(ref.ByteLength) || clipboardHierarchicalDigest(ref.Kind, raw) != ref.ObjectDigest {
		return p, ErrClipboardHierarchicalIntegrity
	}
	if err := clipboardHierarchicalJSON(raw); err != nil {
		return p, err
	}
	var entries json.RawMessage
	if ref.Kind == "page" {
		var w clipboardHierarchicalPageWire
		if err := clipboardHierarchicalDecode(raw, &w); err != nil || w.Format != clipboardHierarchicalFormat+"/page" {
			return p, ErrClipboardHierarchicalFormat
		}
		p.Binding, p.Tree, p.Level, p.Lower, p.Upper = w.Binding, w.Tree, w.Level, w.Lower, w.Upper
		entries = w.Entries
	} else {
		var w clipboardHierarchicalIndexPageWire
		if err := clipboardHierarchicalDecode(raw, &w); err != nil || w.Format != clipboardHierarchicalFormat+"/index-page" {
			return p, ErrClipboardHierarchicalFormat
		}
		p.Binding, p.Lane, p.Level, p.Lower, p.Upper = w.Binding, w.Lane, w.Level, w.Lower, w.Upper
		entries = w.Entries
	}
	if p.Tree != "" && p.Level == 0 {
		if err := clipboardHierarchicalDecode(entries, &p.Points); err != nil {
			return ClipboardHierarchicalPage{}, err
		}
	} else {
		if err := clipboardHierarchicalDecode(entries, &p.Branches); err != nil {
			return ClipboardHierarchicalPage{}, err
		}
	}
	canonical, _, err := EncodeClipboardHierarchicalPage(p)
	if err != nil {
		return ClipboardHierarchicalPage{}, err
	}
	if !bytes.Equal(raw, canonical) {
		return ClipboardHierarchicalPage{}, ErrClipboardHierarchicalFormat
	}
	return p, nil
}

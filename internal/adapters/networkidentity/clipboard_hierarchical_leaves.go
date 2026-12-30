package networkidentity

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// These candidate leaves retain the original typed legacy source/generation
// fields. Encoding them neither registers a layout nor selects an authority.
// Manifest/part payloads remain complete original bytes with original digests.
type ClipboardHierarchicalArchive struct {
	Format       string                     `json:"format"`
	Binding      string                     `json:"binding"`
	LegacySource wire.MetadataArchiveRecord `json:"legacySource"`
	Manifest     ClipboardHierarchicalRef   `json:"manifest"`
	Parts        ClipboardHierarchicalRef   `json:"parts"`
}

type ClipboardHierarchicalUnit struct {
	Format           string                         `json:"format"`
	Binding          string                         `json:"binding"`
	Generation       int64                          `json:"generation,string"`
	Epoch            int64                          `json:"epoch,string"`
	Previous         *ClipboardHierarchicalRef      `json:"previous"`
	Archive          ClipboardHierarchicalRef       `json:"archive"`
	Origin           string                         `json:"origin"`
	LegacyGeneration *wire.HistorySegmentGeneration `json:"legacyGeneration"`
}

func (a ClipboardHierarchicalArchive) valid() bool {
	return a.Format == clipboardHierarchicalFormat+"/archive" && clipboardHierarchicalHex(a.Binding, 64, true) &&
		boundedRolloverRecord(a.LegacySource) && clipboardHierarchicalValidRef(a.Manifest, "legacy-manifest") && clipboardHierarchicalValidRef(a.Parts, "page")
}

// Preserve baseline/repack's REAL predecessor. A selected rebased baseline
// may have a nonzero legacy predecessor even though the import Unit is #1.
func hierarchicalLegacyGenerationValid(binding string, g wire.HistorySegmentGeneration) bool {
	if !boundedRolloverRecord(g.Source) || !clipboardHierarchicalHex(g.ManifestDigest, 64, true) ||
		!clipboardHierarchicalHex(g.PreviousDigest, 64, false) || !clipboardHierarchicalHex(g.DeltaDigest, 64, true) ||
		!clipboardHierarchicalHex(g.Digest, 64, true) || g.DeltaCounts != g.Source.Counts || g.DeltaBytes < 0 || g.DeltaBytes >= g.Source.Bytes {
		return false
	}
	var digest string
	var err error
	if g.PreviousDigest == strings.Repeat("0", 64) {
		digest, err = segmentChainCommitment(binding, g)
	} else {
		digest, err = segmentAppendCommitment(binding, g)
	}
	return err == nil && digest == g.Digest
}

func (u ClipboardHierarchicalUnit) valid() bool {
	if u.Format != clipboardHierarchicalFormat+"/unit" || !clipboardHierarchicalHex(u.Binding, 64, true) ||
		u.Generation <= 0 || u.Epoch <= 0 || u.Epoch > u.Generation || !clipboardHierarchicalValidRef(u.Archive, "archive") ||
		(u.Generation == 1) != (u.Previous == nil) || u.Previous != nil && !clipboardHierarchicalValidRef(*u.Previous, "unit") {
		return false
	}
	switch u.Origin {
	case "selected-v10":
		return u.LegacyGeneration != nil && hierarchicalLegacyGenerationValid(u.Binding, *u.LegacyGeneration)
	case "native-delta":
		return u.LegacyGeneration == nil // actual nonzero delta/root transition is a separate admission gate
	default:
		return false
	}
}

func encodeHierarchicalLeaf(value any, kind string) ([]byte, ClipboardHierarchicalRef, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, ClipboardHierarchicalRef{}, err
	}
	raw = append(raw, '\n')
	if int64(len(raw)) > clipboardHierarchicalRefLimit(kind) {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalLimit
	}
	return raw, ClipboardHierarchicalRef{Kind: kind, ObjectDigest: clipboardHierarchicalDigest(kind, raw), ByteLength: int64(len(raw))}, nil
}
func hierarchicalLeafBytes(raw []byte, ref ClipboardHierarchicalRef, kind string) error {
	if !clipboardHierarchicalValidRef(ref, kind) {
		return ErrClipboardHierarchicalFormat
	}
	if int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(kind, raw) != ref.ObjectDigest {
		return ErrClipboardHierarchicalIntegrity
	}
	return hierarchicalLeafJSON(raw)
}

func EncodeClipboardHierarchicalArchive(a ClipboardHierarchicalArchive) ([]byte, ClipboardHierarchicalRef, error) {
	if !a.valid() {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	return encodeHierarchicalLeaf(a, "archive")
}
func DecodeClipboardHierarchicalArchive(raw []byte, ref ClipboardHierarchicalRef) (ClipboardHierarchicalArchive, error) {
	var a ClipboardHierarchicalArchive
	if err := hierarchicalLeafBytes(raw, ref, "archive"); err != nil {
		return a, err
	}
	if clipboardHierarchicalDecode(raw, &a) != nil || !a.valid() {
		return ClipboardHierarchicalArchive{}, ErrClipboardHierarchicalFormat
	}
	canonical, _, err := EncodeClipboardHierarchicalArchive(a)
	if err != nil || !bytes.Equal(raw, canonical) {
		return ClipboardHierarchicalArchive{}, ErrClipboardHierarchicalFormat
	}
	return a, nil
}
func EncodeClipboardHierarchicalUnit(u ClipboardHierarchicalUnit) ([]byte, ClipboardHierarchicalRef, error) {
	if !u.valid() {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	return encodeHierarchicalLeaf(u, "unit")
}
func DecodeClipboardHierarchicalUnit(raw []byte, ref ClipboardHierarchicalRef) (ClipboardHierarchicalUnit, error) {
	var u ClipboardHierarchicalUnit
	if err := hierarchicalLeafBytes(raw, ref, "unit"); err != nil {
		return u, err
	}
	if clipboardHierarchicalDecode(raw, &u) != nil || !u.valid() {
		return ClipboardHierarchicalUnit{}, ErrClipboardHierarchicalFormat
	}
	canonical, _, err := EncodeClipboardHierarchicalUnit(u)
	if err != nil || !bytes.Equal(raw, canonical) {
		return ClipboardHierarchicalUnit{}, ErrClipboardHierarchicalFormat
	}
	return u, nil
}

// Mixed leaves have a deliberately narrower exception to the pure directory
// number rule. ONLY the exact original wire integer positions accept JSON
// numbers. All new counters stay canonical D strings; duplicates are rejected
// recursively BEFORE typed decoding, including in nested legacy objects.
func hierarchicalLeafJSON(raw []byte) error {
	if len(raw) == 0 || len(raw) > clipboardHierarchicalPageBytes {
		return ErrClipboardHierarchicalLimit
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	tokens := 4096
	var value func(int, string) error
	value = func(depth int, path string) error {
		if depth > 16 || tokens == 0 {
			return ErrClipboardHierarchicalLimit
		}
		tokens--
		token, e := decoder.Token()
		if e != nil {
			return ErrClipboardHierarchicalFormat
		}
		switch token {
		case json.Delim('{'):
			seen := make(map[string]struct{}, 8)
			for decoder.More() {
				if len(seen) == 16 || tokens == 0 {
					return ErrClipboardHierarchicalLimit
				}
				tokens--
				token, e := decoder.Token()
				key, ok := token.(string)
				if e != nil || !ok {
					return ErrClipboardHierarchicalFormat
				}
				if _, duplicate := seen[key]; duplicate {
					return ErrClipboardHierarchicalFormat
				}
				seen[key] = struct{}{}
				if e = value(depth+1, path+"/"+key); e != nil {
					return e
				}
			}
			if tokens == 0 {
				return ErrClipboardHierarchicalLimit
			}
			tokens--
			end, e := decoder.Token()
			if e != nil || end != json.Delim('}') {
				return ErrClipboardHierarchicalFormat
			}
		case json.Delim('['):
			switch path {
			case "/legacySource/counts", "/legacyGeneration/source/counts", "/legacyGeneration/deltaCounts":
			default:
				return ErrClipboardHierarchicalFormat
			}
			count := 0
			for decoder.More() {
				if count == 5 {
					return ErrClipboardHierarchicalFormat
				}
				count++
				if e = value(depth+1, path+"/#"); e != nil {
					return e
				}
			}
			if count != 5 {
				return ErrClipboardHierarchicalFormat
			}
			if tokens == 0 {
				return ErrClipboardHierarchicalLimit
			}
			tokens--
			end, e := decoder.Token()
			if e != nil || end != json.Delim(']') {
				return ErrClipboardHierarchicalFormat
			}
		default:
			if _, number := token.(json.Number); number {
				switch path {
				case "/legacySource/version", "/legacySource/bytes", "/legacySource/counts/#",
					"/legacyGeneration/source/version", "/legacyGeneration/source/bytes", "/legacyGeneration/source/counts/#",
					"/legacyGeneration/deltaBytes", "/legacyGeneration/deltaCounts/#":
				default:
					return ErrClipboardHierarchicalFormat
				}
			}
			if _, delim := token.(json.Delim); delim {
				return ErrClipboardHierarchicalFormat
			}
		}
		return nil
	}
	if e := value(0, ""); e != nil {
		return e
	}
	if _, e := decoder.Token(); e != io.EOF {
		return ErrClipboardHierarchicalFormat
	}
	return nil
}

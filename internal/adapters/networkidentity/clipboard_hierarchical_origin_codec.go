package networkidentity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const hierarchicalOriginFormat = "aih-clipboard-hierarchical-origin/1"
const hierarchicalOriginApprovalFormat = "aih-clipboard-hierarchical-origin-approval/1"

// The approval is operational input, NOT a root-selection credential. Its
// complete inventory is compared with the actual leased witness catalog.
// Explicit catalog-only preserves the record, not a claim of recoverable bytes.
type ClipboardHierarchicalOriginChoice struct {
	Record       wire.MetadataArchiveRecord `json:"record"`
	Availability string                     `json:"availability"`
}
type ClipboardHierarchicalOriginApproval struct {
	Format          string                              `json:"format"`
	Binding         string                              `json:"binding"`
	StageSeal       string                              `json:"stageSeal"`
	WitnessRevision int64                               `json:"witnessRevision,string"`
	Inventory       []ClipboardHierarchicalOriginChoice `json:"inventory"`
}

func (a ClipboardHierarchicalOriginApproval) valid() bool {
	if a.Format != hierarchicalOriginApprovalFormat || !clipboardHierarchicalHex(a.Binding, 64, true) || !clipboardHierarchicalHex(a.StageSeal, 64, true) || a.WitnessRevision <= 0 || a.Inventory == nil || len(a.Inventory) == 0 || len(a.Inventory) > clipboardHierarchicalFanout || 2*len(a.Inventory)+3 > hierarchicalStageObjectLimit {
		return false
	}
	var previous int64
	for _, c := range a.Inventory {
		if !validArchiveRecord(c.Record) || c.Record.Revision <= previous || c.Record.Revision > a.WitnessRevision || c.Availability != "bytes-retained" && c.Availability != "catalog-only" {
			return false
		}
		previous = c.Record.Revision
	}
	return true
}
func DecodeClipboardHierarchicalOriginApproval(raw []byte) (ClipboardHierarchicalOriginApproval, error) {
	var a ClipboardHierarchicalOriginApproval
	if hierarchicalOriginApprovalJSON(raw) != nil || clipboardHierarchicalDecode(raw, &a) != nil || !a.valid() {
		return a, ErrClipboardHierarchicalFormat
	}
	canonical, e := json.Marshal(a)
	if e != nil || !bytes.Equal(raw, append(canonical, '\n')) {
		return ClipboardHierarchicalOriginApproval{}, ErrClipboardHierarchicalFormat
	}
	return a, nil
}

// Approval mixes new canonical string domains with an ORIGINAL legacy catalog
// record. Stage JSON deliberately rejects every number, so it is not the lexer
// for this envelope. Numbers are permitted only at the legacy fields below;
// the closed typed decoder and exact re-encoding still validate their domains.
func hierarchicalOriginApprovalJSON(raw []byte) error {
	if len(raw) == 0 || len(raw) > hierarchicalStageSealLimit {
		return ErrClipboardHierarchicalLimit
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	tokens := 4096
	var value func(int, string) error
	value = func(depth int, path string) error {
		if depth > 12 || tokens <= 0 {
			return ErrClipboardHierarchicalLimit
		}
		tokens--
		token, e := d.Token()
		if e != nil {
			return ErrClipboardHierarchicalFormat
		}
		switch token {
		case json.Delim('{'):
			seen := make(map[string]bool, 16)
			for d.More() {
				if len(seen) >= 16 || tokens <= 0 {
					return ErrClipboardHierarchicalLimit
				}
				tokens--
				keyToken, e := d.Token()
				key, ok := keyToken.(string)
				if e != nil || !ok || seen[key] {
					return ErrClipboardHierarchicalFormat
				}
				seen[key] = true
				if e = value(depth+1, path+"/"+key); e != nil {
					return e
				}
			}
			if tokens <= 0 {
				return ErrClipboardHierarchicalLimit
			}
			tokens--
			end, e := d.Token()
			if e != nil || end != json.Delim('}') {
				return ErrClipboardHierarchicalFormat
			}
		case json.Delim('['):
			limit := 0
			switch path {
			case "/inventory":
				limit = (hierarchicalStageObjectLimit - 3) / 2
			case "/inventory/#/record/counts":
				limit = 5
			default:
				return ErrClipboardHierarchicalFormat
			}
			count := 0
			for d.More() {
				if count >= limit {
					return ErrClipboardHierarchicalLimit
				}
				count++
				if e = value(depth+1, path+"/#"); e != nil {
					return e
				}
			}
			if path == "/inventory/#/record/counts" && count != 5 {
				return ErrClipboardHierarchicalFormat
			}
			if tokens <= 0 {
				return ErrClipboardHierarchicalLimit
			}
			tokens--
			end, e := d.Token()
			if e != nil || end != json.Delim(']') {
				return ErrClipboardHierarchicalFormat
			}
		default:
			if _, number := token.(json.Number); number {
				switch path {
				case "/inventory/#/record/version", "/inventory/#/record/bytes", "/inventory/#/record/counts/#":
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
	if _, e := d.Token(); e != io.EOF {
		return ErrClipboardHierarchicalFormat
	}
	return nil
}

type hierarchicalSourceAnchor struct {
	Format              string                     `json:"format"`
	Binding             string                     `json:"binding"`
	SourceLayout        string                     `json:"sourceLayout"`
	SourceCheckpoint    string                     `json:"sourceCheckpoint"`
	SourceWitness       hierarchicalStageWitness   `json:"sourceWitness"`
	Head                ClipboardHierarchicalRef   `json:"head"`
	SelectedUnits       []ClipboardHierarchicalRef `json:"selectedUnits"`
	ProvenanceInventory ClipboardHierarchicalRef   `json:"provenanceInventory"`
}

func (a hierarchicalSourceAnchor) valid() bool {
	if a.Format != clipboardHierarchicalFormat+"/source-anchor" || !clipboardHierarchicalHex(a.Binding, 64, true) || a.SourceLayout != "v10" || !clipboardHierarchicalHex(a.SourceCheckpoint, 64, true) || a.SourceWitness.Revision <= 0 || a.SourceWitness.State != "clean" || a.SourceWitness.Digest != a.SourceCheckpoint || !clipboardHierarchicalValidRef(a.Head, "legacy-head") || !clipboardHierarchicalValidRef(a.ProvenanceInventory, "page") || len(a.SelectedUnits) == 0 || len(a.SelectedUnits) > segmentAppendGenerationLimit {
		return false
	}
	seen := make(map[ClipboardHierarchicalRef]bool, len(a.SelectedUnits))
	for _, ref := range a.SelectedUnits {
		if !clipboardHierarchicalValidRef(ref, "unit") || seen[ref] {
			return false
		}
		seen[ref] = true
	}
	return true
}

type hierarchicalCopySlot struct {
	Role string `json:"role"`
	ID   string `json:"id"`
}
type hierarchicalCopySet struct {
	Format  string               `json:"format"`
	Binding string               `json:"binding"`
	Primary hierarchicalCopySlot `json:"primary"`
	Replica hierarchicalCopySlot `json:"replica"`
}

func (c hierarchicalCopySet) valid() bool {
	return c.Format == clipboardHierarchicalFormat+"/copy-set" && clipboardHierarchicalHex(c.Binding, 64, true) && c.Primary.Role == "primary" && c.Replica.Role == "replica" && hierarchicalStageUUID(c.Primary.ID) && hierarchicalStageUUID(c.Replica.ID) && c.Primary.ID != c.Replica.ID
}

type hierarchicalProvenanceItem struct {
	Format       string                    `json:"format"`
	Binding      string                    `json:"binding"`
	Purpose      string                    `json:"purpose"`
	RecordBytes  ClipboardHierarchicalRef  `json:"recordBytes"`
	Archive      *ClipboardHierarchicalRef `json:"archive"`
	Availability string                    `json:"availability"`
}

func (p hierarchicalProvenanceItem) valid() bool {
	if p.Format != clipboardHierarchicalFormat+"/provenance-item" || !clipboardHierarchicalHex(p.Binding, 64, true) || p.Purpose != "historical-copy-not-authority" || !clipboardHierarchicalValidRef(p.RecordBytes, "legacy-catalog-record") {
		return false
	}
	return p.Availability == "catalog-only" && p.Archive == nil || p.Availability == "bytes-retained" && p.Archive != nil && clipboardHierarchicalValidRef(*p.Archive, "archive")
}

func encodeHierarchicalOriginObject(v any, kind string) ([]byte, ClipboardHierarchicalRef, error) {
	valid := false
	switch x := v.(type) {
	case hierarchicalSourceAnchor:
		valid = kind == "source-anchor" && x.valid()
	case hierarchicalCopySet:
		valid = kind == "copy-set" && x.valid()
	case hierarchicalProvenanceItem:
		valid = kind == "provenance-item" && x.valid()
	}
	if !valid {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	raw, ref, e := encodeHierarchicalLeaf(v, kind)
	if e != nil || clipboardHierarchicalJSON(raw) != nil {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	// Decode as the same closed type, including recursive duplicate/unknown-key
	// rejection; only the exact typed canonical representation is accepted.
	var decoded any
	switch kind {
	case "source-anchor":
		decoded = &hierarchicalSourceAnchor{}
	case "copy-set":
		decoded = &hierarchicalCopySet{}
	case "provenance-item":
		decoded = &hierarchicalProvenanceItem{}
	}
	if clipboardHierarchicalDecode(raw, decoded) != nil {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	again, e := json.Marshal(decoded)
	if e != nil || !bytes.Equal(raw, append(again, '\n')) {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	return raw, ref, nil
}

type hierarchicalOriginSeal struct {
	Format             string                     `json:"format"`
	Purpose            string                     `json:"purpose"`
	StageSeal          string                     `json:"stageSeal"`
	ApprovalDigest     string                     `json:"approvalDigest"`
	Binding            string                     `json:"binding"`
	SourceCheckpoint   string                     `json:"sourceCheckpoint"`
	SourceWitness      hierarchicalStageWitness   `json:"sourceWitness"`
	SourceAnchor       ClipboardHierarchicalRef   `json:"sourceAnchor"`
	CopySet            ClipboardHierarchicalRef   `json:"copySet"`
	Provenance         ClipboardHierarchicalRef   `json:"provenance"`
	Objects            []ClipboardHierarchicalRef `json:"objects"`
	ObjectBytes        int64                      `json:"objectBytes,string"`
	AuthorityAdmission bool                       `json:"authorityAdmission"`
}

func encodeHierarchicalOriginSeal(s hierarchicalOriginSeal) ([]byte, string, error) {
	if s.Format != hierarchicalOriginFormat || s.Purpose != "import-origin-only" || s.AuthorityAdmission || !clipboardHierarchicalHex(s.StageSeal, 64, true) || !clipboardHierarchicalHex(s.ApprovalDigest, 64, true) || !clipboardHierarchicalHex(s.Binding, 64, true) || !clipboardHierarchicalHex(s.SourceCheckpoint, 64, true) || s.SourceWitness.Revision <= 0 || s.SourceWitness.State != "clean" || s.SourceWitness.Digest != s.SourceCheckpoint || !clipboardHierarchicalValidRef(s.SourceAnchor, "source-anchor") || !clipboardHierarchicalValidRef(s.CopySet, "copy-set") || !clipboardHierarchicalValidRef(s.Provenance, "page") || len(s.Objects) == 0 || len(s.Objects) > hierarchicalStageObjectLimit || s.ObjectBytes <= 0 || s.ObjectBytes > hierarchicalOriginBytes {
		return nil, "", ErrClipboardHierarchicalFormat
	}
	var n int64
	found := make(map[ClipboardHierarchicalRef]bool, len(s.Objects))
	for i, ref := range s.Objects {
		if !hierarchicalOriginObjectKind(ref.Kind) || !clipboardHierarchicalValidRef(ref, ref.Kind) || i > 0 && !hierarchicalStageRefLess(s.Objects[i-1], ref) || ref.ByteLength > hierarchicalOriginBytes-n {
			return nil, "", ErrClipboardHierarchicalFormat
		}
		n += ref.ByteLength
		found[ref] = true
	}
	if n != s.ObjectBytes || !found[s.SourceAnchor] || !found[s.CopySet] || !found[s.Provenance] {
		return nil, "", ErrClipboardHierarchicalFormat
	}
	raw, e := json.Marshal(s)
	raw = append(raw, '\n')
	if e != nil || hierarchicalStageJSON(raw) != nil {
		return nil, "", ErrClipboardHierarchicalFormat
	}
	return raw, hierarchicalOriginDigest("seal", raw), nil // operational receipt, NOT an object reference
}

func hierarchicalOriginDigest(purpose string, raw []byte) string {
	h := sha256.New()
	h.Write([]byte(hierarchicalOriginFormat + "\x00" + purpose + "\x00"))
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

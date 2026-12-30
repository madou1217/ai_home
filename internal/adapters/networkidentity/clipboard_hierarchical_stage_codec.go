package networkidentity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"sort"
	"strconv"

	"github.com/google/uuid"
)

// This is a preparation receipt, NOT a Root, SourceAnchor, Q5 Plan or
// WitnessArchiveBinding. It cannot be supplied to ordinary runtime admission.
// No persistent source/witness schema is introduced by this private material.
const hierarchicalStageFormat = "aih-clipboard-hierarchical-stage/1"
const hierarchicalStageSealLimit = 65536
const hierarchicalStageObjectLimit = 256
const hierarchicalStageIdentityName = "stage-identity.json"
const hierarchicalStageSealName = "stage-seal.json"

type hierarchicalStageIdentity struct {
	Format  string `json:"format"`
	StageID string `json:"stageID"`
	Role    string `json:"role"`
	CopyID  string `json:"copyID"`
}

type hierarchicalStageWitness struct {
	Revision int64  `json:"revision,string"`
	State    string `json:"state"`
	Digest   string `json:"digest"`
}

type hierarchicalStageSeal struct {
	Format             string                     `json:"format"`
	Purpose            string                     `json:"purpose"`
	StageID            string                     `json:"stageID"`
	Binding            string                     `json:"binding"`
	SourceCheckpoint   string                     `json:"sourceCheckpoint"`
	SourceWitness      hierarchicalStageWitness   `json:"sourceWitness"`
	SelectedHead       ClipboardHierarchicalRef   `json:"selectedHead"`
	Copies             [2]string                  `json:"copies"`
	Units              []ClipboardHierarchicalRef `json:"units"`
	Objects            []ClipboardHierarchicalRef `json:"objects"`
	Counts             [5]string                  `json:"counts"`
	ObjectBytes        int64                      `json:"objectBytes,string"`
	AuthorityAdmission bool                       `json:"authorityAdmission"`
}

func hierarchicalStageUUID(s string) bool {
	u, e := uuid.Parse(s)
	return e == nil && u != uuid.Nil && u.String() == s
}

func (s hierarchicalStageSeal) identity(side int) hierarchicalStageIdentity {
	role := "primary"
	if side == 1 {
		role = "replica"
	}
	return hierarchicalStageIdentity{hierarchicalStageFormat, s.StageID, role, s.Copies[side]}
}

func hierarchicalStageRefLess(a, b ClipboardHierarchicalRef) bool {
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	return a.ObjectDigest < b.ObjectDigest
}

func hierarchicalStageObject(ref ClipboardHierarchicalRef) bool {
	switch ref.Kind {
	case "legacy-head", "legacy-manifest", "legacy-part", "page", "archive", "unit":
		return clipboardHierarchicalValidRef(ref, ref.Kind)
	default:
		return false
	}
}

func (s hierarchicalStageSeal) valid() bool {
	if s.Format != hierarchicalStageFormat || s.Purpose != "import-material-only" || s.AuthorityAdmission ||
		!hierarchicalStageUUID(s.StageID) || !hierarchicalStageUUID(s.Copies[0]) || !hierarchicalStageUUID(s.Copies[1]) ||
		s.StageID == s.Copies[0] || s.StageID == s.Copies[1] || s.Copies[0] == s.Copies[1] ||
		!clipboardHierarchicalHex(s.Binding, 64, true) || !clipboardHierarchicalHex(s.SourceCheckpoint, 64, true) ||
		s.SourceWitness.Revision <= 0 || s.SourceWitness.State != "clean" || s.SourceWitness.Digest != s.SourceCheckpoint ||
		!clipboardHierarchicalValidRef(s.SelectedHead, "legacy-head") || len(s.Units) == 0 || len(s.Units) > segmentAppendGenerationLimit ||
		len(s.Objects) == 0 || len(s.Objects) > hierarchicalStageObjectLimit || s.ObjectBytes <= 0 || s.ObjectBytes > hierarchicalStageDataLimit() {
		return false
	}
	var rows int64
	for _, count := range s.Counts {
		n, e := strconv.ParseInt(count, 10, 64)
		if e != nil || n < 0 || n > segmentAppendTotalRows || strconv.FormatInt(n, 10) != count {
			return false
		}
		rows += n
	}
	if rows > segmentAppendTotalRows {
		return false
	}
	members := make(map[ClipboardHierarchicalRef]bool, len(s.Objects))
	var total int64
	for i, ref := range s.Objects {
		if !hierarchicalStageObject(ref) || i > 0 && !hierarchicalStageRefLess(s.Objects[i-1], ref) || ref.ByteLength > hierarchicalStageDataLimit()-total {
			return false
		}
		total += ref.ByteLength
		members[ref] = true
	}
	if total != s.ObjectBytes || !members[s.SelectedHead] {
		return false
	}
	units := make(map[ClipboardHierarchicalRef]bool, len(s.Units))
	for _, ref := range s.Units {
		if !clipboardHierarchicalValidRef(ref, "unit") || !members[ref] || units[ref] {
			return false
		}
		units[ref] = true
	}
	return true
}

func encodeHierarchicalStageSeal(s hierarchicalStageSeal) ([]byte, string, error) {
	if !s.valid() {
		return nil, "", ErrClipboardHierarchicalFormat
	}
	raw, e := json.Marshal(s)
	if e != nil {
		return nil, "", e
	}
	raw = append(raw, '\n')
	if len(raw) > hierarchicalStageSealLimit {
		return nil, "", ErrClipboardHierarchicalLimit
	}
	return raw, hierarchicalStageDigest(raw), nil
}

func hierarchicalStageDigest(raw []byte) string {
	h := sha256.New()
	h.Write([]byte(hierarchicalStageFormat + "\x00seal\x00"))
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

func decodeHierarchicalStageSeal(raw []byte, expected string) (s hierarchicalStageSeal, err error) {
	if len(raw) == 0 || len(raw) > hierarchicalStageSealLimit || !clipboardHierarchicalHex(expected, 64, true) || hierarchicalStageDigest(raw) != expected {
		return s, ErrClipboardHierarchicalStage
	}
	if e := hierarchicalStageJSON(raw); e != nil {
		return s, e
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e := d.Decode(&s); e != nil {
		return s, ErrClipboardHierarchicalStage
	}
	canonical, _, e := encodeHierarchicalStageSeal(s)
	if e != nil || !bytes.Equal(raw, canonical) {
		return hierarchicalStageSeal{}, ErrClipboardHierarchicalStage
	}
	return s, nil
}

func hierarchicalStageInventory(objects map[ClipboardHierarchicalRef]bool) []ClipboardHierarchicalRef {
	refs := make([]ClipboardHierarchicalRef, 0, len(objects))
	for ref := range objects {
		refs = append(refs, ref)
	}
	sort.Slice(refs, func(i, j int) bool { return hierarchicalStageRefLess(refs[i], refs[j]) })
	return refs
}

func hierarchicalStageJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	tokens := 4096
	var value func(int) error
	value = func(depth int) error {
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
				k, e := d.Token()
				key, ok := k.(string)
				if e != nil || !ok || seen[key] {
					return ErrClipboardHierarchicalFormat
				}
				seen[key] = true
				if e = value(depth + 1); e != nil {
					return e
				}
			}
			end, e := d.Token()
			if e != nil || end != json.Delim('}') {
				return ErrClipboardHierarchicalFormat
			}
		case json.Delim('['):
			n := 0
			for d.More() {
				if n >= hierarchicalStageObjectLimit {
					return ErrClipboardHierarchicalLimit
				}
				n++
				if e = value(depth + 1); e != nil {
					return e
				}
			}
			end, e := d.Token()
			if e != nil || end != json.Delim(']') {
				return ErrClipboardHierarchicalFormat
			}
		default:
			if _, number := token.(json.Number); number {
				return ErrClipboardHierarchicalFormat
			}
			if _, delim := token.(json.Delim); delim {
				return ErrClipboardHierarchicalFormat
			}
		}
		return nil
	}
	if e := value(0); e != nil {
		return e
	}
	if _, e := d.Token(); e != io.EOF {
		return ErrClipboardHierarchicalFormat
	}
	return nil
}

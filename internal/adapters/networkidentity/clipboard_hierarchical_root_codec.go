package networkidentity

import (
	"bytes"
	"errors"
	"strconv"
)

// These are the Q1 wire objects. Decoding one is not authority admission: an
// importer must still prove the complete graph, source and witness transition.
var ErrClipboardHierarchicalRoot = errors.New("clipboard_hierarchical_root_refused: retain source, witness and all history; no implicit authority selection")

type ClipboardHierarchicalRootCaps struct {
	MaxUniqueRows           int64     `json:"maxUniqueRows,string"`
	MaxRawArchiveBytes      int64     `json:"maxRawArchiveBytes,string"`
	MaxGenerations          int64     `json:"maxGenerations,string"`
	MaxEpochs               int64     `json:"maxEpochs,string"`
	MaxObjects              int64     `json:"maxObjects,string"`
	MaxPhysicalBytesPerCopy int64     `json:"maxPhysicalBytesPerCopy,string"`
	MaxScratchBytes         int64     `json:"maxScratchBytes,string"`
	MaxScratchFiles         int64     `json:"maxScratchFiles,string"`
	MinFreeBytes            int64     `json:"minFreeBytes,string"`
	MaxTaskFDs              int64     `json:"maxTaskFDs,string"`
	MaxOperationSeconds     int64     `json:"maxOperationSeconds,string"`
	MaxResidentBytes        int64     `json:"maxResidentBytes,string"`
	MaxPrincipalRows        [5]string `json:"maxPrincipalRows"`
}

type ClipboardHierarchicalRootPolicy struct {
	Format  string                        `json:"format"`
	Binding string                        `json:"binding"`
	Profile string                        `json:"profile"`
	Caps    ClipboardHierarchicalRootCaps `json:"caps"`
}

func (p ClipboardHierarchicalRootPolicy) valid() bool {
	if p.Format != clipboardHierarchicalFormat+"/policy" || !clipboardHierarchicalHex(p.Binding, 64, true) || p.Profile != "bounded-design-v1" {
		return false
	}
	c := p.Caps
	for _, v := range []int64{c.MaxUniqueRows, c.MaxRawArchiveBytes, c.MaxGenerations, c.MaxEpochs, c.MaxObjects, c.MaxPhysicalBytesPerCopy, c.MaxScratchBytes, c.MaxScratchFiles, c.MinFreeBytes, c.MaxTaskFDs, c.MaxOperationSeconds, c.MaxResidentBytes} {
		if v <= 0 {
			return false
		}
	}
	for _, v := range c.MaxPrincipalRows {
		n, e := hierarchicalRootDecimal(v)
		if e != nil || n <= 0 {
			return false
		}
	}
	return true
}

func hierarchicalRootDecimal(s string) (int64, error) {
	n, e := strconv.ParseInt(s, 10, 64)
	if e != nil || n < 0 || strconv.FormatInt(n, 10) != s {
		return 0, ErrClipboardHierarchicalFormat
	}
	return n, nil
}

func hierarchicalRootObjectBytes(raw []byte, ref ClipboardHierarchicalRef, kind string) error {
	if !clipboardHierarchicalValidRef(ref, kind) || int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(kind, raw) != ref.ObjectDigest {
		return ErrClipboardHierarchicalIntegrity
	}
	return clipboardHierarchicalJSON(raw)
}

func EncodeClipboardHierarchicalRootPolicy(p ClipboardHierarchicalRootPolicy) ([]byte, ClipboardHierarchicalRef, error) {
	if !p.valid() {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	return encodeHierarchicalLeaf(p, "policy")
}
func DecodeClipboardHierarchicalRootPolicy(raw []byte, ref ClipboardHierarchicalRef) (ClipboardHierarchicalRootPolicy, error) {
	var p ClipboardHierarchicalRootPolicy
	if e := hierarchicalRootObjectBytes(raw, ref, "policy"); e != nil {
		return p, e
	}
	if clipboardHierarchicalJSON(raw) != nil || clipboardHierarchicalDecode(raw, &p) != nil || !p.valid() {
		return ClipboardHierarchicalRootPolicy{}, ErrClipboardHierarchicalFormat
	}
	canonical, _, e := EncodeClipboardHierarchicalRootPolicy(p)
	if e != nil || !bytes.Equal(raw, canonical) {
		return ClipboardHierarchicalRootPolicy{}, ErrClipboardHierarchicalFormat
	}
	return p, nil
}

type ClipboardHierarchicalRootIndexes struct {
	Disposition ClipboardHierarchicalRef `json:"disposition"`
	Exchange    ClipboardHierarchicalRef `json:"exchange"`
	Confirmed   ClipboardHierarchicalRef `json:"confirmed"`
	Receipt     ClipboardHierarchicalRef `json:"receipt"`
	Outbox      ClipboardHierarchicalRef `json:"outbox"`
	Seq         ClipboardHierarchicalRef `json:"seq"`
	Page        ClipboardHierarchicalRef `json:"page"`
}

func (i ClipboardHierarchicalRootIndexes) lanes() [7]ClipboardHierarchicalRef {
	return [7]ClipboardHierarchicalRef{i.Disposition, i.Exchange, i.Confirmed, i.Receipt, i.Outbox, i.Seq, i.Page}
}

func hierarchicalRootIndexes(refs [7]ClipboardHierarchicalRef) ClipboardHierarchicalRootIndexes {
	return ClipboardHierarchicalRootIndexes{refs[0], refs[1], refs[2], refs[3], refs[4], refs[5], refs[6]}
}

type ClipboardHierarchicalRootTotals struct {
	UniqueRows      int64     `json:"uniqueRows,string"`
	Counts          [5]string `json:"counts"`
	Generations     int64     `json:"generations,string"`
	Epochs          int64     `json:"epochs,string"`
	RawArchiveBytes int64     `json:"rawArchiveBytes,string"`
	IndexRecords    [7]string `json:"indexRecords"`
	OutboxHigh      int64     `json:"outboxHigh,string"`
	ProvenanceItems int64     `json:"provenanceItems,string"`
}

func (t ClipboardHierarchicalRootTotals) valid() bool {
	if t.UniqueRows < 0 || t.Generations <= 0 || t.Epochs <= 0 || t.Epochs > t.Generations || t.RawArchiveBytes <= 0 || t.OutboxHigh < 0 || t.ProvenanceItems < 0 {
		return false
	}
	var total int64
	for _, v := range t.Counts {
		n, e := hierarchicalRootDecimal(v)
		if e != nil || n > t.UniqueRows-total {
			return false
		}
		total += n
	}
	if total != t.UniqueRows {
		return false
	}
	for i, v := range t.IndexRecords {
		n, e := hierarchicalRootDecimal(v)
		want := t.Counts[4]
		if i < 5 {
			want = t.Counts[i]
		}
		if e != nil || strconv.FormatInt(n, 10) != want {
			return false
		}
	}
	return true
}

type ClipboardHierarchicalRoot struct {
	Format       string                           `json:"format"`
	Binding      string                           `json:"binding"`
	HistoryEpoch int64                            `json:"historyEpoch,string"`
	Previous     *ClipboardHierarchicalRef        `json:"previous"`
	Origin       ClipboardHierarchicalRef         `json:"origin"`
	Copies       ClipboardHierarchicalRef         `json:"copies"`
	Policy       ClipboardHierarchicalRef         `json:"policy"`
	Authority    ClipboardHierarchicalRef         `json:"authority"`
	Provenance   ClipboardHierarchicalRef         `json:"provenance"`
	Indexes      ClipboardHierarchicalRootIndexes `json:"indexes"`
	Totals       ClipboardHierarchicalRootTotals  `json:"totals"`
}

func (r ClipboardHierarchicalRoot) valid() bool {
	if r.Format != clipboardHierarchicalFormat+"/root" || !clipboardHierarchicalHex(r.Binding, 64, true) || r.HistoryEpoch <= 0 || (r.HistoryEpoch == 1) != (r.Previous == nil) || r.Previous != nil && !clipboardHierarchicalValidRef(*r.Previous, "root") || !r.Totals.valid() {
		return false
	}
	for _, v := range []struct {
		ref  ClipboardHierarchicalRef
		kind string
	}{{r.Origin, "source-anchor"}, {r.Copies, "copy-set"}, {r.Policy, "policy"}, {r.Authority, "page"}, {r.Provenance, "page"}} {
		if !clipboardHierarchicalValidRef(v.ref, v.kind) {
			return false
		}
	}
	for _, ref := range r.Indexes.lanes() {
		if !clipboardHierarchicalValidRef(ref, "index-page") {
			return false
		}
	}
	return true
}

func EncodeClipboardHierarchicalRoot(r ClipboardHierarchicalRoot) ([]byte, ClipboardHierarchicalRef, error) {
	if !r.valid() {
		return nil, ClipboardHierarchicalRef{}, ErrClipboardHierarchicalFormat
	}
	return encodeHierarchicalLeaf(r, "root")
}
func DecodeClipboardHierarchicalRoot(raw []byte, ref ClipboardHierarchicalRef) (ClipboardHierarchicalRoot, error) {
	var r ClipboardHierarchicalRoot
	if e := hierarchicalRootObjectBytes(raw, ref, "root"); e != nil {
		return r, e
	}
	if clipboardHierarchicalJSON(raw) != nil || clipboardHierarchicalDecode(raw, &r) != nil || !r.valid() {
		return ClipboardHierarchicalRoot{}, ErrClipboardHierarchicalFormat
	}
	canonical, _, e := EncodeClipboardHierarchicalRoot(r)
	if e != nil || !bytes.Equal(raw, canonical) {
		return ClipboardHierarchicalRoot{}, ErrClipboardHierarchicalFormat
	}
	return r, nil
}

// The CLI accepts two canonical LF-terminated records, inventory then policy.
// This retains the existing inventory's legacy numeric domains and total 64KiB
// budget, instead of silently changing them into strings in a new envelope.
func DecodeClipboardHierarchicalRootInput(raw []byte) (ClipboardHierarchicalOriginApproval, ClipboardHierarchicalRootPolicy, error) {
	var approval ClipboardHierarchicalOriginApproval
	var policy ClipboardHierarchicalRootPolicy
	if len(raw) > hierarchicalStageSealLimit {
		return approval, policy, ErrClipboardHierarchicalLimit
	}
	lines := bytes.Split(raw, []byte{'\n'})
	if len(lines) != 3 || len(lines[2]) != 0 {
		return approval, policy, ErrClipboardHierarchicalFormat
	}
	var e error
	inventoryRaw := append([]byte(nil), lines[0]...)
	inventoryRaw = append(inventoryRaw, '\n')
	approval, e = DecodeClipboardHierarchicalOriginApproval(inventoryRaw)
	if e != nil {
		return approval, policy, e
	}
	policyRaw := append([]byte(nil), lines[1]...)
	policyRaw = append(policyRaw, '\n')
	if clipboardHierarchicalJSON(policyRaw) != nil || clipboardHierarchicalDecode(policyRaw, &policy) != nil || !policy.valid() {
		return approval, policy, ErrClipboardHierarchicalFormat
	}
	canonical, _, e := EncodeClipboardHierarchicalRootPolicy(policy)
	if e != nil || !bytes.Equal(policyRaw, canonical) || policy.Binding != approval.Binding {
		return approval, policy, ErrClipboardHierarchicalFormat
	}
	return approval, policy, nil
}

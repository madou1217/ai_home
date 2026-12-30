package networkidentity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

var ErrClipboardHierarchicalImportSource = errors.New("clipboard_hierarchical_import_source_refused: private prediction only; retain source, witness and all images")

// Q6's existing critical-index fence. Deliberately NOT added to the ordinary
// legacy allowlist: predicting S1 never registers a writable production layout.
const hierarchicalImportS1IndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id COLLATE BINARY ASC /* w7-q6-s1 */)"
const hierarchicalImportLayoutName = "clipboard_archive_layout"
const hierarchicalImportBindingName = "clipboard_archive_root_binding"
const hierarchicalImportLayoutSQL = `CREATE TABLE clipboard_archive_layout (
 id INTEGER PRIMARY KEY CHECK(id=1),
 format TEXT NOT NULL CHECK(format='w7-q6-layout/1'),
 role TEXT NOT NULL CHECK(role='source'),
 source_schema_tag TEXT NOT NULL CHECK(source_schema_tag='S1'),
 witness_codec_tag TEXT NOT NULL CHECK(witness_codec_tag='W1'),
 binding TEXT NOT NULL CHECK(typeof(binding)='text' AND length(binding)=64),
 object_format TEXT NOT NULL CHECK(object_format='w7-pc1'),
 commit_protocol TEXT NOT NULL CHECK(commit_protocol='w7-q5-plan/1'),
 required_features TEXT NOT NULL CHECK(typeof(required_features)='text'),
 source_binding_schema_ref TEXT NOT NULL CHECK(typeof(source_binding_schema_ref)='text' AND length(source_binding_schema_ref)=64)
 )`
const hierarchicalImportBindingSQL = `CREATE TABLE clipboard_archive_root_binding (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL CHECK(typeof(binding)='text' AND length(binding)=64),
 archive_binding TEXT NOT NULL CHECK(typeof(archive_binding)='text' AND octet_length(archive_binding)<=65536),
 last_root_op_id TEXT NOT NULL CHECK(typeof(last_root_op_id)='text' AND length(last_root_op_id)=36),
 op_seq INTEGER NOT NULL CHECK(typeof(op_seq)='integer' AND op_seq>0)
 )`

// Required capabilities, not a statement that this CLI implements W1/IMPORT.
// Sorted exact Q6 names; unknown, missing, duplicated or reordered values fail.
const hierarchicalImportRequiredFeatures = `["commit.q5.v1","layout.s1.read","layout.s1.write","objects.pc1","recovery.q5.v1","stable-read.q3","witness.w1"]`

type hierarchicalImportArchiveBinding struct {
	Format       string                   `json:"format"`
	Binding      string                   `json:"binding"`
	HistoryEpoch int64                    `json:"historyEpoch,string"`
	Root         ClipboardHierarchicalRef `json:"root"`
	Copies       ClipboardHierarchicalRef `json:"copies"`
	Policy       ClipboardHierarchicalRef `json:"policy"`
}

type hierarchicalImportSourceBinding struct {
	Archive hierarchicalImportArchiveBinding
	OpID    string
	OpSeq   int64
}

func (b hierarchicalImportSourceBinding) valid() bool {
	a := b.Archive
	return a.Format == clipboardHierarchicalFormat+"/witness-binding" && clipboardHierarchicalHex(a.Binding, 64, true) && a.HistoryEpoch == 1 && clipboardHierarchicalValidRef(a.Root, "root") && clipboardHierarchicalValidRef(a.Copies, "copy-set") && clipboardHierarchicalValidRef(a.Policy, "policy") && hierarchicalStageUUID(b.OpID) && b.OpSeq == 1
}

// Q5 SB1 contains neither A.digest nor Plan.digest. This exact SQL mutation can
// therefore be predicted before A and the future full IMPORT Plan are fixed.
func encodeHierarchicalImportBinding(b hierarchicalImportSourceBinding) ([]byte, error) {
	if !b.valid() {
		return nil, ErrClipboardHierarchicalImportSource
	}
	raw, e := json.Marshal(b.Archive)
	raw = append(raw, '\n')
	if e != nil || len(raw) > hierarchicalStageSealLimit || clipboardHierarchicalJSON(raw) != nil {
		return nil, ErrClipboardHierarchicalImportSource
	}
	return raw, nil
}
func decodeHierarchicalImportBinding(raw []byte, opID string, seq int64) (hierarchicalImportSourceBinding, error) {
	var a hierarchicalImportArchiveBinding
	if clipboardHierarchicalJSON(raw) != nil || clipboardHierarchicalDecode(raw, &a) != nil {
		return hierarchicalImportSourceBinding{}, ErrClipboardHierarchicalImportSource
	}
	b := hierarchicalImportSourceBinding{a, opID, seq}
	canonical, e := encodeHierarchicalImportBinding(b)
	if e != nil || !bytes.Equal(raw, canonical) {
		return hierarchicalImportSourceBinding{}, ErrClipboardHierarchicalImportSource
	}
	return b, nil
}
func hierarchicalImportBindingSchemaRef() string {
	sum := sha256.Sum256([]byte(hierarchicalImportBindingSQL))
	return hex.EncodeToString(sum[:])
}

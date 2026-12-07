package clipboarde2ee

// HistorySegmentManifest describes an unregistered, lossless split of an
// existing certified archive. It is never a runtime authority or witness.
type HistorySegmentManifest struct {
	Format   string                 `json:"format"`
	Source   MetadataArchiveRecord  `json:"source"`
	Segments []HistorySegmentRecord `json:"segments"`
}
type HistorySegmentRecord struct {
	Ordinal int    `json:"ordinal"`
	Bytes   int64  `json:"bytes"`
	Lines   int64  `json:"lines"`
	Digest  string `json:"digest"`
}

// HistorySegmentQuery is a historical membership request, not admission.
type HistorySegmentQuery struct {
	Kind   string `json:"kind"`
	NodeID string `json:"nodeId"`
	Key    string `json:"key"`
}

// HistorySegmentChain is a candidate commitment over selected, individually
// registered cumulative historical snapshots. It is not a witness record
// and does not certify the current installation or authorize admission.
type HistorySegmentChain struct {
	Format              string                     `json:"format"`
	Generations         []HistorySegmentGeneration `json:"generations"`
	Digest              string                     `json:"digest"`
	AdmissionAuthorized bool                       `json:"admissionAuthorized"`
}
type HistorySegmentGeneration struct {
	Source         MetadataArchiveRecord `json:"source"`
	ManifestDigest string                `json:"manifestDigest"`
	PreviousDigest string                `json:"previousDigest"`
	DeltaCounts    [5]int64              `json:"deltaCounts"`
	DeltaBytes     int64                 `json:"deltaBytes"`
	DeltaDigest    string                `json:"deltaDigest"`
	Digest         string                `json:"digest"`
}

// HistorySegmentRepackPreview is a deterministic private layout prediction.
// Its packs are not independently registered archives and cannot authorize
// startup, deletion, or replacement of the current witnessed authority.
type HistorySegmentRepackPreview struct {
	Format              string                     `json:"format"`
	CheckpointDigest    string                     `json:"checkpointDigest"`
	PreviousRevision    int64                      `json:"previousRevision,string"`
	PreviousDigest      string                     `json:"previousDigest"`
	PreviousGenerations int                        `json:"previousGenerations"`
	PreviousMembers     [2]int64                   `json:"previousMembers"`
	Counts              [5]int64                   `json:"counts"`
	Packs               []HistorySegmentRepackPack `json:"packs"`
	Digest              string                     `json:"digest"`
	ReducesGenerations  bool                       `json:"reducesGenerations"`
	AdmissionAuthorized bool                       `json:"admissionAuthorized"`
}

type HistorySegmentRepackPack struct {
	FirstRevision int64                  `json:"firstRevision,string"`
	LastRevision  int64                  `json:"lastRevision,string"`
	Manifest      HistorySegmentManifest `json:"manifest"`
	RowsDigest    string                 `json:"rowsDigest"`
	DeltaDigest   string                 `json:"deltaDigest"`
}

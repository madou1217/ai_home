package clipboarde2ee

// MetadataArchiveLookup reports membership in one independently registered
// historical snapshot. A miss is never authority to admit a new ID.
type MetadataArchiveLookup struct {
	Revision            int64  `json:"revision,string"`
	ArchiveDigest       string `json:"archiveDigest"`
	Kind                string `json:"kind"`
	NodeID              string `json:"nodeId"`
	Key                 string `json:"key"`
	Found               bool   `json:"found"`
	RowDigest           string `json:"rowDigest,omitempty"`
	AdmissionAuthorized bool   `json:"admissionAuthorized"`
}

// MetadataReceiptComparison additionally checks the exact current clean
// witnessed installation. It changes neither store nor replay authority.
type MetadataReceiptComparison struct {
	Archive             MetadataArchiveLookup `json:"archive"`
	CurrentRevision     int64                 `json:"currentRevision,string"`
	CurrentCheckpoint   string                `json:"currentCheckpoint"`
	LocalState          string                `json:"localState"`
	Agreement           string                `json:"agreement"`
	AdmissionAuthorized bool                  `json:"admissionAuthorized"`
}

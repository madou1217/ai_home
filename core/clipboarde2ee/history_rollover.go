package clipboarde2ee

// HistoryRolloverPreview is a read-only estimate bound to the exact clean
// image and predecessor generation. It is NOT a published catalog record.
type HistoryRolloverPreview struct {
	CheckpointDigest   string   `json:"checkpointDigest"`
	PriorRevision      int64    `json:"priorRevision,string"`
	PriorDigest        string   `json:"priorDigest"`
	CandidateRevision  int64    `json:"candidateRevision,string"`
	ClassificationTime int64    `json:"classificationTime"`
	PriorCounts        [5]int64 `json:"priorCounts"`
	DeltaCounts        [5]int64 `json:"deltaCounts"`
	CandidateCounts    [5]int64 `json:"candidateCounts"`
	CandidateDigest    string   `json:"candidateDigest"`
	CandidateBytes     int64    `json:"candidateBytes"`
	// SimulatedPurgeDigest is the private copy with the OLD binding, never
	// a valid new admission/recovery commitment.
	SimulatedPurgeDigest string `json:"simulatedPurgeDigest"`
	Changed              bool   `json:"changed"`
}

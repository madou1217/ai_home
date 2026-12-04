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
	// Remaining filter matches at principals with no external archive quota.
	// Includes age/cursor matches whose approval still needs expiry validation.
	PrincipalQuotaBlockedCandidates [5]int64 `json:"principalQuotaBlockedCandidates"`

	CandidateCounts [5]int64 `json:"candidateCounts"`
	CandidateDigest string   `json:"candidateDigest"`
	CandidateBytes  int64    `json:"candidateBytes"`
	// SimulatedPurgeDigest is the private copy with the OLD binding, never
	// a valid new admission/recovery commitment.
	SimulatedPurgeDigest string `json:"simulatedPurgeDigest"`
	Changed              bool   `json:"changed"`
}

// HistoryRolloverCapacity reports verified, installation-wide offline
// capacity; it is not an authorization to publish or discard history.
// Catalog bytes are the sum of registered archive lengths, not disk usage.
type HistoryRolloverCapacity struct {
	// False when the exact bound inputs exceed the rollover work budget.
	// In that case only catalog and byte-level verification is reported.
	Reconciled bool `json:"reconciled"`

	CheckpointDigest         string           `json:"checkpointDigest"`
	BoundRevision            int64            `json:"boundRevision,string"`
	BoundDigest              string           `json:"boundDigest"`
	Counts                   [5]int64         `json:"counts"`
	Metrics                  []CapacityMetric `json:"metrics"`
	RegisteredArchiveBytes   int64            `json:"registeredArchiveBytes"`
	WitnessWriteReserveBytes int64            `json:"witnessWriteReserveBytes"`
	Warnings                 []string         `json:"warnings"`
}

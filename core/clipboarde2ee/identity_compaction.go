package clipboarde2ee

// IdentityCompactionPreview is an estimate from a disposable exact copy.
// BeforeDigest hashes the exact current identity and optional mailbox.
// PreviewDigest hashes the rebuilt identity and unchanged optional mailbox,
// even when no bytes are reclaimed. Repeatability is only for identical input
// and SQLite build/configuration; this is not a future commit promise.
// It never authorizes a protected write or a witness recovery.
type IdentityCompactionPreview struct {
	BeforeDigest     string `json:"beforeDigest"`
	PreviewDigest    string `json:"previewDigest"`
	IdentityBytes    int64  `json:"identityBytes"`
	PreviewBytes     int64  `json:"previewBytes"`
	PageSize         int64  `json:"pageSize"`
	FreePages        int64  `json:"freePages"`
	ReclaimableBytes int64  `json:"reclaimableBytes"`
}

// IdentityCompactionResult reports the exact clean checkpoint after applying
// or resolving an independently precommitted physical rewrite.
type IdentityCompactionResult struct {
	Changed          bool   `json:"changed"`
	Revision         int64  `json:"revision,string"`
	CheckpointDigest string `json:"checkpointDigest"`
	IdentityBytes    int64  `json:"identityBytes"`
}

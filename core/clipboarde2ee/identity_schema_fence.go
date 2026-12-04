package clipboarde2ee

// IdentitySchemaFenceStatus describes the on-disk cold-start compatibility
// barrier for the exact protected image. It is not an external history
// authority, a hardware rollback guarantee, or permission to delete data.
type ReceiptIndexBinding struct {
	// FullHistory is encoded by the compatibility index, not the binding row.
	FullHistory          bool   `json:"-"`
	SegmentedHistory     bool   `json:"-"`
	RolledHistory        bool   `json:"-"`
	MigratedOutbox       bool   `json:"-"`
	MigratedExchanges    bool   `json:"-"`
	MigratedDispositions bool   `json:"-"`
	MigratedReceipts     bool   `json:"-"`
	Directory            string `json:"directory"`
	Revision             int64  `json:"revision,string"`
	Digest               string `json:"digest"`
}

type IdentitySchemaFenceStatus struct {
	ReceiptIndexBinding *ReceiptIndexBinding `json:"receiptIndexBinding,omitempty"`
	Version             int                  `json:"version"`
	Fenced              bool                 `json:"fenced"`
	Changed             bool                 `json:"changed"`
	Revision            int64                `json:"revision,string"`
	CheckpointDigest    string               `json:"checkpointDigest"`
}

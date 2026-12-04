package clipboarde2ee

// IdentitySchemaFenceStatus describes the on-disk cold-start compatibility
// barrier for the exact protected image. It is not an external history
// authority, a hardware rollback guarantee, or permission to delete data.
type IdentitySchemaFenceStatus struct {
	Version          int    `json:"version"`
	Fenced           bool   `json:"fenced"`
	Changed          bool   `json:"changed"`
	Revision         int64  `json:"revision,string"`
	CheckpointDigest string `json:"checkpointDigest"`
}

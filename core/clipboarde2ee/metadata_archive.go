package clipboarde2ee

// MetadataArchiveRecord certifies a historical metadata copy only. It never
// proves freshness of the protected databases or authorizes startup.
// Counts are disposition, exchange, confirmed, receipt and outbox, in order.
type MetadataArchiveRecord struct {
	Version          int      `json:"version"`
	Revision         int64    `json:"revision,string"`
	CheckpointDigest string   `json:"checkpointDigest"`
	Digest           string   `json:"digest"`
	Bytes            int64    `json:"bytes"`
	Counts           [5]int64 `json:"counts"`
	PublicationMode  string   `json:"publicationMode"`
}

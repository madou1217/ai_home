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

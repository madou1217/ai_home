package usageledger

// Run history is a bounded discovery view, not a second accounting source.
// Gateway timestamps describe the latest inspected ledger fact; native
// timestamps describe launch intent. Neither establishes successful execution.
const RunHistoryLimit = 30
const RunHistoryScanLimit = 4096

type RunHistoryEntry struct {
	RunID      string `json:"run_id"`
	AtMS       int64  `json:"at_ms"`
	Provider   string `json:"provider,omitempty"`
	AccountRef string `json:"account_ref,omitempty"`
}

type RunHistory struct {
	Entries         []RunHistoryEntry `json:"entries"`
	Examined        int               `json:"examined"`
	ScanTruncated   bool              `json:"scan_truncated"`
	ResultTruncated bool              `json:"result_truncated"`
	Skipped         int               `json:"skipped"`
	NextCursor      string            `json:"next_cursor,omitempty"`
	Order           string            `json:"order,omitempty"`
	FirstCursor     string            `json:"first_cursor,omitempty"`
	IndexSkipped    int               `json:"index_skipped,omitempty"`
	IndexTruncated  bool              `json:"index_truncated,omitempty"`
}

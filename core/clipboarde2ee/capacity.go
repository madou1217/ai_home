package clipboarde2ee

// CapacityMetric describes logical records/serialized ciphertext bytes, not
// SQLite file size or an assurance that disk space has been reclaimed.
type CapacityMetric struct {
	Name  string `json:"name"`
	Used  int64  `json:"used"`
	Limit int64  `json:"limit"`
}
type CapacitySnapshot struct {
	Metrics            []CapacityMetric `json:"metrics"`
	InboxExpiredBytes  int64            `json:"inboxExpiredBytes"`
	OutboxExpiredBytes int64            `json:"outboxExpiredBytes"`
}

// IssuerCapacitySnapshot is the online projection for a single pinned
// issuer. It deliberately omits installation-wide and other-peer counts.
type IssuerCapacitySnapshot struct {
	Metrics            []CapacityMetric `json:"metrics"`
	OutboxExpiredBytes int64            `json:"outboxExpiredBytes"`
}
type ExpiredPruneResult struct {
	Inbox  int64 `json:"inbox"`
	Outbox int64 `json:"outbox"`
}

const OutboxPageSize = 32

// OutboxEntry is a local receipt projection. It contains no envelope,
// plaintext, authentication digest, key or lease.
type OutboxEntry struct {
	MessageID   string      `json:"messageId"`
	State       OutboxState `json:"state"`
	Attempts    int         `json:"attempts"`
	Revision    int64       `json:"revision,string"`
	Cursor      int64       `json:"cursor,string"`
	NextAttempt int64       `json:"nextAttempt"`
	ExpiresAt   int64       `json:"expiresAt"`
}
type OutboxPage struct {
	Entries []OutboxEntry `json:"entries"`
	Next    string        `json:"next,omitempty"`
}

func ValidMessageID(id string) bool { return validHex(id, 16) }

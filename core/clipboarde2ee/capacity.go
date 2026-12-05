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

// DispositionArchiveStatus reports offline logical capacity only. Candidates
// are age/cursor matches, not a promise that a batch will pass validation.
type DispositionArchiveStatus struct {
	ExternalArchived   int64 `json:"externalArchived,omitempty"`
	Active             int64 `json:"active"`
	Archived           int64 `json:"archived"`
	Candidates         int64 `json:"candidates"`
	ArchivePeakIssuer  int64 `json:"archivePeakIssuer"`
	ArchiveLimit       int64 `json:"archiveLimit"`
	ArchiveIssuerLimit int64 `json:"archiveIssuerLimit"`
	BatchLimit         int64 `json:"batchLimit"`
}
type DispositionArchiveResult struct {
	Moved int64 `json:"moved"`
	// Deferred counts inspected, valid approvals whose envelope is still live.
	Deferred int64                    `json:"deferred"`
	Status   DispositionArchiveStatus `json:"status"`
}

// ExchangeArchiveStatus reports local logical capacity only; Total includes
// both classes in the permanent replay ledger. No IDs are exposed.
type ExchangeArchiveStatus struct {
	ExternalArchived int64 `json:"externalArchived,omitempty"`
	Total            int64 `json:"total"`
	Active           int64 `json:"active"`
	Archived         int64 `json:"archived"`
	Candidates       int64 `json:"candidates"`
	ArchivePeakPeer  int64 `json:"archivePeakPeer"`
	ArchiveLimit     int64 `json:"archiveLimit"`
	ArchivePeerLimit int64 `json:"archivePeerLimit"`
	BatchLimit       int64 `json:"batchLimit"`
}
type ExchangeArchiveResult struct {
	Moved  int64                 `json:"moved"`
	Status ExchangeArchiveStatus `json:"status"`
}

// ConfirmedArchiveStatus is the confirmed subset of the Exchange ledger.
// Exchange reports the shared quota; there is no independent confirmed quota.
type ConfirmedArchiveStatus struct {
	ExternalArchived int64                 `json:"externalArchived,omitempty"`
	Total            int64                 `json:"total"`
	Active           int64                 `json:"active"`
	Archived         int64                 `json:"archived"`
	Candidates       int64                 `json:"candidates"`
	Exchange         ExchangeArchiveStatus `json:"exchange"`
}
type ConfirmedArchiveResult struct {
	Moved  int64                  `json:"moved"`
	Status ConfirmedArchiveStatus `json:"status"`
}

// ReceiptArchiveStatus counts active and archived rows of the same permanent
// sender/message receipt namespace. No message IDs or digests are returned.
type ReceiptArchiveStatus struct {
	ExternalArchived   int64 `json:"externalArchived,omitempty"`
	Total              int64 `json:"total"`
	Active             int64 `json:"active"`
	Archived           int64 `json:"archived"`
	Candidates         int64 `json:"candidates"`
	ArchivePeakSender  int64 `json:"archivePeakSender"`
	ArchiveLimit       int64 `json:"archiveLimit"`
	ArchiveSenderLimit int64 `json:"archiveSenderLimit"`
	BatchLimit         int64 `json:"batchLimit"`
	PayloadBytes       int64 `json:"payloadBytes"`
}
type ReceiptArchiveResult struct {
	Moved  int64                `json:"moved"`
	Status ReceiptArchiveStatus `json:"status"`
}

// OutboxArchiveStatus counts active and archived rows of the same permanent
// issuer/message terminal receipt namespace. No message IDs or digests are returned.
type OutboxArchiveStatus struct {
	ExternalArchived   int64 `json:"externalArchived,omitempty"`
	Total              int64 `json:"total"`
	Active             int64 `json:"active"`
	Archived           int64 `json:"archived"`
	Candidates         int64 `json:"candidates"`
	ArchivePeakIssuer  int64 `json:"archivePeakIssuer"`
	ArchiveLimit       int64 `json:"archiveLimit"`
	ArchiveIssuerLimit int64 `json:"archiveIssuerLimit"`
	BatchLimit         int64 `json:"batchLimit"`
	PayloadBytes       int64 `json:"payloadBytes"`
}
type OutboxArchiveResult struct {
	Moved  int64               `json:"moved"`
	Status OutboxArchiveStatus `json:"status"`
}

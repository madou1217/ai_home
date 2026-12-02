package clipboarde2ee

import (
	"errors"
	"github.com/madou1217/ai_home/core/network"
	"time"
)

var (
	ErrOutboxCapacity = errors.New("clipboard_e2ee_outbox_capacity")
	ErrOutboxConflict = errors.New("clipboard_e2ee_outbox_conflict")
	ErrOutboxLease    = errors.New("clipboard_e2ee_outbox_lease")
	ErrOutboxBlocked  = errors.New("clipboard_e2ee_outbox_blocked")
)

const OutboxLeaseDuration = 60 * time.Second
const OutboxMaxAttempts = 8

type OutboxState string

const (
	OutboxPending  OutboxState = "pending"
	OutboxAccepted OutboxState = "accepted"
	OutboxBlocked  OutboxState = "blocked"
	OutboxExpired  OutboxState = "expired"
	OutboxRetired  OutboxState = "retired"
)

type OutboxStatus struct {
	Issuer      network.NodeID
	MessageID   string
	State       OutboxState
	Attempts    int
	Revision    int64
	NextAttempt int64
	Cursor      int64
	Reason      string
}
type OutboxClaim struct {
	Status      OutboxStatus
	IssuerEpoch uint64
	Lease       string
	LeaseUntil  int64
	Envelope    Envelope
}
type OutboxOutcome string

const (
	OutboxSuccess OutboxOutcome = "accepted"
	OutboxRetry   OutboxOutcome = "retry"
	OutboxReject  OutboxOutcome = "blocked"
)

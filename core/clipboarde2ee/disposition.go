package clipboarde2ee

import (
	"errors"
	"github.com/madou1217/ai_home/core/network"
)

var ErrInboxDisposition = errors.New("clipboard_e2ee_inbox_disposition_invalid")

// ErrDispositionArchiveClock means the archive clock moved backward before
// commit. A confirmed rollback makes this a retryable maintenance rejection.
var ErrDispositionArchiveClock = errors.New("clipboard_e2ee_disposition_archive_clock_changed")

// StaleInboxApproval describes one exact observed server head. Header is
// UNAUTHENTICATED historical envelope metadata, not proof of sender/content.
// Only a deliberate local user action may submit it to the receiver.
type StaleInboxApproval struct {
	Issuer                                        network.NodeID
	IssuerEpoch                                   uint64
	After, Cursor                                 int64
	Header                                        Header
	Digest                                        [32]byte
	CurrentExchangeID                             string
	CurrentLocalEpoch, CurrentPeerEpoch           uint64
	CurrentLocalGeneration, CurrentPeerGeneration uint64
}

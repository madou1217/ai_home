package clipboarde2ee

import (
	"errors"
	"github.com/madou1217/ai_home/core/network"
)

var ErrInboxDisposition = errors.New("clipboard_e2ee_inbox_disposition_invalid")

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

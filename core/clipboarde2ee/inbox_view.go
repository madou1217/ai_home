package clipboarde2ee

import "github.com/madou1217/ai_home/core/network"

const InboxPageSize = 32

// InboxPosition is a keyset position in local authenticated receipt order.
// It is unrelated to a remote mailbox cursor.
type InboxPosition struct {
	Sender    network.NodeID `json:"sender"`
	MessageID string         `json:"messageId"`
}

// InboxEntry contains metadata from a previously authenticated envelope.
// It does not imply that the current pair key can still decrypt it.
type InboxEntry struct {
	Position        InboxPosition `json:"position"`
	ExpiresAt       int64         `json:"expiresAt"`
	CiphertextBytes int           `json:"ciphertextBytes"`
}
type InboxPage struct {
	Entries []InboxEntry   `json:"entries"`
	Next    *InboxPosition `json:"next,omitempty"`
}

func (p InboxPosition) Valid() bool {
	return network.ValidNodeID(p.Sender) && validHex(p.MessageID, 16)
}

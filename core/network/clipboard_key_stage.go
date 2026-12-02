package network

// ClipboardKeyStage is a durable, non-active device-key candidate. PeerConfirmed
// records local observation of an authenticated peer's matching staged-key proof,
// not a globally atomic commit or permission to activate. Secret must never be
// logged; callers must clear their copy when finished.
type ClipboardKeyStage struct {
	Peer                            NodeID
	LocalEpoch, PeerEpoch           uint64
	LocalGeneration, PeerGeneration uint64
	ExchangeID                      string
	ExpiresAt                       int64
	PeerConfirmed                   bool
	Secret                          [32]byte `json:"-"`
}

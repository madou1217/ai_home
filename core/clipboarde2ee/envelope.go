// Package clipboarde2ee defines the opaque, versioned clipboard wire format.
// It deliberately has no encryption-key or plaintext dependency.
package clipboarde2ee

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

const (
	Version      = 1
	MaxPlaintext = 1 << 20
	NonceBytes   = 24
	TagBytes     = 16
	MaxLifetime  = 24 * time.Hour
)

var (
	ErrEnvelope        = errors.New("clipboard_e2ee_envelope_invalid")
	ErrMailboxCapacity = errors.New("clipboard_e2ee_mailbox_capacity")
	ErrMailboxConflict = errors.New("clipboard_e2ee_mailbox_conflict")
)

type Header struct {
	Version             uint8          `json:"version"`
	ID                  string         `json:"id"`
	Sender              network.NodeID `json:"sender"`
	Recipient           network.NodeID `json:"recipient"`
	ExchangeID          string         `json:"exchangeId"`
	SenderEpoch         uint64         `json:"senderEpoch"`
	RecipientEpoch      uint64         `json:"recipientEpoch"`
	SenderGeneration    uint64         `json:"senderGeneration"`
	RecipientGeneration uint64         `json:"recipientGeneration"`
	ExpiresAt           int64          `json:"expiresAt"`
}

type Envelope struct {
	Header     Header `json:"header"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

func validHex(s string, n int) bool {
	if len(s) != 2*n {
		return false
	}
	b, e := hex.DecodeString(s)
	if e != nil || hex.EncodeToString(b) != s {
		return false
	}
	for _, v := range b {
		if v != 0 {
			return true
		}
	}
	return false
}
func validCounter(v uint64) bool { return v > 0 && v <= 1<<62 }

// ValidateStructure checks the immutable wire fields only. It does not
// establish freshness, authentication or the original lifetime of a record.
// All live envelope callers must still use Validate(now).
func (h Header) ValidateStructure() error {
	if h.Version != Version || !validHex(h.ID, 16) || !validHex(h.ExchangeID, 16) ||
		!network.ValidNodeID(h.Sender) || !network.ValidNodeID(h.Recipient) || h.Sender == h.Recipient ||
		!validCounter(h.SenderEpoch) || !validCounter(h.RecipientEpoch) || !validCounter(h.SenderGeneration) || !validCounter(h.RecipientGeneration) {
		return ErrEnvelope
	}
	return nil
}
func (h Header) Validate(now time.Time) error {
	if err := h.ValidateStructure(); err != nil {
		return err
	}
	if h.ExpiresAt <= now.Unix() || h.ExpiresAt > now.Add(MaxLifetime).Unix() {
		return ErrEnvelope
	}
	return nil
}
func (e Envelope) Validate(now time.Time) error {
	if err := e.Header.Validate(now); err != nil {
		return err
	}
	if len(e.Nonce) != NonceBytes || len(e.Ciphertext) <= TagBytes || len(e.Ciphertext) > MaxPlaintext+TagBytes {
		return ErrEnvelope
	}
	return nil
}

// Binding is unambiguous because every textual field is fixed-width and
// validated before cryptographic use. Both direction and key context are
// authenticated; the relay cannot swap metadata without invalidating the tag.
func (h Header) Binding() []byte {
	b := append([]byte("aih-clipboard-e2ee-envelope/1\x00"), h.Version)
	b = append(b, h.ID...)
	b = append(b, h.Sender...)
	b = append(b, h.Recipient...)
	b = append(b, h.ExchangeID...)
	b = binary.BigEndian.AppendUint64(b, h.SenderEpoch)
	b = binary.BigEndian.AppendUint64(b, h.RecipientEpoch)
	b = binary.BigEndian.AppendUint64(b, h.SenderGeneration)
	b = binary.BigEndian.AppendUint64(b, h.RecipientGeneration)
	return binary.BigEndian.AppendUint64(b, uint64(h.ExpiresAt))
}

// Item uses a local server cursor only for pagination, not authentication.
type Item struct {
	Cursor   int64    `json:"cursor"`
	Envelope Envelope `json:"envelope"`
}

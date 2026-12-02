package network

import (
	"errors"
	"time"
)

// ClipboardE2EESyncService is a separate grant for opaque mailbox access.
// It never grants the device key exchange scope or management access.
const ClipboardE2EESyncService ServiceID = "clipboard-e2ee-sync"
const ClipboardServiceTokenTTL = 2 * time.Minute
const ClipboardServiceTokenPrefix = "aih-cs1_"

type ClipboardSyncOperation uint8

const (
	ClipboardSyncPush ClipboardSyncOperation = 1
	ClipboardSyncPull ClipboardSyncOperation = 2
)

func (o ClipboardSyncOperation) Valid() bool { return o == ClipboardSyncPush || o == ClipboardSyncPull }

var ErrClipboardServiceToken = errors.New("clipboard_service_token_invalid")
var ErrClipboardServiceTokenCapacity = errors.New("clipboard_service_token_capacity")

// ClipboardServiceGrant contains only authorization metadata. The token
// itself is an independent random single-use credential, never a content key.
type ClipboardServiceGrant struct {
	Issuer, Subject NodeID
	Epoch           uint64
	Operation       ClipboardSyncOperation
	ExpiresAt       int64
}

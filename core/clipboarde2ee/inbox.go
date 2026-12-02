package clipboarde2ee

import "errors"

var (
	ErrInboxCursor   = errors.New("clipboard_e2ee_inbox_cursor_conflict")
	ErrInboxReplay   = errors.New("clipboard_e2ee_inbox_replay_conflict")
	ErrInboxCapacity = errors.New("clipboard_e2ee_inbox_capacity")
	ErrInboxMissing  = errors.New("clipboard_e2ee_inbox_missing")
)

type InboxProgress struct {
	Cursor      int64
	IssuerEpoch uint64
}
type InboxReceipt struct {
	Cursor   int64
	Inserted bool
}

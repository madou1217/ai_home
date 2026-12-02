package clipboarde2ee

// HTTP contract shared by the isolated transport adapters.
const (
	ItemsPath       = "/v1/clipboard/e2ee/items"
	CursorHeader    = "X-AIH-Clipboard-After"
	MaxEnvelopeJSON = 2 << 20
	MaxPageJSON     = 5 << 20
	MaxPageItems    = 32
)

type PushReceipt struct {
	Cursor int64 `json:"cursor"`
}
type PullPage struct {
	Items []Item `json:"items"`
}

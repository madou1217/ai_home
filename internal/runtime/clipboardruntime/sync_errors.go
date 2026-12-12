package clipboardruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/madou1217/ai_home/application/clipboard"
)

// The phase is supplied locally, never by the peer. Keep the status and known
// protocol errors for diagnostics without logging arbitrary response text.
type syncPeerError struct {
	phase  string
	status int
	code   string
}

func (e *syncPeerError) Error() string {
	msg := fmt.Sprintf("%s: HTTP %d", e.phase, e.status)
	if e.code != "" {
		msg += " " + e.code
	}
	return msg
}

func syncResponseError(phase string, resp *http.Response) error {
	result := &syncPeerError{phase: phase, status: resp.StatusCode}
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&payload) == nil {
		switch payload.Error.Code {
		case "unauthorized", "clipboard_sync_key_missing", "clipboard_invalid_sync_key", "clipboard_sync_batch_too_large",
			"clipboard_sync_decrypt_failed", "clipboard_sync_sha_mismatch", "clipboard_item_too_large", "clipboard_invalid_input",
			"clipboard_internal_error", "clipboard_peer_pair_failed", "clipboard_content_request_inactive":
			result.code = payload.Error.Code
		}
	}
	return result
}

func sanitizeErrorMessage(err error) string {
	var peer *syncPeerError
	var conn *url.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &peer):
		return peer.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "clipboard_sync_timeout"
	case errors.As(err, &conn):
		return "clipboard_sync_connection_failed"
	case errors.Is(err, clipboard.ErrInvalidSyncKey):
		return "clipboard_invalid_sync_key"
	case errors.Is(err, clipboard.ErrItemTooLarge):
		return "clipboard_item_too_large"
	case errors.Is(err, ErrSyncDecryptFailed):
		return "clipboard_sync_decrypt_failed"
	case errors.Is(err, ErrSyncSHAMismatch):
		return "clipboard_sync_sha_mismatch"
	default:
		return "clipboard_sync_failed"
	}
}

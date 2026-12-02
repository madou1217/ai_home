package clipboarde2ee

import (
	"errors"
)

// ReceivePhase is safe for operational status; never include content,
// server response bodies, credentials or arbitrary underlying error strings.
type ReceivePhase string

const (
	ReceiveProgress ReceivePhase = "progress"
	ReceiveFetch    ReceivePhase = "fetch"
	ReceiveImport   ReceivePhase = "import"
)

type ReceiveError struct {
	Phase ReceivePhase
	Cause error
}

func (e *ReceiveError) Error() string { return "clipboard_e2ee_receive_" + string(e.Phase) }
func (e *ReceiveError) Unwrap() error { return e.Cause }
func PhaseOf(err error) ReceivePhase {
	var e *ReceiveError
	if errors.As(err, &e) {
		return e.Phase
	}
	return ""
}

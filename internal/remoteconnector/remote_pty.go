package remoteconnector

import "errors"

const (
	CapabilityRemotePTY      = "workspace.remote_pty.experimental.v1"
	OperationPTYOpen         = "workspace.remote_pty.open"
	OperationPTYOpenIsolated = "workspace.remote_pty.open_isolated"
	OperationPTYInspectOwned = "workspace.remote_pty.inspect_owned.v1"
	OperationPTYOpenOwned    = "workspace.remote_pty.open_owned.v1"
	OperationPTYCancelOwned  = "workspace.remote_pty.cancel_owned.v1"
	OperationPTYRead         = "workspace.remote_pty.read"
	OperationPTYInput        = "workspace.remote_pty.input"
	OperationPTYResize       = "workspace.remote_pty.resize"
	OperationPTYClose        = "workspace.remote_pty.close"
)

func IsPTYOperation(op string) bool {
	switch op {
	case OperationPTYInspectOwned, OperationPTYOpenOwned, OperationPTYCancelOwned, OperationPTYOpen, OperationPTYOpenIsolated, OperationPTYRead, OperationPTYInput, OperationPTYResize, OperationPTYClose:
		return true
	}
	return false
}

const (
	PTYOutputLimit = 256 * 1024
	PTYChunkLimit  = 64 * 1024
	PTYInputLimit  = 4096
)

type PTYOpenRequest struct {
	RemoteExecStartRequest
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}
type PTYOpenResult struct {
	ID       string `json:"id"`
	Isolated bool   `json:"isolated,omitempty"`
}
type PTYRef struct {
	ID string `json:"id"`
}
type PTYReadRequest struct {
	PTYRef
	Offset int64 `json:"offset"`
	WaitMS int   `json:"waitMs,omitempty"`
}
type PTYReadResult struct {
	Data       []byte `json:"data"`
	Next       int64  `json:"next"`
	Dropped    bool   `json:"dropped,omitempty"`
	Incomplete bool   `json:"incomplete,omitempty"`
	Exited     bool   `json:"exited"`
	ExitCode   int    `json:"exitCode"`
}
type PTYInputRequest struct {
	PTYRef
	Sequence uint64 `json:"sequence"`
	Data     []byte `json:"data"`
}
type PTYResizeRequest struct {
	PTYRef
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}

// ValidatePTYRead checks byte cursors, not decoded UTF-8 characters. A caller
// must explicitly surface dropped/incomplete output; never report it as a
// complete transcript.
func ValidatePTYRead(request PTYReadRequest, result PTYReadResult) error {
	if request.Offset < 0 || result.Next < request.Offset || len(result.Data) > PTYChunkLimit {
		return errors.New("invalid remote PTY output cursor")
	}
	delta := result.Next - request.Offset
	if delta < int64(len(result.Data)) || (!result.Dropped && delta != int64(len(result.Data))) {
		return errors.New("remote PTY output cursor mismatch")
	}
	return nil
}

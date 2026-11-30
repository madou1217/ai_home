package remoteconnector

const (
	CapabilityRemotePTY = "workspace.remote_pty.experimental.v1"
	OperationPTYOpen    = "workspace.remote_pty.open"
	OperationPTYRead    = "workspace.remote_pty.read"
	OperationPTYInput   = "workspace.remote_pty.input"
	OperationPTYResize  = "workspace.remote_pty.resize"
	OperationPTYClose   = "workspace.remote_pty.close"
)

func IsPTYOperation(op string) bool {
	switch op {
	case OperationPTYOpen, OperationPTYRead, OperationPTYInput, OperationPTYResize, OperationPTYClose:
		return true
	}
	return false
}

type PTYOpenRequest struct {
	RemoteExecStartRequest
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}
type PTYOpenResult struct {
	ID string `json:"id"`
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
	Data     []byte `json:"data"`
	Next     int64  `json:"next"`
	Dropped  bool   `json:"dropped,omitempty"`
	Exited   bool   `json:"exited"`
	ExitCode int    `json:"exitCode"`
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

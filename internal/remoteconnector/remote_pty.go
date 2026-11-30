package remoteconnector

import (
	"encoding/hex"
	"errors"
	"github.com/google/uuid"
	"strings"
)

const (
	CapabilityRemotePTY      = "workspace.remote_pty.experimental.v1"
	OperationPTYOpen         = "workspace.remote_pty.open"
	OperationPTYOpenIsolated = "workspace.remote_pty.open_isolated"
	OperationPTYInspectOwned = "workspace.remote_pty.inspect_owned.v1"
	OperationPTYOpenOwned    = "workspace.remote_pty.open_owned.v1"
	OperationPTYCancelOwned  = "workspace.remote_pty.cancel_owned.v1"
	OperationPTYStatus       = "workspace.remote_pty.status.v1"
	OperationPTYRead         = "workspace.remote_pty.read"
	OperationPTYInput        = "workspace.remote_pty.input"
	OperationPTYResize       = "workspace.remote_pty.resize"
	OperationPTYClose        = "workspace.remote_pty.close"
)

func IsPTYOperation(op string) bool {
	switch op {
	case OperationPTYInspectOwned, OperationPTYOpenOwned, OperationPTYCancelOwned, OperationPTYOpen, OperationPTYOpenIsolated, OperationPTYStatus, OperationPTYRead, OperationPTYInput, OperationPTYResize, OperationPTYClose:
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

// PTYStatusResult is a live observation, never a durable termination
// proof. LastInputSHA256 identifies only the last fully acknowledged input.
type PTYStatusResult struct {
	ID                string `json:"id"`
	Journal           string `json:"journal"`
	RootIdentity      string `json:"rootIdentity"`
	Owned             bool   `json:"owned"`
	Isolated          bool   `json:"isolated"`
	Floor             int64  `json:"floor"`
	End               int64  `json:"end"`
	LastInputSequence uint64 `json:"lastInputSequence"`
	LastInputSHA256   string `json:"lastInputSha256,omitempty"`
	InputFailed       bool   `json:"inputFailed"`
	Closing           bool   `json:"closing"`
	Exited            bool   `json:"exited"`
	Incomplete        bool   `json:"incomplete"`
	ExitCode          int    `json:"exitCode"`
}

func ValidPTYDigest(v string) bool {
	if len(v) != 64 || v != strings.ToLower(v) {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}
func ValidatePTYStatus(ref PTYRef, s PTYStatusResult) error {
	id, e := uuid.Parse(ref.ID)
	j, je := uuid.Parse(s.Journal)
	if e != nil || id == uuid.Nil || id.String() != ref.ID || s.ID != ref.ID || je != nil || j == uuid.Nil || j.String() != s.Journal || s.RootIdentity == "" || s.Floor < 0 || s.End < s.Floor || s.End-s.Floor > PTYOutputLimit || (s.Owned && !s.Isolated) {
		return errors.New("invalid PTY status identity or cursor")
	}
	if (s.LastInputSequence == 0 && s.LastInputSHA256 != "") || (s.LastInputSequence != 0 && !ValidPTYDigest(s.LastInputSHA256)) {
		return errors.New("invalid PTY input acknowledgement")
	}
	return nil
}

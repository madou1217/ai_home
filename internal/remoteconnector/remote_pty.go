package remoteconnector

import (
	"encoding/hex"
	"errors"
	"strings"

	"github.com/google/uuid"
)

const (
	CapabilityRemotePTY      = "workspace.remote_pty.experimental.v1"
	OperationPTYOpen         = "workspace.remote_pty.open"
	OperationPTYOpenIsolated = "workspace.remote_pty.open_isolated"
	OperationPTYInspectOwned = "workspace.remote_pty.inspect_owned.v2"
	OperationPTYOpenOwned    = "workspace.remote_pty.open_owned.v2"
	OperationPTYCancelOwned  = "workspace.remote_pty.cancel_owned.v2"
	OperationPTYStatus       = "workspace.remote_pty.status.v1"
	OperationPTYLeaseAcquire = "workspace.remote_pty.lease_acquire.v1"
	OperationPTYLeaseRelease = "workspace.remote_pty.lease_release.v1"
	OperationPTYLeaseStatus  = "workspace.remote_pty.lease_status.v1"
	OperationPTYLeaseRead    = "workspace.remote_pty.lease_read.v1"
	OperationPTYLeaseInput   = "workspace.remote_pty.lease_input.v1"
	OperationPTYLeaseResize  = "workspace.remote_pty.lease_resize.v1"

	OperationPTYRead   = "workspace.remote_pty.read"
	OperationPTYInput  = "workspace.remote_pty.input"
	OperationPTYResize = "workspace.remote_pty.resize"
	OperationPTYClose  = "workspace.remote_pty.close"
)

func IsPTYOperation(op string) bool {
	switch op {
	case OperationPTYInspectOwned, OperationPTYOpenOwned, OperationPTYCancelOwned, OperationPTYOpen, OperationPTYOpenIsolated, OperationPTYStatus, OperationPTYLeaseAcquire, OperationPTYLeaseRelease, OperationPTYLeaseStatus, OperationPTYLeaseRead, OperationPTYLeaseInput, OperationPTYLeaseResize, OperationPTYRead, OperationPTYInput, OperationPTYResize, OperationPTYClose:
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
	ID         string `json:"id"`
	Lease      string `json:"lease,omitempty"`
	Generation uint64 `json:"generation,omitempty"`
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
	LeaseGeneration   uint64 `json:"leaseGeneration,omitempty"`
	LeaseActive       bool   `json:"leaseActive,omitempty"`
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
	if (s.LeaseActive && s.LeaseGeneration == 0) || (s.LeaseGeneration != 0 && (!s.Owned || !s.Isolated)) {
		return errors.New("invalid PTY lease observation")
	}
	if (s.LastInputSequence == 0 && s.LastInputSHA256 != "") || (s.LastInputSequence != 0 && !ValidPTYDigest(s.LastInputSHA256)) {
		return errors.New("invalid PTY input acknowledgement")
	}
	return nil
}

// Acquisition compares the generation observed by the controller. The
// caller's fresh random token makes a lost acquire response retryable
// only while that very grant remains active; old generations never revive.
type PTYLeaseAcquireRequest struct {
	Offset             int64  `json:"offset"`
	Sequence           uint64 `json:"sequence"`
	InputSHA256        string `json:"inputSha256,omitempty"`
	PendingInputSHA256 string `json:"pendingInputSha256,omitempty"`

	PTYRef
	Journal      string `json:"journal"`
	RootIdentity string `json:"rootIdentity"`
}
type PTYLeaseResult struct {
	Generation uint64 `json:"generation"`
	TTLMS      int    `json:"ttlMs"`
}

const PTYLeaseTTLMS = 30000

func ValidPTYLeaseToken(v string) bool {
	u, e := uuid.Parse(v)
	return e == nil && u != uuid.Nil && u.Version() == 4 && u.String() == v
}
func (r PTYRef) Unleased() bool { return r.Lease == "" && r.Generation == 0 }

// ValidateCheckpoint checks the cursor and acknowledgement presented at
// acquisition. The authority repeats the same comparison while holding
// its admission locks, before fencing the old controller.
func (r PTYLeaseAcquireRequest) ValidCheckpoint() bool {
	return r.Offset >= 0 && ((r.Sequence == 0 && r.InputSHA256 == "") || (r.Sequence != 0 && ValidPTYDigest(r.InputSHA256))) && (r.PendingInputSHA256 == "" || (r.Sequence != ^uint64(0) && ValidPTYDigest(r.PendingInputSHA256)))
}
func (r PTYLeaseAcquireRequest) MatchesCheckpoint(floor, end int64, sequence uint64, digest string) bool {
	if !r.ValidCheckpoint() || r.Offset < floor || r.Offset > end {
		return false
	}
	return (sequence == r.Sequence && digest == r.InputSHA256) || (r.PendingInputSHA256 != "" && sequence == r.Sequence+1 && digest == r.PendingInputSHA256)
}

package remoteconnector

import "strings"

const (
	CapabilityRemoteExec            = "workspace.remote_exec.experimental.v1"
	OperationRemoteExecStart        = "workspace.remote_exec.start"
	OperationRemoteExecStartOwned   = "workspace.remote_exec.start_owned.v2"
	OperationRemoteExecInspect      = "workspace.remote_exec.inspect.v2"
	OperationRemoteExecCancelLaunch = "workspace.remote_exec.cancel_launch.v1"
	OperationRemoteExecCancelOwned  = "workspace.remote_exec.cancel_owned.v2"
	CodeRemoteExecCancelled         = "remote_exec_cancelled"
	CodeRemoteExecUnresolved        = "remote_exec_unresolved"
)

// RemoteExecStartRequest is an explicit workspace-authority argv invocation. It is
// never interpreted as a shell command. Request ID persists across retries.
type RemoteExecStartRequest struct {
	AuthorityJournal string   `json:"authorityJournal,omitempty"`
	ConnectorID      string   `json:"connectorId,omitempty"`
	RootIdentity     string   `json:"rootIdentity,omitempty"`
	ID               string   `json:"id"`
	Executable       string   `json:"executable"`
	Args             []string `json:"args"`
	Cwd              string   `json:"cwd"`
	TimeoutMS        int      `json:"timeoutMs,omitempty"`
	ApprovalID       string   `json:"approvalId,omitempty"`
}

// StructuredJobID uses the entire canonical launch UUID, avoiding the
// historical 72-bit prefix collision. Callers must validate the UUID first.
func StructuredJobID(id string) string { return "job-" + strings.ReplaceAll(id, "-", "") }

type RemoteExecCancelResult struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

const RemoteExecLaunchCancelled = "launch_cancelled"
const RemoteExecTerminationConfirmed = "termination_confirmed"

// The identity is a non-secret, durable journal instance, not a grant.
type RemoteExecIdentity struct {
	ConnectorID  string `json:"connectorId"`
	Journal      string `json:"journal"`
	RootIdentity string `json:"rootIdentity"`
}

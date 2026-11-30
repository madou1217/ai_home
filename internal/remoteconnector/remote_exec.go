package remoteconnector

const (
	CapabilityRemoteExec     = "workspace.remote_exec.experimental.v1"
	OperationRemoteExecStart = "workspace.remote_exec.start"
	CodeRemoteExecUnresolved = "remote_exec_unresolved"
)

// RemoteExecStartRequest is an explicit workspace-authority argv invocation. It is
// never interpreted as a shell command. Request ID persists across retries.
type RemoteExecStartRequest struct {
	ID         string   `json:"id"`
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
	Cwd        string   `json:"cwd"`
	TimeoutMS  int      `json:"timeoutMs,omitempty"`
	ApprovalID string   `json:"approvalId,omitempty"`
}

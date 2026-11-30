package remoteconnector

const (
	OperationMountLeaseOpen  = "workspace.remotefs.mount.lease_open.v1"
	OperationMountLeaseRenew = "workspace.remotefs.mount.lease_renew.v1"
	OperationMountLeaseClose = "workspace.remotefs.mount.lease_close.v1"
	CodeMountLeaseExpired    = "mount_lease_expired"
	CodeMountNotDispatched   = "mount_not_dispatched"
	MountLeaseTTLMS          = 45000
)

type MountLeaseOpenRequest struct {
	RequestID    string `json:"requestId"`
	RootIdentity string `json:"rootIdentity"`
	Writable     bool   `json:"writable"`
}
type MountLeaseRef struct {
	Lease string `json:"mountLease"`
}
type MountLeaseResult struct {
	ConditionalRead bool `json:"conditionalRead,omitempty"`
	LookupBatch     bool `json:"lookupBatch,omitempty"`
	MountLeaseRef
	RootIdentity string `json:"rootIdentity"`
	Writable     bool   `json:"writable"`
	TTLMS        int    `json:"ttlMs"`
}
type MountLeaseCloseResult struct {
	Closed bool `json:"closed"`
}

// IsMountOperation identifies the complete mount plane. Not-dispatched
// is a guarantee made only by the trusted Hub before sending a request.
func IsMountOperation(op string) bool { return IsMountReadOperation(op) || IsMountWriteOperation(op) }

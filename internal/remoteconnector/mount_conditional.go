package remoteconnector

// Conditional reads never certify bytes using timestamps alone. The authority
// performs the same positional read and hashes the actual returned bytes.
const OperationMountReadConditional = "workspace.remotefs.mount.pread_conditional.v1"

type MountConditionalReadRequest struct {
	MountReadRequest
	MountLeaseRef
	KnownSHA256   string           `json:"knownSha256"`
	KnownMetadata RemoteFSMetadata `json:"knownMetadata"`
	KnownEOF      bool             `json:"knownEof"`
	KnownLength   int              `json:"knownLength"`
}
type MountConditionalReadResult struct {
	Unchanged bool   `json:"unchanged"`
	SHA256    string `json:"sha256"`
	Length    int    `json:"length"`
	RemoteFSReadResult
}

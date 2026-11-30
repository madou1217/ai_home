package remoteconnector

const (
	OperationMountLookupBatch = "workspace.remotefs.mount.lookup_batch.v1"
	MaxMountLookupBatch       = 64
	MaxMountLookupBatchBytes  = 128 * 1024
)

type MountLookupBatchRequest struct {
	MountLeaseRef
	Items []MountPathRequest `json:"items"`
}
type MountLookupBatchItem struct {
	Metadata *MountMetadata `json:"metadata,omitempty"`
	Error    *Error         `json:"error,omitempty"`
}
type MountLookupBatchResult struct {
	Items []MountLookupBatchItem `json:"items"`
}

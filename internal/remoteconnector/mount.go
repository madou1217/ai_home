package remoteconnector

const (
	OperationMountLookup   = "workspace.remotefs.mount.lookup"
	OperationMountList     = "workspace.remotefs.mount.list"
	OperationMountReadlink = "workspace.remotefs.mount.readlink"
	OperationMountOpen     = "workspace.remotefs.mount.open"
	OperationMountRead     = "workspace.remotefs.mount.pread"
	OperationMountFstat    = "workspace.remotefs.mount.fstat"
	OperationMountRelease  = "workspace.remotefs.mount.release"
	CodeStaleHandle        = "stale_handle"
	CodeMountLimit         = "mount_resource_limit"
	RemoteFSPageSize        = 512
	RemoteFSMaxEntries      = 100000
	MountInlineReadMaxBytes = 64 * 1024
)

func IsMountReadOperation(op string) bool {
	switch op {
	case OperationMountReadConditional, OperationMountLookupBatch, OperationMountLeaseOpen, OperationMountLeaseRenew, OperationMountLeaseClose, OperationMountWatch, OperationMountLookup, OperationMountList, OperationMountReadlink, OperationMountOpen, OperationMountRead, OperationMountFstat, OperationMountRelease:
		return true
	default:
		return false
	}
}

type MountPathRequest struct {
	Path            string `json:"path"`
	Identity        string `json:"identity,omitempty"`
	ParentIdentity  string `json:"parentIdentity,omitempty"`
	InlineReadBytes int    `json:"inlineReadBytes,omitempty"`
}
type MountMetadata struct {
	// NativeACLVersion is an opaque owner/group/DACL version, not a POSIX
	// permission claim. Windows requires it on optimistic mutation versions.
	NativeACLVersion string `json:"nativeAclVersion,omitempty"`
	NativeACLModel   string `json:"nativeAclModel,omitempty"`
	// AccessedNS is an observed attribute, never a content version.
	AccessedNS      int64 `json:"accessedNs,omitempty"`
	AccessTimeKnown bool  `json:"accessTimeKnown,omitempty"`
	RemoteFSMetadata
	Identity  string `json:"identity"`
	ChangedNS int64  `json:"changedNs,omitempty"`
}
type MountDirEntry struct {
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	Metadata *MountMetadata `json:"metadata,omitempty"`
}
type MountListRequest struct {
	IncludeMetadata bool `json:"includeMetadata,omitempty"`
	MountPathRequest
	Offset   int    `json:"offset"`
	Revision string `json:"revision,omitempty"`
}
type MountListResult struct {
	Entries  []MountDirEntry `json:"entries"`
	Next     int             `json:"next"`
	EOF      bool            `json:"eof"`
	Revision string          `json:"revision"`
}
type MountOpenResult struct {
	Handle     string        `json:"handle"`
	Metadata   MountMetadata `json:"metadata"`
	InlineData []byte        `json:"inlineData,omitempty"`
	InlineEOF  bool          `json:"inlineEof,omitempty"`
}
type MountHandleRequest struct {
	Handle string `json:"handle"`
}
type MountReadRequest struct {
	JSONOnly bool `json:"jsonOnly,omitempty"`
	MountHandleRequest
	Offset int64 `json:"offset"`
	Length int   `json:"length"`
}

// Version removes volatile observations. Reading a file can update atime
// without altering its content or invalidating a pinned write descriptor.
func (m MountMetadata) Version() MountMetadata { m.AccessedNS = 0; m.AccessTimeKnown = false; return m }

package remoteconnector

// Mutation contracts are authority-local until the writable mount and
// separately negotiated grant are implemented. They are not V1 RPC operations.
const (
	MutationCreate            = "create"
	MutationMkdir             = "mkdir"
	MutationWrite             = "write"
	MutationTruncate          = "truncate"
	MutationRename            = "rename"
	MutationUnlink            = "unlink"
	MutationRmdir             = "rmdir"
	MutationFsync             = "fsync"
	MutationAppend            = "append"
	MutationChmod             = "chmod"
	MutationSymlink           = "symlink"
	MaxMutationData           = 1 << 20
	MaxMutationFileSize int64 = 1 << 40
)

type MutationRequest struct {
	ID                        string         `json:"id"`
	Operation                 string         `json:"operation"`
	Path                      string         `json:"path"`
	ParentIdentity            string         `json:"parentIdentity"`
	Destination               string         `json:"destination,omitempty"`
	DestinationParentIdentity string         `json:"destinationParentIdentity,omitempty"`
	DestinationExpected       *MountMetadata `json:"destinationExpected,omitempty"`
	Expected                  *MountMetadata `json:"expected,omitempty"`
	LinkTarget                string         `json:"linkTarget,omitempty"`
	Mode                      uint32         `json:"mode,omitempty"`
	Offset                    int64          `json:"offset,omitempty"`
	Data                      []byte         `json:"data,omitempty"`
	Size                      int64          `json:"size,omitempty"`
}

// Rejected means no mutation was attempted (or an exclusive creation failed
// with EEXIST). Ambiguous is never success, even if bytes reached disk.
type MutationResult struct {
	ID       string         `json:"id"`
	State    string         `json:"state"`
	Code     string         `json:"code,omitempty"`
	Metadata *MountMetadata `json:"metadata,omitempty"`
	Written  int            `json:"written,omitempty"`
}

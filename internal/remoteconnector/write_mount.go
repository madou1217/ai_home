package remoteconnector

const (
	OperationMountMutationOutcome = "workspace.remotefs.mount.mutation_outcome"
	OperationMountWriteStatus     = "workspace.remotefs.mount.write_status"
	CapabilityMountWrite          = "workspace.remotefs.write.experimental.v1"
	OperationMountMutate          = "workspace.remotefs.mount.mutate"
	OperationMountWriteOpen       = "workspace.remotefs.mount.write_open"
	OperationMountWriteHandle     = "workspace.remotefs.mount.write_handle"
	OperationMountWriteRead       = "workspace.remotefs.mount.write_read"
	OperationMountWriteStat       = "workspace.remotefs.mount.write_stat"
	OperationMountWriteRelease    = "workspace.remotefs.mount.write_release"
	CodeMutationUnresolved        = "mutation_unresolved"
	WriteFeatureAppend            = "append-v1"
	WriteFeatureChmod             = "chmod-posix-v1"
	WriteFeatureTimes             = "timestamps-v1"
	WriteFeatureTimesPartial      = "timestamps-partial-v1"
	WriteFeatureSymlink           = "relative-symlink-v1"
)

func IsMountWriteOperation(op string) bool {
	switch op {
	case OperationMountMutationOutcome, OperationMountWriteStatus, OperationMountMutate, OperationMountWriteOpen, OperationMountWriteHandle, OperationMountWriteRead, OperationMountWriteStat, OperationMountWriteRelease:
		return true
	default:
		return false
	}
}

type MountWriteStatus struct {
	Ready    bool     `json:"ready"`
	Features []string `json:"features,omitempty"`
}

type MountWriteOpenRequest struct {
	MountPathRequest
	Expected MountMetadata `json:"expected"`
	Append   bool          `json:"append,omitempty"`
}
type MountWriteHandleRequest struct {
	Times     *FileTimes `json:"times,omitempty"`
	ID        string     `json:"id"`
	Handle    string     `json:"handle"`
	Operation string     `json:"operation"`
	Mode      uint32     `json:"mode,omitempty"`
	Offset    int64      `json:"offset,omitempty"`
	Size      int64      `json:"size,omitempty"`
	Data      []byte     `json:"data,omitempty"`
}

type MountMutationOutcomeRequest struct {
	ID string `json:"id"`
}

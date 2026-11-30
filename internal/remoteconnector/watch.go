package remoteconnector

const (
	CapabilityMountWatch = "workspace.remotefs.watch.v1"
	OperationMountWatch  = "workspace.remotefs.mount.watch"
	RemoteWatchMaxEvents = 256
)

type MountWatchRequest struct {
	Generation string `json:"generation,omitempty"`
	After      uint64 `json:"after,omitempty"`
	WaitMS     int    `json:"waitMs,omitempty"`
}
type MountWatchEvent struct {
	Sequence uint64   `json:"sequence"`
	Path     string   `json:"path"`
	Kind     string   `json:"kind"`
	Kinds    []string `json:"kinds,omitempty"`
}
type MountWatchResult struct {
	Generation  string            `json:"generation"`
	Sequence    uint64            `json:"sequence"`
	Reset       bool              `json:"reset"`
	ResetReason string            `json:"resetReason,omitempty"`
	Events      []MountWatchEvent `json:"events,omitempty"`
}

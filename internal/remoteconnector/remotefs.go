package remoteconnector

// RemoteFS reads are bounded, positional, and do not require materializing a
// complete file on the agent host. Paths are slash-separated workspace paths.
const RemoteFSMaxRead = 1 << 20

type RemoteFSStatRequest struct {
	Path string `json:"path"`
}

type RemoteFSMetadata struct {
	Mode       uint32 `json:"mode"`
	Size       int64  `json:"size"`
	ModifiedNS int64  `json:"modifiedNs"`
	Kind       string `json:"kind"`
}

type RemoteFSReadRequest struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
	Length int    `json:"length"`
}

type RemoteFSReadResult struct {
	Data     []byte           `json:"data"`
	EOF      bool             `json:"eof"`
	Metadata RemoteFSMetadata `json:"metadata"`
}

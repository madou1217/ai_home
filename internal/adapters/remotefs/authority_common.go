package remotefs

import (
	"encoding/json"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"os"
)

const maxMountHandles = 1024

func stale() error {
	return p.NewProtocolError(p.CodeStaleHandle, "filesystem object or session no longer matches")
}

func mountMetadata(info os.FileInfo) p.MountMetadata {
	return p.MountMetadata{RemoteFSMetadata: metadata(info), Identity: fileIdentity(info), ChangedNS: changeTimeNS(info)}
}
func decode(raw json.RawMessage, target any) error {
	if err := json.Unmarshal(raw, target); err != nil {
		return p.NewProtocolError(p.CodeInvalidPayload, "invalid mount request")
	}
	return nil
}

func mountAttributes(info os.FileInfo) p.MountMetadata {
	md := mountMetadata(info)
	md.AccessedNS = accessTimeNS(info)
	md.AccessTimeKnown = true
	return md
}

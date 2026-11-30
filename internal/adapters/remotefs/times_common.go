//go:build darwin || linux || windows

package remotefs

import (
	"errors"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

var errTimestampMismatch = errors.New("timestamp update could not be verified")

// Resolve NOW once on the authority and round down to its API resolution.
// Omitted fields stay omitted; no agent-host clock is consulted.
func resolveTimes(t *p.FileTimes, precision int64) (access, modified *int64) {
	now := time.Now().UnixNano()
	resolve := func(v *p.FileTimestamp) *int64 {
		if v == nil {
			return nil
		}
		ns := v.NS
		if v.Now {
			ns = now
		}
		ns -= ns % precision
		return &ns
	}
	return resolve(t.Access), resolve(t.Modified)
}
func timesMatch(md, before p.MountMetadata, a, m *int64) bool {
	if md.Identity != before.Identity || md.Kind != before.Kind || md.Size != before.Size || md.Mode != before.Mode {
		return false
	}
	if a != nil && (!md.AccessTimeKnown || md.AccessedNS != *a) {
		return false
	}
	if m != nil {
		return md.ModifiedNS == *m
	}
	return md.ModifiedNS == before.ModifiedNS
}

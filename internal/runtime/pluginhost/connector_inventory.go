package pluginhost

import (
	"github.com/madou1217/ai_home/internal/pluginerr"
	"strings"
)

// ConnectorInventoryKey identifies the ordered set the host will actually
// probe. Unrecognized IDs, duplicates and ordering cannot allocate additional
// discovery slots. The key is only meaningful within this generation.
func (s *Service) ConnectorInventoryKey(filter []string) (generation int64, selected uint64, err error) {
	if s == nil || s.runtime == nil {
		return 0, 0, pluginerr.New(CodeRuntimeUnavailable, "")
	}
	// Snapshot is immutable. No RPC or host status request under the lock.
	r := s.runtime
	r.mu.Lock()
	snapshot, stopped, idle := r.activeSnapshot, r.stopped, r.state == StateIdle
	r.mu.Unlock()
	if stopped || (snapshot.Generation == 0 && !idle) {
		return 0, 0, pluginerr.New(CodeRuntimeUnavailable, "")
	}
	if snapshot.Generation == 0 {
		// An explicitly published empty generation (last plugin disabled).
		return 0, 0, nil
	}
	allowed := make(map[string]bool, len(filter))
	for _, id := range filter {
		allowed[strings.TrimSpace(id)] = true
	}
	for n, item := range snapshot.Projection.ByCapability(NetworkConnectorCapability) {
		if n >= maxNetworkConnectorItems {
			break
		}
		if len(filter) == 0 || allowed[item.ID] {
			selected |= 1 << n
		}
	}
	return snapshot.Generation, selected, nil
}

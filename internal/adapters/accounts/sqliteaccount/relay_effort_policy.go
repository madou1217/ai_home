package sqliteaccount

import (
	"github.com/madou1217/ai_home/application/modelcatalogsettings"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
	"strings"
)

type relayEffortKey struct {
	ref   string
	model string
}
type relayEffortSnapshot map[relayEffortKey]map[inference.ReasoningEffort]bool

func buildRelayEffortSnapshot(settings modelcatalogsettings.Settings) *relayEffortSnapshot {
	snapshot := make(relayEffortSnapshot)
	for _, item := range settings.AccountModels {
		if item.RelayEfforts == nil {
			continue
		}
		values := make(map[inference.ReasoningEffort]bool)
		for _, effort := range *item.RelayEfforts {
			values[inference.ReasoningEffort(effort)] = true
		}
		snapshot[relayEffortKey{item.AccountRef, strings.ToLower(strings.TrimSpace(item.ID))}] = values
	}
	return &snapshot
}

// RelayEffortAllowed is a lock-free read of the settings snapshot published after commit.
func (store *Store) RelayEffortAllowed(ref accountcore.AccountRef, model runtimecore.ModelID, effort inference.ReasoningEffort) bool {
	snapshot := store.relayEffortPolicies.Load()
	if snapshot == nil {
		return true
	}
	values, restricted := (*snapshot)[relayEffortKey{ref.String(), strings.ToLower(model.String())}]
	return !restricted || values[effort]
}

package egress

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// This counter carries no policy data. Invalidating positive checks across all
// local managers is cheap, and unlike a timestamp cannot miss same-ms writes.
// Callers still bound cache lifetime for writes by a different process.
var nodePolicyRevision atomic.Uint64

func NodePolicyRevision() uint64 { return nodePolicyRevision.Load() }

// Serialize the entire read-modify-write, not just the final INSERT. Multiple
// devices can toggle different nodes or change thresholds concurrently.
func mutateNodePolicy(ctx context.Context, home string, nowMS int64, edit func(*NodePolicy) error) (NodePolicy, error) {
	path, err := appStateDBPath(home)
	if err != nil {
		return NodePolicy{}, err
	}
	var result NodePolicy
	err = appstate.UpdateKV(ctx, path, PolicyKey, func(raw string, found bool) (string, error) {
		current := DefaultNodePolicy()
		if found && strings.TrimSpace(raw) != "" {
			var stored NodePolicy
			if json.Unmarshal([]byte(raw), &stored) != nil {
				return "", errors.New("egress_pool_policy_read_failed")
			}
			current = NormalizeNodePolicy(stored)
		}
		previous := len(current.Disabled)
		if err := edit(&current); err != nil {
			return "", err
		}
		if len(current.Disabled) > MaxDisabledNodes && len(current.Disabled) > previous {
			return "", errors.New("egress_pool_disabled_limit")
		}
		result = NormalizeNodePolicy(current)
		result.UpdatedAt = nowMS
		encoded, err := json.Marshal(result)
		return string(encoded), err
	})
	if err != nil {
		return NodePolicy{}, err
	}
	nodePolicyRevision.Add(1)
	return result, nil
}

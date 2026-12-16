package egress

import (
	"context"
	"errors"
	"slices"
)

func isRejectTarget(name string) bool { return name == "block" || name == "REJECT" }

// Explicitly close old lane assignments before publishing any new ones. A
// successful PUT alone is not confirmation: read the selectors back in bulk.
func applySelections(ctx context.Context, ctrl *ControllerClient, proxies map[string]ControllerProxyInfo, desired map[string]string) (bool, error) {
	changed := false
	for group, target := range desired {
		current, ok := proxies[group]
		if !ok {
			return false, errors.New("egress_pool_selector_missing")
		}
		if target != "" {
			continue
		}
		switch {
		case slices.Contains(current.All, "block"):
			target = "block"
		case slices.Contains(current.All, "REJECT"):
			target = "REJECT"
		default:
			return false, errors.New("egress_pool_engine_reject_required")
		}
		desired[group] = target
		if current.Now != target {
			if err := ctrl.SelectProxy(ctx, group, target); err != nil {
				return false, errors.New("egress_pool_reject_failed")
			}
			changed = true
		}
	}
	for group, target := range desired {
		if isRejectTarget(target) || proxies[group].Now == target {
			continue
		}
		if err := ctrl.SelectProxy(ctx, group, target); err != nil {
			return false, errors.New("egress_pool_select_failed")
		}
		changed = true
	}
	if !changed {
		return false, nil
	}
	confirmed, err := ctrl.GetProxies(ctx)
	if err != nil {
		return false, errors.New("egress_pool_controller_unavailable")
	}
	for group, target := range desired {
		if confirmed[group].Now != target {
			return false, errors.New("egress_pool_selection_unconfirmed")
		}
	}
	return true, nil
}

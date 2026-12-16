package managementproxy

import (
	"context"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

// StableSelector pins a display name exactly once, before persisting, pooling
// or restarting a listener. Regions remain queries; pool is not an alias for
// auto. A missing stable ID must never be reinterpreted as someone else's name.
func StableSelector(ctx context.Context, raw string, config Config) (string, error) {
	selector := strings.TrimSpace(raw)
	switch strings.ToLower(selector) {
	case "", "auto", "pool":
		return strings.ToLower(selector), nil
	}
	if _, pinned, err := proxyregion.PinnedID(selector); pinned {
		return selector, err
	}
	if _, region, err := proxyregion.Parse(selector); region || err != nil {
		return selector, err
	}
	client, err := New(config)
	if err != nil {
		return "", err
	}
	id, err := client.Resolve(ctx, selector)
	if err != nil {
		return "", err
	}
	return proxyregion.IDSelector(id), nil
}

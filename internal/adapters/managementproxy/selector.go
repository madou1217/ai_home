package managementproxy

import (
	"context"
	"errors"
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

// ProfileSelector validates a new user choice, without acquiring a lease.
// StableSelector alone deliberately accepts missing IDs so a running listener
// can recover, but an editor must not overwrite a good profile with a stale ID.
func ProfileSelector(ctx context.Context, raw string, config Config) (string, error) {
	selector := strings.TrimSpace(raw)
	id, pinned, err := proxyregion.PinnedID(selector)
	if err != nil {
		return "", err
	}
	if !pinned && !strings.EqualFold(selector, "pool") && !strings.EqualFold(selector, "auto") {
		// Region filters remain queries. A name is resolved and checked once.
		return StableSelector(ctx, selector, config)
	}
	if !pinned {
		id = strings.ToLower(selector)
	}
	client, err := New(config)
	if err != nil {
		return "", err
	}
	candidates, err := client.Candidates(ctx)
	if err != nil {
		return "", err
	}
	for _, item := range candidates {
		if item.Available && (id == "auto" || item.ID == id) {
			return proxyregion.IDSelector(id), nil
		}
	}
	return "", errors.New("所选代理不存在或暂不可用，未保存启动配置")
}

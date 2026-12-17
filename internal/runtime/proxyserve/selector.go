package proxyserve

import (
	"context"

	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
)

func (o Options) selectorConfig() managementproxy.Config {
	config := managementproxy.Config{BaseURL: NormalizeServerURL(o.ServerURL)}
	if o.ManagementKey != nil {
		config.ManagementKey = o.ManagementKey()
	}
	return config
}

func (o Options) StableSelector(ctx context.Context, raw string) (string, error) {
	return managementproxy.StableSelector(ctx, raw, o.selectorConfig())
}

func (o Options) ProfileSelector(ctx context.Context, raw string) (string, error) {
	return managementproxy.ProfileSelector(ctx, raw, o.selectorConfig())
}

func (pool *Pool) StableSelector(ctx context.Context, raw string) (string, error) {
	return pool.options.StableSelector(ctx, raw)
}

func (pool *Pool) ProfileSelector(ctx context.Context, raw string) (string, error) {
	return pool.options.ProfileSelector(ctx, raw)
}

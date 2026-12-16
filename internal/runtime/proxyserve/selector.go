package proxyserve

import (
	"context"

	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
)

func (o Options) StableSelector(ctx context.Context, raw string) (string, error) {
	config := managementproxy.Config{BaseURL: NormalizeServerURL(o.ServerURL)}
	if o.ManagementKey != nil {
		config.ManagementKey = o.ManagementKey()
	}
	return managementproxy.StableSelector(ctx, raw, config)
}

func (pool *Pool) StableSelector(ctx context.Context, raw string) (string, error) {
	return pool.options.StableSelector(ctx, raw)
}

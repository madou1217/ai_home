//go:build darwin || linux || windows

package workspaceconnector

import (
	"context"
	"github.com/madou1217/ai_home/internal/adapters/remotefs"
)

func newWritePlane(ctx context.Context, root, state, workspace string) (writePlane, error) {
	return remotefs.NewMutator(ctx, root, state, workspace)
}

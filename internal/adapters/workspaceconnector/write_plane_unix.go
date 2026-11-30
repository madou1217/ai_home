//go:build darwin || linux || windows

package workspaceconnector

import (
	"context"
	"errors"
	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
)

func newWritePlane(ctx context.Context, root, state, workspace string) (writePlane, error) {
	m, err := remotefs.NewMutator(ctx, root, state, workspace)
	if errors.Is(err, remotefs.ErrAuthorityBinding) || errors.Is(err, journal.ErrScopeConflict) {
		return nil, errors.Join(errWriteAuthorityChanged, err)
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

//go:build linux

package remotefsmount

import (
	"context"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type stagedReplacePolicyKey struct{}

// WithStagedReplacement carries trusted mount-owner policy through the
// provider-neutral workspace lifecycle. Agents cannot set this via FUSE or
// RPC. It is deliberately off by default: POSIX rename must not silently
// become a destination-removal / publication sequence.
func WithStagedReplacement(ctx context.Context) context.Context {
	return context.WithValue(ctx, stagedReplacePolicyKey{}, true)
}

func stagedReplacementAllowed(ctx context.Context) bool {
	allowed, _ := ctx.Value(stagedReplacePolicyKey{}).(bool)
	return allowed
}

func selectReplaceMode(features map[string]bool, allowStaged bool) (p.ReplaceMode, bool) {
	if features[p.WriteFeatureReplaceAtomicDestination] {
		return p.ReplaceAtomicDestination, true
	}
	if allowStaged && features[p.WriteFeatureReplaceStaged] {
		return p.ReplaceRetainedStaged, true
	}
	return "", false
}

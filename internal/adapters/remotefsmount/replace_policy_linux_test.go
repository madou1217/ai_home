//go:build linux

package remotefsmount

import (
	"context"
	"testing"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func TestReplacementPolicyNegotiation(t *testing.T) {
	cases := []struct {
		name     string
		features map[string]bool
		allow    bool
		mode     p.ReplaceMode
		ok       bool
	}{
		{"legacy-unknown", nil, false, "", false},
		{"legacy-not-opt-in", nil, true, "", false},
		{"unix", map[string]bool{p.WriteFeatureReplaceAtomicDestination: true}, false, p.ReplaceAtomicDestination, true},
		{"ntfs-atomic", map[string]bool{p.WriteFeatureReplaceAtomicDestination: true, p.WriteFeatureReplaceStaged: true}, false, p.ReplaceAtomicDestination, true},
		{"ntfs-default", map[string]bool{p.WriteFeatureReplaceStaged: true}, false, "", false},
		{"ntfs-explicit", map[string]bool{p.WriteFeatureReplaceStaged: true}, true, p.ReplaceRetainedStaged, true},
		{"prefer-atomic", map[string]bool{p.WriteFeatureReplaceAtomicDestination: true, p.WriteFeatureReplaceStaged: true}, true, p.ReplaceAtomicDestination, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode, ok := selectReplaceMode(tc.features, tc.allow)
			if mode != tc.mode || ok != tc.ok {
				t.Fatalf("got (%q,%v), want (%q,%v)", mode, ok, tc.mode, tc.ok)
			}
		})
	}
}

func TestStagedReplacementPolicyFollowsWorkspaceLifetime(t *testing.T) {
	ctx := context.Background()
	if stagedReplacementAllowed(ctx) {
		t.Fatal("staged replacement enabled by default")
	}
	child, cancel := context.WithCancel(WithStagedReplacement(ctx))
	defer cancel()
	if !stagedReplacementAllowed(child) {
		t.Fatal("trusted policy lost by workspace context")
	}
	if stagedReplacementAllowed(ctx) {
		t.Fatal("parent policy changed")
	}
}

//go:build darwin || linux || windows

package remotefs

import (
	"testing"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func TestExplicitReplacementModeValidation(t *testing.T) {
	base := p.MutationRequest{ID: uuid.NewString(), Operation: p.MutationRename, Path: "source", ParentIdentity: "root", Destination: "target", DestinationParentIdentity: "root", Expected: &p.MountMetadata{Identity: "source", RemoteFSMetadata: p.RemoteFSMetadata{Kind: "file"}}, DestinationExpected: &p.MountMetadata{Identity: "target", RemoteFSMetadata: p.RemoteFSMetadata{Kind: "file"}}}
	for _, mode := range []p.ReplaceMode{"", p.ReplaceAtomicDestination, p.ReplaceRetainedStaged} {
		r := base
		r.ReplaceMode = mode
		if err := validateMutation(r); err != nil {
			t.Fatalf("mode %q rejected: %v", mode, err)
		}
	}
	for _, mode := range []p.ReplaceMode{p.ReplaceAtomicDestination, p.ReplaceRetainedStaged} {
		r := base
		r.ReplaceMode = mode
		r.DestinationExpected = nil
		if err := validateMutation(r); err == nil {
			t.Fatalf("mode %q accepted without target identity", mode)
		}
		r = base
		r.ReplaceMode = mode
		r.Operation = p.MutationUnlink
		r.Destination = ""
		r.DestinationParentIdentity = ""
		r.DestinationExpected = nil
		if err := validateMutation(r); err == nil {
			t.Fatalf("mode %q accepted on unlink", mode)
		}
	}
	r := base
	r.ReplaceMode = "unknown"
	if err := validateMutation(r); err == nil {
		t.Fatal("unknown semantics accepted")
	}
}

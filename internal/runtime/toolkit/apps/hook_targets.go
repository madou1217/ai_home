package apps

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
	"github.com/madou1217/ai_home/application/providerruntime"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage"
)

// A Provider whose CLI runs with a fake account HOME reads its hook document
// from that HOME, not from the host: the account projection is a separate
// filesystem root. Installing only the host file leaves every projected session
// without session events, so the same managed document has to exist once per
// account projection.
//
// The projection policy is the authority for "this Provider uses a fake HOME";
// this file never branches on Provider names.

var providerPolicies = sync.OnceValue(func() *providerstorage.Registry {
	return providerstorage.New()
})

var fakeHomeProjection = appprojection.ModeFakeHome

// hookTargets returns every hook document the managed hooks must live in.
// The host document is always first, so callers keep reporting the legacy
// TargetPath; projections follow in sorted account order.
func hookTargets(profile resolvedHookProfile, opts Options) []string {
	primary := hookTargetPath(profile, opts)
	if profile.adapter == providers.HookAdapterOpenCodePlugin || len(profile.target) == 0 {
		// The opencode plugin lives under the host XDG config root; it has no
		// account projection of its own.
		if primary == "" {
			return nil
		}
		return []string{primary}
	}
	targets := make([]string, 0, 4)
	if primary != "" {
		targets = append(targets, primary)
	}
	platform := resolvePlatform(opts)
	for _, root := range projectedHookHomeRoots(opts.AIHomeDir, profile.provider) {
		parts := append([]string{root}, profile.target...)
		targets = append(targets, joinPlatformPath(platform, parts...))
	}
	return uniqueStrings(targets)
}

// projectedHookHomeRoots lists the existing fake-HOME projections for one
// Provider. A missing projection is not created here: it only appears once an
// account has started a runtime, and inventing one would look like a session
// migration to the projection layer.
func projectedHookHomeRoots(aiHomeDir, provider string) []string {
	home := strings.TrimSpace(aiHomeDir)
	providerID := strings.ToLower(strings.TrimSpace(provider))
	if home == "" || providerID == "" {
		return nil
	}
	policy, ok := providerPolicies().Policy(providerID)
	if !ok || policy.Mode != fakeHomeProjection {
		return nil
	}
	base := filepath.Join(home, "run", "auth-projections", providerID)
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	roots := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		root := providerruntime.ResolveCLIAuthProjectionDir(filepath.Join(base, entry.Name()), providerID)
		if root != "" {
			roots = append(roots, root)
		}
	}
	sort.Strings(roots)
	return roots
}

func firstHookTarget(targets []string) string {
	if len(targets) == 0 {
		return ""
	}
	return targets[0]
}

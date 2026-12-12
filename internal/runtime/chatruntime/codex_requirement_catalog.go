package chatruntime

import (
	"context"
	"net/http"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
)

// RequirementStageCatalog reads model/list from the exact native WORK account.
// No user project, canonical session, thread or turn is needed for discovery.
func (s *Service) RequirementStageCatalog(ctx context.Context, ref string) ([]ComposerModelEntry, error) {
	if !IsPublicAccountRef(ref) || strings.TrimSpace(ref) != ref {
		return nil, NewError("stage_native_account_required", http.StatusUnprocessableEntity, nil)
	}
	if strings.TrimSpace(s.opts.AIHomeDir) == "" {
		return nil, NewError("stage_native_home_unavailable", http.StatusServiceUnavailable, nil)
	}
	// An empty ProjectPath selects the gateway chat driver, not Codex.
	id := BranchSessionID("requirement-catalog:" + ref)
	workdir, err := ChatWorkingDirectory(s.opts.AIHomeDir, id)
	if err != nil {
		return nil, NewError("stage_native_home_unavailable", http.StatusServiceUnavailable, nil)
	}
	draft := &Session{SessionID: id, ProjectPath: workdir, Provider: "codex", ExecutionAccountRef: ref, State: "idle", Policy: map[string]any{}}
	p, err := s.actors.Prepare(ctx, draft)
	if err != nil {
		return nil, err
	}
	defer p.Dispose()
	driver, ok := p.Entry.Driver.(*CodexSessionDriver)
	if !ok || driver.nativeCatalog == nil || p.Runtime.Provider != "codex" || p.Runtime.RuntimeScope != ref {
		return nil, NewError("stage_native_catalog_unavailable", http.StatusServiceUnavailable, nil)
	}
	catalog, err := driver.nativeCatalog.ReadComposerCatalog(ctx)
	if err != nil {
		return nil, err
	}
	identity := driver.nativeCatalog.client.GetVerifiedAccountIdentity()
	if requireVerifiedExecutionCredential(identity) != nil || identity.AccountRef != ref {
		return nil, NewError("stage_native_account_mismatch", http.StatusConflict, nil)
	}
	// Native availability and effort data come only from model/list. Recheck
	// account state and subtract manual denials; never synthesize extra models.
	resolver := NativeModelCatalogResolver{AccountStore: s.opts.AccountStore, Metadata: s.opts.MetadataIndex}
	target := NativeExecutionDescriptor{Mode: NativeExecutionAccountNative, Provider: "codex", AccountRef: ref}
	_, policies, err := resolver.accountModelPolicies(ctx, target)
	if err != nil {
		return nil, err
	}
	models, _ := catalog["models"].([]ComposerModelEntry)
	out := make([]ComposerModelEntry, 0, len(models))
	for _, model := range models {
		if policy, found := policies[model.ID]; found && policy.ManualPolicy() == accountapp.ModelPolicyForceDisable {
			continue
		}
		if resolver.supportsNativeText("codex", model.ID) {
			out = append(out, model)
		}
	}
	return out, nil
}

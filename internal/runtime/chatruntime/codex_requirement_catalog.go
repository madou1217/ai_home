package chatruntime

import (
	"context"
	"net/http"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/modelmetadata"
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
	seen := make(map[string]bool, len(models))
	for _, model := range models {
		if policy, found := policies[model.ID]; found && policy.ManualPolicy() == accountapp.ModelPolicyForceDisable {
			continue
		}
		if resolver.supportsNativeText("codex", model.ID) {
			out = append(out, model)
			seen[model.ID] = true
		}
	}
	// Custom account endpoints can expose models outside Codex app-server's
	// built-in catalog (for example deepseek/claude relay models). The account
	// launch already binds the endpoint credentials and allows requested models;
	// merge its effective account directory so requirement stages can select them.
	if s.opts.AccountStore != nil {
		if all, err := s.opts.AccountStore.ListAllAccountModels(ctx); err == nil {
			for _, set := range all.Sets {
				if set.AccountRef.String() != ref || set.ProviderID != "codex" {
					continue
				}
				for _, model := range set.Models {
					id := model.ModelID().String()
					if seen[id] || !model.Effective() {
						continue
					}
					if policy, found := policies[id]; found && policy.ManualPolicy() == accountapp.ModelPolicyForceDisable {
						continue
					}
					if !resolver.supportsNativeText("codex", id) {
						continue
					}
					efforts := modelmetadata.ResolveReasoningEfforts(s.opts.MetadataIndex, "codex", id)
					if len(efforts) == 0 {
						efforts = modelmetadata.ResolveReasoningEfforts(s.opts.MetadataIndex, "claude", id)
					}
					if len(efforts) == 0 {
						efforts = []string{"low", "medium", "high", "xhigh"}
					}
					out = append(out, ComposerModelEntry{
						ID:               id,
						Label:            id,
						SupportedEfforts: efforts,
						DefaultEffort:    efforts[0],
					})
					seen[id] = true
				}
			}
		}
	}
	return out, nil
}

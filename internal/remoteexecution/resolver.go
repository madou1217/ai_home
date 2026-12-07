package remoteexecution

import (
	"sort"
	"strings"
)

// CandidateOptions controls filter-before-expand candidate listing and pagination.
type CandidateOptions struct {
	Selector  TargetSelector
	Search    string
	ReadyOnly bool
	Limit     int
	Offset    int
}

// CandidatePage is a bounded, deterministic slice of target candidates.
type CandidatePage struct {
	Candidates []TargetCandidate
	Total      int
	Limit      int
	Offset     int
	Truncated  bool
}

// Resolver applies the same deterministic selection rules for every caller.
type Resolver struct{}

func (Resolver) Resolve(facts Facts, rawSelector TargetSelector) (Resolution, error) {
	selector := NormalizeSelector(rawSelector)
	if err := validateFacts(facts); err != nil {
		return Resolution{}, err
	}
	if selector.ServerID != "" && selector.ServerID != facts.ServerID {
		return Resolution{}, &ResolutionError{Code: "target_server_not_found", Field: "serverId", Value: selector.ServerID, Detail: "selected server identity does not match this AIH Server"}
	}

	workspace, err := selectWorkspace(facts.Workspaces, selector)
	if err != nil {
		return Resolution{}, err
	}
	runner, err := selectRunner(facts.Runners, selector)
	if err != nil {
		return Resolution{}, err
	}
	provider := selector.Provider
	if provider == "" {
		provider = strings.ToLower(strings.TrimSpace(runner.Provider))
	}
	if provider == "" {
		return Resolution{}, &ResolutionError{Code: "target_incomplete", Field: "provider", Detail: "provider must be selected or declared by the harness"}
	}

	account, err := selectAccount(facts.Accounts, facts.Models, selector, provider)
	if err != nil {
		return Resolution{}, err
	}
	model, err := selectModel(facts.Models, selector, provider, account.AccountRef)
	if err != nil {
		return Resolution{}, err
	}
	if model.Provider != provider || model.AccountRef != account.AccountRef {
		return Resolution{}, &ResolutionError{Code: "target_incomplete", Field: "model", Detail: "model does not belong to the selected provider and account"}
	}

	transport := strings.TrimSpace(workspace.Transport)
	if transport == "" {
		transport = TransportSSH
	}
	target := ExecutionTarget{
		ServerProfileID:  selector.ServerProfileID,
		ServerID:         facts.ServerID,
		WorkspaceID:      workspace.ID,
		WorkspaceBinding: workspace.Binding,
		ConnectionID:     workspace.ConnectionID,
		WorkspaceRoot:    workspace.RemoteRoot,
		RootLabel:        workspace.RootLabel,
		Harness:          runner.ID,
		Provider:         provider,
		AccountRef:       account.AccountRef,
		CatalogModelID:   model.CatalogModelID,
		CLIModelName:     model.CLIModelName,
		Transport:        transport,
	}
	target.ID = BuildTargetID(target)
	return Resolution{Target: target, Preflight: BuildPreflight(facts, target, workspace, runner, account, model)}, nil
}

func validateFacts(facts Facts) error {
	if strings.TrimSpace(facts.ServerID) == "" {
		return &ResolutionError{Code: "server_identity_unavailable", Field: "serverId", Detail: "server identity is missing"}
	}
	for _, workspace := range facts.Workspaces {
		if strings.TrimSpace(workspace.ID) == "" {
			return &ResolutionError{Code: "invalid_workspace_fact", Detail: "workspace id is required"}
		}
		if strings.TrimSpace(workspace.RemoteRoot) == "" && strings.TrimSpace(workspace.RootLabel) == "" {
			return &ResolutionError{Code: "invalid_workspace_fact", Detail: "workspace needs a remote root or a connector root label"}
		}
	}
	return nil
}

func selectWorkspace(workspaces []WorkspaceFact, selector TargetSelector) (WorkspaceFact, error) {
	matches := make([]WorkspaceFact, 0, len(workspaces))
	for _, workspace := range workspaces {
		if selector.WorkspaceID != "" && workspace.ID != selector.WorkspaceID {
			continue
		}
		if selector.WorkspaceBinding != "" && workspace.Binding != selector.WorkspaceBinding {
			if selector.WorkspaceID == workspace.ID {
				return WorkspaceFact{}, &ResolutionError{Code: "target_workspace_changed", Field: "workspaceBinding", Detail: "Workspace location changed; select the workspace again"}
			}
			continue
		}
		if selector.ConnectionID != "" && workspace.ConnectionID != selector.ConnectionID {
			continue
		}
		matches = append(matches, workspace)
	}
	return chooseOneWorkspace(matches, selector.WorkspaceID != "" || selector.ConnectionID != "")
}

func chooseOneWorkspace(matches []WorkspaceFact, explicit bool) (WorkspaceFact, error) {
	switch len(matches) {
	case 0:
		code := "target_workspace_required"
		if explicit {
			code = "target_workspace_not_found"
		}
		return WorkspaceFact{}, &ResolutionError{Code: code, Field: "workspaceId"}
	case 1:
		return matches[0], nil
	default:
		return WorkspaceFact{}, &ResolutionError{Code: "target_ambiguous", Field: "workspaceId", Detail: "more than one workspace matches; select workspaceId explicitly"}
	}
}

func selectRunner(runners []RunnerFact, selector TargetSelector) (RunnerFact, error) {
	matches := make([]RunnerFact, 0, len(runners))
	for _, runner := range runners {
		runnerID := strings.ToLower(strings.TrimSpace(runner.ID))
		runnerProvider := strings.ToLower(strings.TrimSpace(runner.Provider))
		if selector.Harness != "" {
			if runnerID != selector.Harness {
				continue
			}
			if selector.Provider != "" && runnerProvider != "" && runnerProvider != selector.Provider {
				continue
			}
			matches = append(matches, runner)
			continue
		}
		if selector.Provider != "" && runnerProvider != selector.Provider {
			continue
		}
		matches = append(matches, runner)
	}
	if len(matches) == 0 {
		return RunnerFact{}, &ResolutionError{Code: "target_runner_not_found", Field: "harness", Value: selector.Harness}
	}
	if len(matches) > 1 {
		return RunnerFact{}, &ResolutionError{Code: "target_ambiguous", Field: "harness", Detail: "more than one runner matches; select harness explicitly"}
	}
	return matches[0], nil
}

func selectAccount(accounts []AccountFact, models []ModelFact, selector TargetSelector, provider string) (AccountFact, error) {
	matches := make([]AccountFact, 0, len(accounts))
	for _, account := range accounts {
		if account.Provider != provider {
			continue
		}
		if selector.AccountRef != "" && account.AccountRef != selector.AccountRef {
			continue
		}
		if selector.AccountRef == "" && selector.Model != "" && !hasModel(models, provider, account.AccountRef, selector.Model) {
			continue
		}
		matches = append(matches, account)
	}
	if len(matches) == 0 {
		code := "target_account_required"
		if selector.AccountRef != "" {
			code = "target_account_not_found"
		}
		return AccountFact{}, &ResolutionError{Code: code, Field: "accountRef", Value: selector.AccountRef}
	}
	if len(matches) > 1 {
		return AccountFact{}, &ResolutionError{Code: "target_ambiguous", Field: "accountRef", Detail: "more than one account matches; select accountRef explicitly"}
	}
	return matches[0], nil
}

func selectModel(models []ModelFact, selector TargetSelector, provider, accountRef string) (ModelFact, error) {
	matches := make([]ModelFact, 0, len(models))
	for _, model := range models {
		if model.Provider != provider || model.AccountRef != accountRef || !model.Effective {
			continue
		}
		if selector.Model != "" && model.CatalogModelID != selector.Model && model.CLIModelName != selector.Model {
			continue
		}
		matches = append(matches, model)
	}
	if len(matches) == 0 {
		code := "target_model_required"
		if selector.Model != "" {
			code = "target_model_not_found"
		}
		return ModelFact{}, &ResolutionError{Code: code, Field: "model", Value: selector.Model}
	}
	if len(matches) > 1 {
		return ModelFact{}, &ResolutionError{Code: "target_ambiguous", Field: "model", Detail: "more than one model matches; select model explicitly"}
	}
	return matches[0], nil
}

func hasModel(models []ModelFact, provider, accountRef, model string) bool {
	for _, candidate := range models {
		if candidate.Provider == provider && candidate.AccountRef == accountRef && candidate.Effective &&
			(candidate.CatalogModelID == model || candidate.CLIModelName == model) {
			return true
		}
	}
	return false
}

// Candidates returns safe, non-executable candidates for UI display. It only
// emits combinations backed by actual account/model facts.
func (r Resolver) Candidates(facts Facts) []TargetCandidate {
	page := r.CandidatesPage(facts, CandidateOptions{})
	return page.Candidates
}

// CandidatesFiltered filters workspaces, runners, accounts, and models by selector
// BEFORE expanding the Cartesian product so filtered queries stay small and fast.
func (r Resolver) CandidatesFiltered(facts Facts, rawSelector TargetSelector) []TargetCandidate {
	page := r.CandidatesPage(facts, CandidateOptions{Selector: rawSelector})
	return page.Candidates
}

// CandidatesPage performs filter-before-expand candidate resolution with optional
// readyOnly filtering and offset/limit pagination.
func (Resolver) CandidatesPage(facts Facts, opts CandidateOptions) CandidatePage {
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}
	limit := opts.Limit
	if limit < 0 {
		limit = 0
	}
	empty := CandidatePage{
		Candidates: []TargetCandidate{},
		Limit:      limit,
		Offset:     offset,
	}
	if validateFacts(facts) != nil {
		return empty
	}
	selector := NormalizeSelector(opts.Selector)
	if selector.ServerID != "" && selector.ServerID != facts.ServerID {
		return empty
	}

	workspaces := make([]WorkspaceFact, 0, len(facts.Workspaces))
	for _, workspace := range facts.Workspaces {
		if selector.WorkspaceBinding != "" && selector.WorkspaceBinding != workspace.Binding {
			continue
		}
		if selector.WorkspaceID != "" && workspace.ID != selector.WorkspaceID {
			continue
		}
		if selector.ConnectionID != "" && workspace.ConnectionID != selector.ConnectionID {
			continue
		}
		if opts.ReadyOnly {
			transport := strings.TrimSpace(workspace.Transport)
			if transport == "" {
				transport = TransportSSH
			}
			switch transport {
			case TransportSSH:
				if strings.TrimSpace(workspace.RemoteRoot) == "" {
					continue
				}
			case TransportConnector:
				if strings.TrimSpace(workspace.RootLabel) == "" || !strings.EqualFold(strings.TrimSpace(workspace.State), "online") {
					continue
				}
			default:
				continue
			}
		}
		workspaces = append(workspaces, workspace)
	}
	if len(workspaces) == 0 {
		return empty
	}

	runners := make([]RunnerFact, 0, len(facts.Runners))
	for _, runner := range facts.Runners {
		runnerID := strings.ToLower(strings.TrimSpace(runner.ID))
		runnerProvider := strings.ToLower(strings.TrimSpace(runner.Provider))
		if selector.Harness != "" && runnerID != selector.Harness {
			continue
		}
		if selector.Provider != "" && runnerProvider != "" && runnerProvider != selector.Provider {
			continue
		}
		if opts.ReadyOnly && !runner.SupportsRemoteTools {
			continue
		}
		runners = append(runners, runner)
	}
	if len(runners) == 0 {
		return empty
	}

	type accountKey struct {
		provider   string
		accountRef string
	}
	accountMap := make(map[accountKey]AccountFact, len(facts.Accounts))
	for _, account := range facts.Accounts {
		provider := strings.ToLower(strings.TrimSpace(account.Provider))
		if selector.Provider != "" && provider != selector.Provider {
			continue
		}
		if selector.AccountRef != "" && account.AccountRef != selector.AccountRef {
			continue
		}
		if opts.ReadyOnly && (!account.Enabled || !account.CredentialKnown) {
			continue
		}
		accountMap[accountKey{provider: provider, accountRef: account.AccountRef}] = account
	}
	if len(accountMap) == 0 {
		return empty
	}

	type modelWithAccount struct {
		model   ModelFact
		account AccountFact
	}
	modelsByProvider := make(map[string][]modelWithAccount)
	allFilteredModels := make([]modelWithAccount, 0)
	for _, model := range facts.Models {
		if !model.Effective {
			continue
		}
		provider := strings.ToLower(strings.TrimSpace(model.Provider))
		if selector.Provider != "" && provider != selector.Provider {
			continue
		}
		if selector.AccountRef != "" && model.AccountRef != selector.AccountRef {
			continue
		}
		if selector.Model != "" && model.CatalogModelID != selector.Model && model.CLIModelName != selector.Model {
			continue
		}
		if opts.ReadyOnly && !model.CatalogAvailable {
			continue
		}
		account, ok := accountMap[accountKey{provider: provider, accountRef: model.AccountRef}]
		if !ok {
			continue
		}
		pair := modelWithAccount{model: model, account: account}
		modelsByProvider[provider] = append(modelsByProvider[provider], pair)
		allFilteredModels = append(allFilteredModels, pair)
	}
	if len(allFilteredModels) == 0 {
		return empty
	}

	result := make([]TargetCandidate, 0)
	search := strings.Fields(strings.ToLower(opts.Search))
	for _, workspace := range workspaces {
		transport := strings.TrimSpace(workspace.Transport)
		if transport == "" {
			transport = TransportSSH
		}
		for _, runner := range runners {
			runnerProvider := strings.ToLower(strings.TrimSpace(runner.Provider))
			var pairs []modelWithAccount
			if runnerProvider != "" {
				pairs = modelsByProvider[runnerProvider]
			} else {
				pairs = allFilteredModels
			}
			for _, pair := range pairs {
				target := ExecutionTarget{
					ServerID: facts.ServerID, WorkspaceID: workspace.ID, ConnectionID: workspace.ConnectionID,
					WorkspaceRoot: workspace.RemoteRoot, RootLabel: workspace.RootLabel,
					Harness: runner.ID, Provider: pair.model.Provider,
					AccountRef: pair.model.AccountRef, CatalogModelID: pair.model.CatalogModelID,
					CLIModelName: pair.model.CLIModelName, Transport: transport,
				}
				target.ID = BuildTargetID(target)
				candidate := TargetCandidate{
					ID: target.ID, ServerID: facts.ServerID, Workspace: workspace, Runner: runner,
					Account: pair.account, Model: pair.model,
				}
				if !candidate.MatchesSearch(search) {
					continue
				}
				preflight := BuildPreflight(facts, target, workspace, runner, pair.account, pair.model)
				if opts.ReadyOnly && !preflight.Ready {
					continue
				}
				candidate.Preflight = preflight
				result = append(result, candidate)
			}
		}
	}

	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	total := len(result)
	if offset >= total {
		return CandidatePage{
			Candidates: []TargetCandidate{},
			Total:      total,
			Limit:      limit,
			Offset:     offset,
			Truncated:  false,
		}
	}
	sliced := result[offset:]
	if limit > 0 && len(sliced) > limit {
		sliced = sliced[:limit]
	}
	return CandidatePage{
		Candidates: sliced,
		Total:      total,
		Limit:      limit,
		Offset:     offset,
		Truncated:  offset+len(sliced) < total,
	}
}

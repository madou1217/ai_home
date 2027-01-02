package aihserver

import (
	"context"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/application/modelalias"
	"github.com/madou1217/ai_home/application/modelmetadata"
	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

var orchestrationVariantEffortSuffixes = []string{
	"minimal",
	"medium",
	"xhigh",
	"ultra",
	"high",
	"low",
	"max",
}

func splitOrchestrationVariantEffortSuffix(modelID string) (string, string, bool) {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	for _, eff := range orchestrationVariantEffortSuffixes {
		suffix := "-" + eff
		if strings.HasSuffix(lower, suffix) && len(lower) > len(suffix) {
			return strings.TrimSuffix(lower, suffix), eff, true
		}
	}
	return "", "", false
}

// buildRequirementsOrchestrationCatalog builds the provider-agnostic model
// catalog consumed by the Requirements Scheduler multi-agent orchestrator.
func buildRequirementsOrchestrationCatalog(
	ctx context.Context,
	aiHomeDir string,
	ladders modelmetadata.ReasoningLadderReader,
	aliases modelalias.DisplayReader,
	routable chatruntime.GatewayModelReader,
) requirements.OrchestrationCatalog {
	type modelAcc struct {
		id             string
		providers      map[string]struct{}
		routable       bool
		isAlias        bool
		effortTarget   string
		effortProvider string
	}
	acc := make(map[string]*modelAcc)
	ensure := func(rawID string) *modelAcc {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return nil
		}
		key := strings.ToLower(id)
		if existing, ok := acc[key]; ok {
			return existing
		}
		item := &modelAcc{id: id, providers: make(map[string]struct{})}
		acc[key] = item
		return item
	}

	loadedFromGateway := false
	if routable != nil {
		if carriers, err := routable.ListRoutableModelCarriers(ctx); err == nil {
			loadedFromGateway = true
			for _, carrier := range carriers {
				prov := strings.ToLower(strings.TrimSpace(carrier.ProviderID()))
				id := strings.TrimSpace(carrier.ModelID().String())
				if prov == "" || id == "" {
					continue
				}
				if item := ensure(id); item != nil {
					item.routable = true
					item.providers[prov] = struct{}{}
				}
			}
		}
	}
	if !loadedFromGateway {
		for _, row := range readRequirementsRoutableModels(ctx, aiHomeDir) {
			if item := ensure(row.modelID); item != nil {
				item.routable = true
				item.providers[row.providerID] = struct{}{}
			}
		}
	}
	if aliases != nil {
		for _, alias := range aliases.ListDisplayModels() {
			item := ensure(alias.Alias)
			if item == nil {
				continue
			}
			item.routable = true
			item.isAlias = true
			prov := strings.ToLower(strings.TrimSpace(alias.Provider))
			if prov != "" && prov != "all" {
				item.providers[prov] = struct{}{}
			}
			if item.effortTarget == "" && strings.TrimSpace(alias.Target) != "" {
				item.effortTarget = strings.TrimSpace(alias.Target)
				item.effortProvider = prov
			}
		}
	}

	routableKeys := make(map[string]bool, len(acc))
	variantStemEfforts := make(map[string]map[string]struct{})
	for key, item := range acc {
		if !item.routable {
			continue
		}
		routableKeys[key] = true
		if _, isAGY := item.providers["agy"]; isAGY || (item.isAlias && item.effortProvider == "agy") {
			if stem, eff, ok := splitOrchestrationVariantEffortSuffix(item.id); ok {
				set := variantStemEfforts[stem]
				if set == nil {
					set = make(map[string]struct{})
					variantStemEfforts[stem] = set
				}
				set[eff] = struct{}{}
			}
		}
	}

	keys := make([]string, 0, len(acc))
	for k := range acc {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	models := make([]requirements.OrchestrationModelOption, 0, len(acc))
	for _, key := range keys {
		item := acc[key]
		if !item.routable {
			continue
		}
		providerList := make([]string, 0, len(item.providers))
		for p := range item.providers {
			providerList = append(providerList, p)
		}
		sort.Strings(providerList)
		efforts := resolveRequirementsModelEfforts(ladders, item.id, providerList, item.effortTarget, item.effortProvider)
		embedded := ""
		if _, isAGY := item.providers["agy"]; isAGY || (item.isAlias && item.effortProvider == "agy") {
			if stem, eff, ok := splitOrchestrationVariantEffortSuffix(item.id); ok {
				if routableKeys[stem] || len(variantStemEfforts[stem]) >= 2 {
					embedded = eff
				}
			}
		}
		models = append(models, requirements.OrchestrationModelOption{
			ID:               item.id,
			Providers:        providerList,
			Routable:         true,
			IsAlias:          item.isAlias,
			SupportedEfforts: efforts,
			EffortDeclared:   len(efforts) > 0,
			EmbeddedEffort:   embedded,
		})
	}

	ordered := inference.CanonicalEffortOrder()
	allEfforts := make([]string, 0, len(ordered))
	for _, e := range ordered {
		allEfforts = append(allEfforts, string(e))
	}
	return requirements.OrchestrationCatalog{
		Models:     models,
		AllEfforts: allEfforts,
	}
}

func resolveRequirementsModelEfforts(
	ladders modelmetadata.ReasoningLadderReader,
	modelID string,
	providerList []string,
	aliasTarget string,
	aliasProvider string,
) []string {
	if ladders == nil {
		return []string{}
	}
	seen := make(map[inference.ReasoningEffort]struct{})
	addFrom := func(prov, model string) {
		if prov == "" || model == "" {
			return
		}
		ladder, found := ladders.LookupReasoningEfforts(prov, model)
		if !found {
			return
		}
		for _, effort := range ladder {
			if effort.IsValid() {
				seen[effort] = struct{}{}
			}
		}
	}
	for _, prov := range providerList {
		addFrom(prov, modelID)
	}
	if len(seen) == 0 && aliasTarget != "" {
		if aliasProvider != "" && aliasProvider != "all" {
			addFrom(aliasProvider, aliasTarget)
		}
		if len(seen) == 0 {
			for _, prov := range []string{"codex", "claude", "agy", "gemini", "opencode", "codebuddy", "grok"} {
				addFrom(prov, aliasTarget)
			}
		}
	}
	if len(seen) == 0 {
		for _, prov := range []string{"codex", "agy", "claude", "gemini"} {
			addFrom(prov, modelID)
		}
	}
	if len(seen) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(seen))
	for _, canonical := range inference.CanonicalEffortOrder() {
		if _, ok := seen[canonical]; ok {
			out = append(out, string(canonical))
		}
	}
	return out
}

type requirementsRoutableModelRow struct {
	providerID string
	modelID    string
}

func readRequirementsRoutableModels(ctx context.Context, aiHomeDir string) []requirementsRoutableModelRow {
	if strings.TrimSpace(aiHomeDir) == "" {
		return nil
	}
	dbPath, err := appstate.DatabasePath(aiHomeDir)
	if err != nil {
		return nil
	}
	db, err := appstate.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return nil
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT a.provider_id, m.model_id
		  FROM account_models m
		  JOIN accounts a ON a.account_ref = m.account_ref
		 WHERE a.enabled = 1
		   AND m.manual_policy <> 'force_disable'
		   AND (m.manual_policy = 'force_enable' OR m.upstream_available = 1)
		 ORDER BY m.model_id ASC, a.provider_id ASC`)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	out := make([]requirementsRoutableModelRow, 0, 128)
	for rows.Next() {
		var prov, model string
		if scanErr := rows.Scan(&prov, &model); scanErr != nil {
			continue
		}
		prov = strings.ToLower(strings.TrimSpace(prov))
		model = strings.TrimSpace(model)
		if prov != "" && model != "" {
			out = append(out, requirementsRoutableModelRow{providerID: prov, modelID: model})
		}
	}
	return out
}

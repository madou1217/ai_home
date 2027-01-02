package webuicodexagentsapi

import (
	"context"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/application/modelalias"
	"github.com/madou1217/ai_home/application/modelmetadata"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/codexagents"
)

// ModelOption 描述可视化选择器里的单个模型候选项。
type ModelOption struct {
	ID               string   `json:"id"`
	Providers        []string `json:"providers"`
	Routable         bool     `json:"routable"`
	CodexOAuthNative bool     `json:"codexOAuthNative"`
	IsAlias          bool     `json:"isAlias,omitempty"`
	SupportedEfforts []string `json:"supportedEfforts"`
	EffortDeclared   bool     `json:"effortDeclared"`
	EmbeddedEffort   string   `json:"embeddedEffort,omitempty"`
}

// ModelCatalog 同时提供 AIH Server 网关跨 Provider 模型与 OAuth 直连 Codex 原生模型。
type ModelCatalog struct {
	AIHServerModels []ModelOption `json:"aihServerModels"`
	OAuthModels     []ModelOption `json:"oauthModels"`
	AccountModels   []ModelOption `json:"accountModels,omitempty"`
	AllEfforts      []string      `json:"allEfforts"`
}

type modelAccumulator struct {
	id               string
	providers        map[string]struct{}
	routable         bool
	codexOAuthNative bool
	isAlias          bool
	effortTarget     string
	effortProvider   string
}

func allCanonicalEfforts() []string {
	ordered := inference.CanonicalEffortOrder()
	out := make([]string, 0, len(ordered))
	for _, item := range ordered {
		out = append(out, string(item))
	}
	return out
}

func buildModelCatalog(
	ctx context.Context,
	aiHomeDir string,
	accountRef string,
	ladders modelmetadata.ReasoningLadderReader,
	aliases modelalias.DisplayReader,
	routable RoutableModelReader,
) ModelCatalog {
	acc := make(map[string]*modelAccumulator)
	ensure := func(rawID string) *modelAccumulator {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return nil
		}
		key := strings.ToLower(id)
		if existing, ok := acc[key]; ok {
			return existing
		}
		item := &modelAccumulator{
			id:        id,
			providers: make(map[string]struct{}),
		}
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
				item := ensure(id)
				if item == nil {
					continue
				}
				item.routable = true
				item.providers[prov] = struct{}{}
				if prov == "codex" && !codexagents.IsCrossProviderModelForOAuth(id) {
					item.codexOAuthNative = true
				}
			}
		}
	}
	if !loadedFromGateway {
		dbRows := readRoutableProviderModels(ctx, aiHomeDir)
		for _, row := range dbRows {
			item := ensure(row.modelID)
			if item == nil {
				continue
			}
			item.routable = true
			item.providers[row.providerID] = struct{}{}
			if row.providerID == "codex" && !codexagents.IsCrossProviderModelForOAuth(row.modelID) {
				item.codexOAuthNative = true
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

	var accountModelSet map[string]struct{}
	if strings.TrimSpace(accountRef) != "" {
		accountIDs := readSingleAccountModels(ctx, aiHomeDir, accountRef)
		if len(accountIDs) > 0 {
			accountModelSet = make(map[string]struct{}, len(accountIDs))
			for _, id := range accountIDs {
				accountModelSet[strings.ToLower(id)] = struct{}{}
				item := ensure(id)
				if item != nil {
					item.routable = true
					item.providers["codex"] = struct{}{}
					if !codexagents.IsCrossProviderModelForOAuth(id) {
						item.codexOAuthNative = true
					}
				}
			}
		}
	}

	routableKeys := make(map[string]bool, len(acc))
	agyStemEfforts := make(map[string]map[string]struct{})
	for key, item := range acc {
		if !item.routable {
			continue
		}
		routableKeys[key] = true
		if hasProvider(item, "agy") || (item.isAlias && item.effortProvider == "agy") {
			if stem, eff, ok := codexagents.SplitVariantEffortSuffix(item.id); ok {
				set := agyStemEfforts[stem]
				if set == nil {
					set = make(map[string]struct{})
					agyStemEfforts[stem] = set
				}
				set[eff] = struct{}{}
			}
		}
	}

	aihServerModels := make([]ModelOption, 0, len(acc))
	oauthModels := make([]ModelOption, 0, 32)
	accountModels := make([]ModelOption, 0, len(accountModelSet))

	keys := make([]string, 0, len(acc))
	for k := range acc {
		keys = append(keys, k)
	}
	sort.Strings(keys)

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

		efforts := resolveEfforts(ladders, item.id, providerList, item.effortTarget, item.effortProvider)
		option := ModelOption{
			ID:               item.id,
			Providers:        providerList,
			Routable:         true,
			CodexOAuthNative: item.codexOAuthNative,
			IsAlias:          item.isAlias,
			SupportedEfforts: efforts,
			EffortDeclared:   len(efforts) > 0,
			EmbeddedEffort:   detectCatalogEmbeddedEffort(item, routableKeys, agyStemEfforts),
		}
		aihServerModels = append(aihServerModels, option)
		if item.codexOAuthNative && !codexagents.IsCrossProviderModelForOAuth(item.id) {
			oauthModels = append(oauthModels, option)
		}
		if _, ok := accountModelSet[key]; ok {
			accountModels = append(accountModels, option)
		}
	}

	return ModelCatalog{
		AIHServerModels: aihServerModels,
		OAuthModels:     oauthModels,
		AccountModels:   accountModels,
		AllEfforts:      allCanonicalEfforts(),
	}
}

func hasProvider(item *modelAccumulator, target string) bool {
	if item == nil {
		return false
	}
	_, ok := item.providers[target]
	return ok
}

// detectCatalogEmbeddedEffort 只在 AGY（Antigravity）目录且同一基础模型存在兄弟变体或基座模型时，
// 判定 -xhigh/-medium/-high/-low 为目录自带推理强度，避免误判 qwen4-max 等普通模型名。
func detectCatalogEmbeddedEffort(
	item *modelAccumulator,
	routableKeys map[string]bool,
	agyStemEfforts map[string]map[string]struct{},
) string {
	if item == nil {
		return ""
	}
	isAGY := hasProvider(item, "agy") || (item.isAlias && item.effortProvider == "agy")
	if !isAGY {
		return ""
	}
	stem, eff, ok := codexagents.SplitVariantEffortSuffix(item.id)
	if !ok {
		return ""
	}
	if routableKeys[stem] || len(agyStemEfforts[stem]) >= 2 {
		return eff
	}
	return ""
}

// BuildEmbeddedEffortMap returns catalog-confirmed embedded effort mappings
// (lowercase model ID -> reasoning effort) for external validation callers such
// as the requirements scheduler orchestration validator.
func BuildEmbeddedEffortMap(
	ctx context.Context,
	aiHomeDir string,
	ladders modelmetadata.ReasoningLadderReader,
	aliases modelalias.DisplayReader,
	routable RoutableModelReader,
) map[string]string {
	return buildModelCatalog(ctx, aiHomeDir, "", ladders, aliases, routable).EmbeddedEffortMap()
}

// EmbeddedEffortMap 返回目录确认为自带推理强度的模型映射（小写模型 ID -> 推理强度）。
func (c ModelCatalog) EmbeddedEffortMap() map[string]string {
	out := make(map[string]string)
	collect := func(options []ModelOption) {
		for _, opt := range options {
			if opt.EmbeddedEffort == "" {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(opt.ID))
			if key != "" {
				out[key] = opt.EmbeddedEffort
			}
		}
	}
	collect(c.AIHServerModels)
	collect(c.OAuthModels)
	collect(c.AccountModels)
	return out
}

func resolveEfforts(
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

type routableModelRow struct {
	providerID string
	modelID    string
}

func readRoutableProviderModels(ctx context.Context, aiHomeDir string) []routableModelRow {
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
	out := make([]routableModelRow, 0, 128)
	for rows.Next() {
		var prov, model string
		if scanErr := rows.Scan(&prov, &model); scanErr != nil {
			continue
		}
		prov = strings.ToLower(strings.TrimSpace(prov))
		model = strings.TrimSpace(model)
		if prov != "" && model != "" {
			out = append(out, routableModelRow{providerID: prov, modelID: model})
		}
	}
	return out
}

func readSingleAccountModels(ctx context.Context, aiHomeDir, accountRef string) []string {
	if strings.TrimSpace(aiHomeDir) == "" || strings.TrimSpace(accountRef) == "" {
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
		SELECT DISTINCT m.model_id
		  FROM account_models m
		 WHERE m.account_ref = ?
		   AND m.manual_policy <> 'force_disable'
		   AND (m.manual_policy = 'force_enable' OR m.upstream_available = 1)
		 ORDER BY m.model_id ASC`, strings.TrimSpace(accountRef))
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0, 32)
	for rows.Next() {
		var model string
		if scanErr := rows.Scan(&model); scanErr != nil {
			continue
		}
		if trimmed := strings.TrimSpace(model); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

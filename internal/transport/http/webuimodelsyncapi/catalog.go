package webuimodelsyncapi

import (
	"context"
	"sort"
	"strings"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/modelalias"
	"github.com/madou1217/ai_home/application/modelcatalogsettings"
	"github.com/madou1217/ai_home/application/modelmetadata"
	"github.com/madou1217/ai_home/application/modelprobes"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accountrefmap"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountsapi"
)

// ModelModalitiesView 对齐 /v1/models 的 aih_modalities 字段。
type ModelModalitiesView = modelmetadata.ModalitiesView

// OpenAIModelItem 对齐 WebUI OpenAI 模型列表里的 data[] 条目。
type OpenAIModelItem struct {
	ID                  string              `json:"id"`
	Object              string              `json:"object"`
	Created             int64               `json:"created"`
	OwnedBy             string              `json:"owned_by"`
	AIHModalities       ModelModalitiesView `json:"aih_modalities"`
	AIHReasoningEfforts []string            `json:"aih_reasoning_efforts,omitempty"`
	Providers           []string            `json:"providers"`
	AccountRefs         []string            `json:"account_refs"`
	// SupportedEndpoints 是对外简版：该模型可被调用的客户端入口路径。
	SupportedEndpoints []string `json:"supported_endpoints,omitempty"`
	// EndpointCapabilities 是**内部账本**：区分原生与转换，并记录是哪几家
	// Provider 撑起这条入口。对外只暴露上面的路径数组；这里保留完整事实，
	// 供 WebUI 展示与排障使用。
	EndpointCapabilities []EndpointCapabilityView `json:"endpoint_capabilities,omitempty"`
}

// EndpointCapabilityView 是一条入口能力的展示投影。
type EndpointCapabilityView struct {
	Path      string   `json:"path"`
	Mode      string   `json:"mode"`
	Providers []string `json:"providers,omitempty"`
}

// ManagedModelItem 对齐 WebUI 模型管理页的 managedData[] 条目。
type ManagedModelItem struct {
	ID                  string                              `json:"id"`
	Object              string                              `json:"object"`
	Created             int64                               `json:"created"`
	OwnedBy             string                              `json:"owned_by"`
	AIHModalities       ModelModalitiesView                 `json:"aih_modalities"`
	AIHReasoningEfforts []string                            `json:"aih_reasoning_efforts,omitempty"`
	Provider            string                              `json:"provider"`
	AccountRef          string                              `json:"accountRef"`
	Enabled             bool                                `json:"enabled"`
	Manual              bool                                `json:"manual"`
	DefaultModel        bool                                `json:"defaultModel"`
	Source              string                              `json:"source"`
	Providers           []string                            `json:"providers"`
	Description         string                              `json:"description"`
	CustomPricing       *modelcatalogsettings.CustomPricing `json:"customPricing,omitempty"`
	RelayEfforts        *[]string                           `json:"relayEfforts,omitempty"`
	UpdatedAt           int64                               `json:"updatedAt"`
}

// AccountSummary 对齐 WebUI 模型页与账号详情页的 accounts[] 汇总行。
type AccountSummary struct {
	Provider    string `json:"provider"`
	AccountRef  string `json:"accountRef"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	APIKeyMode  bool   `json:"apiKeyMode"`
	AuthType    string `json:"authType"`
}

// AccountScope 表示账号过滤作用域；全局读取时整个字段序列化为 null。
type AccountScope struct {
	AccountRef string `json:"accountRef"`
}

// ProbeStatus 是一个账号最近一次模型探测的状态声明。
//
// 状态与退避节奏全部来自 application/modelprobes（单一声明点）；这里只负责
// 把它透出给 WebUI，前端不再用「有没有错误/时间戳」自行推导状态。
type ProbeStatus struct {
	// State 取 pending / ok / retrying / failed。
	State string `json:"state"`
	// ErrorCode 是稳定的失败分类；成功时为空。
	ErrorCode string `json:"errorCode,omitempty"`
	// Error 是失败原因文案。
	Error string `json:"error,omitempty"`
	// Retryable 表示会自动重新探测。
	Retryable bool `json:"retryable"`
	// ProbedAt 是最近一次探测时刻（毫秒）。
	ProbedAt int64 `json:"probedAt"`
	// NextAttemptAt 是按退避计算的最早自动重试时刻（毫秒）；不可重试时省略。
	NextAttemptAt int64 `json:"nextAttemptAt,omitempty"`
}

// CatalogResponse 对齐 WebUI /v0/webui/models/catalog 的完整响应形状。
type CatalogResponse struct {
	OK              bool                         `json:"ok"`
	Endpoint        string                       `json:"endpoint"`
	Cached          bool                         `json:"cached"`
	UpdatedAt       int64                        `json:"updatedAt"`
	Source          string                       `json:"source"`
	Sources         int                          `json:"sources"`
	ScannedAccounts int                          `json:"scannedAccounts"`
	FirstError      string                       `json:"firstError"`
	AccountScope    *AccountScope                `json:"accountScope"`
	Data            []OpenAIModelItem            `json:"data"`
	ManagedData     []ManagedModelItem           `json:"managedData"`
	Metadata        map[string]any               `json:"metadata"`
	Labels          map[string]map[string]string `json:"labels"`
	// ContextLimits 是 accountRef -> modelID -> 上游声明的上下文窗口；
	// 与 Node 的 cache:webui-models-snapshot.json 保持同一形状。
	ContextLimits      map[string]map[string]int `json:"contextLimits"`
	Accounts           []AccountSummary          `json:"accounts"`
	ByProvider         map[string][]string       `json:"byProvider"`
	ByAccountRef       map[string][]string       `json:"byAccountRef"`
	ErrorsByAccountRef map[string]string         `json:"errorsByAccountRef"`
	AccountProbedAt    map[string]int64          `json:"accountProbedAt"`
	// AccountProbeStatus 是状态与退避的唯一读模型；accountProbedAt/errorsByAccountRef
	// 继续保留以兼容旧客户端。
	AccountProbeStatus map[string]ProbeStatus `json:"accountProbeStatus"`
	SettingsUpdatedAt  int64                  `json:"settingsUpdatedAt"`
	CatalogGeneration  int64                  `json:"catalogGeneration"`
}

type catalogModelEntry struct {
	id         string
	provider   string
	accountRef string
	source     string
	manual     bool
	enabled    bool
	setting    *modelcatalogsettings.AccountModel
}

type modelOwnership struct {
	providers   map[string]struct{}
	accountRefs map[string]struct{}
}

func (handler *Handler) buildCatalog(ctx context.Context, scopedAccountRef string) (CatalogResponse, error) {
	now := handler.now()
	catalog, err := handler.store.ListAllAccountModels(ctx)
	if err != nil {
		return CatalogResponse{}, err
	}
	overviews, err := listAllAccountOverviews(ctx, handler.store)
	if err != nil {
		return CatalogResponse{}, err
	}
	rowsByRef := handler.loadAccountRowsMap(ctx)
	settings := handler.loadSettingsBestEffort(ctx)
	snapshot := handler.loadSnapshotBestEffort(ctx)
	labels := snapshot.Labels
	if labels == nil {
		labels = map[string]map[string]string{}
	}
	contextLimits := snapshot.ContextLimits
	if contextLimits == nil {
		contextLimits = map[string]map[string]int{}
	}
	refTable := handler.loadRefTableBestEffort(ctx)
	aliases := handler.loadAliasesBestEffort(ctx)

	modelCatalogProviders, providerSet := resolveModelCatalogProviders(handler.catalog)
	settingsLookup := indexAccountModelSettings(settings, refTable)
	legacyDisabled := indexDisabledLegacyModels(settings)

	accountsByRef := buildAccountSummariesMap(overviews, rowsByRef, settings, providerSet)
	accountSummaries := sortAccountSummaries(accountsByRef)

	byAccountRef := make(map[string][]string)
	errorsByAccountRef := make(map[string]string)
	accountProbedAt := make(map[string]int64)
	globalFirstError := ""
	sources := 0
	scannedAccounts := 0

	catalogEntries := make([]catalogModelEntry, 0)
	entryIndex := make(map[string]int)

	addEntry := func(entry catalogModelEntry) {
		key := entry.accountRef + "\x00" + strings.ToLower(entry.id)
		if idx, exists := entryIndex[key]; exists {
			prev := &catalogEntries[idx]
			if entrySourcePriority(entry.source) > entrySourcePriority(prev.source) {
				prev.source = entry.source
			}
			if entry.manual {
				prev.manual = true
			}
			if entry.setting != nil {
				prev.setting = entry.setting
				prev.enabled = entry.setting.Enabled
			}
			return
		}
		entryIndex[key] = len(catalogEntries)
		catalogEntries = append(catalogEntries, entry)
	}

	probes := modelprobes.FromSets(catalog.Sets)
	// 探测状态先于 Provider 目录过滤构建：即使某个 Provider 不在目录能力表里，
	// 账号页也需要知道「探过、失败还是从未探测」，否则失败账号会退回「待探测」。
	accountProbeStatus := make(map[string]ProbeStatus, len(probes))
	for _, probe := range probes {
		if !probe.Probed() {
			continue
		}
		status := ProbeStatus{
			State:     string(probe.Status),
			ErrorCode: probe.ErrorCode,
			Error:     probe.ErrorText,
			Retryable: probe.Retryable,
			ProbedAt:  probe.ProbedAt.UnixMilli(),
		}
		if !probe.NextAttemptAt.IsZero() {
			status.NextAttemptAt = probe.NextAttemptAt.UnixMilli()
		}
		accountProbeStatus[probe.AccountRef] = status
	}
	for index, set := range catalog.Sets {
		ref := set.AccountRef.String()
		if !providerSet[set.ProviderID] {
			continue
		}
		if scopedAccountRef != "" && ref != scopedAccountRef {
			continue
		}
		probe := probes[index]
		// scannedAccounts 只数真正发生过探测尝试的条目：从未探测的账号（例如只有
		// 人工登记模型）没有「扫描过」的事实，计进来会让计数名不副实。
		if probe.Probed() {
			scannedAccounts++
		}

		for _, model := range set.Models {
			modelID := model.ModelID().String()

			setting := lookupAccountModelSetting(settingsLookup, ref, modelID)
			isManual := (setting != nil && setting.Manual) || (!model.UpstreamAvailable() && model.ManualPolicy() == accountapp.ModelPolicyForceEnable)
			if !model.UpstreamAvailable() && !isManual {
				continue
			}

			enabled := model.ManualPolicy() != accountapp.ModelPolicyForceDisable
			if setting != nil {
				enabled = setting.Enabled
			} else if legDisabled, hasLegacy := legacyDisabled[legacySettingKey(set.ProviderID, modelID)]; hasLegacy && legDisabled {
				enabled = false
			}
			source := "webui-probe"
			if isManual {
				source = "manual"
			}
			addEntry(catalogModelEntry{
				id:         modelID,
				provider:   set.ProviderID,
				accountRef: ref,
				source:     source,
				manual:     isManual,
				enabled:    enabled,
				setting:    setting,
			})
		}

		discoveredIDs := append([]string(nil), probe.Discovered...)
		sort.Strings(discoveredIDs)
		if len(discoveredIDs) > 0 {
			sources++
			byAccountRef[ref] = discoveredIDs
		} else if probe.Probed() && probe.ErrorText == "" {
			byAccountRef[ref] = []string{}
		}
		if probe.Probed() {
			accountProbedAt[ref] = probe.ProbedAt.UnixMilli()
		}
		if probe.ErrorText != "" {
			errorsByAccountRef[ref] = probe.ErrorText
			if globalFirstError == "" {
				globalFirstError = probe.ErrorText
			}
		}
	}

	// 补充仅存于 model-catalog-settings 中的手工模型（例如尚未触发或已从 account_models 清理的记录）。
	for i := range settings.AccountModels {
		record := &settings.AccountModels[i]
		canonicalRef := record.AccountRef
		if translated := refTable.GoRef(record.AccountRef); translated != "" {
			canonicalRef = translated
		}
		if scopedAccountRef != "" && canonicalRef != scopedAccountRef {
			continue
		}
		if record.Provider != "" && !providerSet[record.Provider] {
			continue
		}
		if !record.Manual {
			continue
		}
		addEntry(catalogModelEntry{
			id:         record.ID,
			provider:   record.Provider,
			accountRef: canonicalRef,
			source:     "manual",
			manual:     true,
			enabled:    record.Enabled,
			setting:    record,
		})
	}

	// 按 (provider, accountRef, id) 排序，保持与 Node buildManagedModelItems 一致的稳定序。
	sort.Slice(catalogEntries, func(left, right int) bool {
		if catalogEntries[left].provider != catalogEntries[right].provider {
			return catalogEntries[left].provider < catalogEntries[right].provider
		}
		if catalogEntries[left].accountRef != catalogEntries[right].accountRef {
			return catalogEntries[left].accountRef < catalogEntries[right].accountRef
		}
		return catalogEntries[left].id < catalogEntries[right].id
	})

	// 汇总每个模型 ID 的完整归属集合（providers / account_refs），必须在按 ID 去重前计算。
	ownershipByID := make(map[string]*modelOwnership)
	enabledCatalogModels := make([]catalogModelEntry, 0, len(catalogEntries))
	for _, entry := range catalogEntries {
		own := ownershipByID[entry.id]
		if own == nil {
			own = &modelOwnership{
				providers:   make(map[string]struct{}),
				accountRefs: make(map[string]struct{}),
			}
			ownershipByID[entry.id] = own
		}
		if entry.provider != "" && providerSet[entry.provider] {
			own.providers[entry.provider] = struct{}{}
		}
		if entry.accountRef != "" {
			own.accountRefs[entry.accountRef] = struct{}{}
		}
		if entry.enabled {
			enabledCatalogModels = append(enabledCatalogModels, entry)
		}
	}

	// 生成最终展示条目（data）：单账号作用域不混入全局别名；全局视图按 ID 去重并合并有效别名。
	finalEntries := make([]catalogModelEntry, 0, len(enabledCatalogModels))
	visibleByID := make(map[string]struct{}, len(enabledCatalogModels))
	for _, entry := range enabledCatalogModels {
		if _, exists := visibleByID[entry.id]; exists {
			continue
		}
		visibleByID[entry.id] = struct{}{}
		finalEntries = append(finalEntries, entry)
	}
	if scopedAccountRef == "" {
		aliasEntries := expandEnabledAliasEntries(aliases, enabledCatalogModels, legacyDisabled, handler.aliasExpander, now)
		for _, aliasEntry := range aliasEntries {
			if _, exists := visibleByID[aliasEntry.id]; exists {
				continue
			}
			visibleByID[aliasEntry.id] = struct{}{}
			finalEntries = append(finalEntries, aliasEntry)
		}
	}

	updatedAtMS := maxInt64(catalog.UpdatedAtMS, settings.UpdatedAtMS)
	summary := snapshot.Summary()
	if summary.UpdatedAtMS > updatedAtMS {
		updatedAtMS = summary.UpdatedAtMS
	}
	if sources == 0 {
		sources = summary.Sources
	}
	if scannedAccounts == 0 {
		scannedAccounts = summary.ScannedAccounts
	}
	createdSec := now.Unix()
	if updatedAtMS > 0 {
		createdSec = updatedAtMS / 1000
	}

	data := make([]OpenAIModelItem, 0, len(finalEntries))
	metadataMap := make(map[string]any, len(finalEntries))
	for _, entry := range finalEntries {
		own := ownershipByID[entry.id]
		providersList := sortedSetKeys(nil)
		accountRefsList := sortedSetKeys(nil)
		if own != nil {
			providersList = sortedSetKeys(own.providers)
			accountRefsList = sortedSetKeys(own.accountRefs)
		}
		ownedBy := modelmetadata.ResolveModelOwner(entry.provider, entry.id)
		item := OpenAIModelItem{
			ID:                  entry.id,
			Object:              "model",
			Created:             createdSec,
			OwnedBy:             ownedBy,
			AIHModalities:       modelmetadata.ResolveModalities(handler.modalities, entry.provider, entry.id),
			AIHReasoningEfforts: modelmetadata.ResolveReasoningEfforts(handler.modalities, entry.provider, entry.id),
			Providers:           providersList,
			AccountRefs:         accountRefsList,
		}
		if handler.catalog != nil {
			caps := mergeProviderEndpointCapabilities(handler.catalog, providersList)
			item.SupportedEndpoints = providers.EndpointPaths(caps)
			if len(caps) > 0 {
				views := make([]EndpointCapabilityView, 0, len(caps))
				for _, cap := range caps {
					views = append(views, EndpointCapabilityView{
						Path:      cap.Path,
						Mode:      string(cap.Mode),
						Providers: cap.Providers,
					})
				}
				item.EndpointCapabilities = views
			}
		}
		data = append(data, item)
		if _, exists := metadataMap[entry.id]; !exists {
			if meta := handler.resolveMetadataMap(ctx, entry.provider, entry.id, now); meta != nil {
				metadataMap[entry.id] = meta
			}
		}
	}

	managedData := make([]ManagedModelItem, 0, len(catalogEntries))
	for _, entry := range catalogEntries {
		ownedBy := modelmetadata.ResolveModelOwner(entry.provider, entry.id)
		modalities := modelmetadata.ResolveModalities(handler.modalities, entry.provider, entry.id)
		efforts := modelmetadata.ResolveReasoningEfforts(handler.modalities, entry.provider, entry.id)
		var (
			defaultModel  bool
			description   string
			customPricing *modelcatalogsettings.CustomPricing
			relayEfforts  *[]string
			updatedAt     int64
		)
		source := entry.source
		if entry.setting != nil {
			defaultModel = entry.setting.DefaultModel
			description = entry.setting.Description
			customPricing = entry.setting.CustomPricing
			relayEfforts = entry.setting.RelayEfforts
			updatedAt = entry.setting.UpdatedAtMS
			if entry.setting.Manual {
				source = "manual"
			}
		}
		providersField := []string{}
		if entry.provider != "" {
			providersField = []string{entry.provider}
		}
		// 元数据按 model id 去重放在顶层 metadata；账号行不再重复携带同一份成本/能力表。
		// data 循环已解析过的模型不再重复走 Resolver。
		if _, exists := metadataMap[entry.id]; !exists {
			metadataMap[entry.id] = handler.resolveMetadataMap(ctx, entry.provider, entry.id, now)
		}
		managedData = append(managedData, ManagedModelItem{
			ID:                  entry.id,
			Object:              "model",
			Created:             createdSec,
			OwnedBy:             ownedBy,
			AIHModalities:       modalities,
			AIHReasoningEfforts: efforts,
			Provider:            entry.provider,
			AccountRef:          entry.accountRef,
			Enabled:             entry.enabled,
			Manual:              entry.manual,
			DefaultModel:        defaultModel,
			Source:              source,
			Providers:           providersField,
			Description:         description,
			CustomPricing:       customPricing,
			RelayEfforts:        relayEfforts,
			UpdatedAt:           updatedAt,
		})
	}

	byProvider := buildByProviderMap(modelCatalogProviders, data, finalEntries, ownershipByID, visibleByID)

	var scope *AccountScope
	firstError := globalFirstError
	if firstError == "" {
		firstError = summary.FirstError
	}
	if scopedAccountRef != "" {
		scope = &AccountScope{AccountRef: scopedAccountRef}
		firstError = errorsByAccountRef[scopedAccountRef]
	}

	sourceLabel := "go-account-models"
	if scannedAccounts == 0 && len(data) == 0 && len(managedData) == 0 {
		sourceLabel = "empty"
	}

	// labels/contextLimits 优先来自 Go 的 modelmetadata 目录（models.dev），
	// host snapshot 只补目录没有声明的 provider/model。
	labels, contextLimits = handler.mergeMetadataFacts(labels, contextLimits, accountSummaries, byAccountRef)

	return CatalogResponse{
		OK:                 true,
		Endpoint:           "/v1/models",
		Cached:             false,
		UpdatedAt:          updatedAtMS,
		Source:             sourceLabel,
		Sources:            sources,
		ScannedAccounts:    scannedAccounts,
		FirstError:         firstError,
		AccountScope:       scope,
		Data:               data,
		ManagedData:        managedData,
		Metadata:           metadataMap,
		Labels:             labels,
		ContextLimits:      contextLimits,
		Accounts:           accountSummaries,
		ByProvider:         byProvider,
		ByAccountRef:       byAccountRef,
		ErrorsByAccountRef: errorsByAccountRef,
		AccountProbedAt:    accountProbedAt,
		AccountProbeStatus: accountProbeStatus,
		SettingsUpdatedAt:  settings.UpdatedAtMS,
		CatalogGeneration:  catalog.Generation,
	}, nil
}

// mergeMetadataFacts 用 modelmetadata 目录补全 labels（provider/model 显示名）和
// contextLimits（accountRef/model 上下文窗口）。传入的 snapshot 值作为兜底，
// 目录命中时覆盖；目录未命中时保留原值。
func (handler *Handler) mergeMetadataFacts(
	labels map[string]map[string]string,
	contextLimits map[string]map[string]int,
	accounts []AccountSummary,
	byAccountRef map[string][]string,
) (map[string]map[string]string, map[string]map[string]int) {
	if handler == nil || handler.modalities == nil {
		return labels, contextLimits
	}
	nameLookup, _ := handler.modalities.(modelmetadata.DisplayNameLookup)
	windows := make(map[string]int)
	windowLooked := make(map[string]struct{})
	for _, account := range accounts {
		ref := strings.TrimSpace(account.AccountRef)
		provider := strings.TrimSpace(account.Provider)
		if ref == "" || provider == "" {
			continue
		}
		for _, rawModel := range byAccountRef[ref] {
			model := strings.TrimSpace(rawModel)
			if model == "" {
				continue
			}
			key := provider + "\x00" + model
			if _, seen := windowLooked[key]; !seen {
				windowLooked[key] = struct{}{}
				if window, found := handler.modalities.LookupContextWindow(provider, model); found && window > 0 {
					windows[key] = window
				}
			}
			if window, found := windows[key]; found {
				if contextLimits == nil {
					contextLimits = make(map[string]map[string]int)
				}
				if contextLimits[ref] == nil {
					contextLimits[ref] = make(map[string]int)
				}
				contextLimits[ref][model] = window
			}
			if nameLookup != nil {
				name, found := nameLookup.LookupDisplayName(provider, model)
				name = strings.TrimSpace(name)
				if !found || name == "" {
					continue
				}
				if labels == nil {
					labels = make(map[string]map[string]string)
				}
				if labels[provider] == nil {
					labels[provider] = make(map[string]string)
				}
				labels[provider][model] = name
			}
		}
	}
	return labels, contextLimits
}

func listAllAccountOverviews(ctx context.Context, store Store) ([]accountapp.AccountOverview, error) {
	var all []accountapp.AccountOverview
	var afterRef = ""
	for {
		var parsedCursor = accountapp.OverviewQuery{}
		var err error
		if afterRef == "" {
			parsedCursor, err = accountapp.NewOverviewQuery("", accountapp.MaxOverviewLimit)
		} else {
			parsedCursor, err = accountapp.NewOverviewQuery(mustParseAccountRef(afterRef), accountapp.MaxOverviewLimit)
		}
		if err != nil {
			return nil, err
		}
		page, err := store.ListAccountOverviews(ctx, parsedCursor)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < accountapp.MaxOverviewLimit {
			break
		}
		afterRef = page[len(page)-1].Account().Ref().String()
	}
	return all, nil
}

func resolveModelCatalogProviders(catalog *providers.Catalog) ([]string, map[string]bool) {
	if catalog == nil {
		if built, err := providers.NewCatalog(providers.BuiltinManifest()); err == nil {
			catalog = built
		}
	}
	var ids []string
	set := make(map[string]bool)
	if catalog == nil {
		return ids, set
	}
	for _, def := range catalog.List() {
		hasCap := false
		for _, capItem := range def.Capabilities {
			if capItem == providers.CapabilityModelCatalog {
				hasCap = true
				break
			}
		}
		if hasCap {
			ids = append(ids, def.ID)
			set[def.ID] = true
		}
	}
	return ids, set
}

func buildAccountSummariesMap(
	overviews []accountapp.AccountOverview,
	rowsByRef map[string]webuiaccountsapi.Row,
	settings modelcatalogsettings.Settings,
	providerSet map[string]bool,
) map[string]AccountSummary {
	accountsByRef := make(map[string]AccountSummary, len(overviews))
	for _, overview := range overviews {
		provider := overview.Account().ProviderID()
		if !providerSet[provider] {
			continue
		}
		ref := overview.Account().Ref().String()
		row, hasRow := rowsByRef[ref]
		displayName := firstNonEmpty(overview.DisplayName(), overview.Email(), ref)
		email := strings.TrimSpace(overview.Email())
		authType := firstNonEmpty(
			normalizeAuthType(overview.AuthMode()),
			normalizeAuthType(overview.AuthKind()),
			strings.TrimSpace(overview.AuthKind()),
		)
		apiKeyMode := authType == "api-key" || authType == "auth-token"
		if hasRow {
			displayName = firstNonEmpty(row.DisplayName, row.Email, displayName)
			email = firstNonEmpty(row.Email, email)
			apiKeyMode = row.APIKeyMode
			authType = firstNonEmpty(normalizeAuthType(row.AuthMode), authType)
		}
		accountsByRef[ref] = AccountSummary{
			Provider:    provider,
			AccountRef:  ref,
			DisplayName: displayName,
			Email:       email,
			APIKeyMode:  apiKeyMode,
			AuthType:    authType,
		}
	}
	for _, record := range settings.AccountModels {
		if !record.Manual || record.AccountRef == "" {
			continue
		}
		if record.Provider != "" && !providerSet[record.Provider] {
			continue
		}
		if _, exists := accountsByRef[record.AccountRef]; exists {
			continue
		}
		accountsByRef[record.AccountRef] = AccountSummary{
			Provider:    record.Provider,
			AccountRef:  record.AccountRef,
			DisplayName: record.AccountRef,
			Email:       "",
			APIKeyMode:  false,
			AuthType:    "",
		}
	}
	return accountsByRef
}

func sortAccountSummaries(accountsByRef map[string]AccountSummary) []AccountSummary {
	out := make([]AccountSummary, 0, len(accountsByRef))
	for _, summary := range accountsByRef {
		out = append(out, summary)
	}
	sort.Slice(out, func(left, right int) bool {
		if out[left].Provider != out[right].Provider {
			return out[left].Provider < out[right].Provider
		}
		return out[left].AccountRef < out[right].AccountRef
	})
	return out
}

func expandEnabledAliasEntries(
	aliases []modelalias.Record,
	enabledCatalog []catalogModelEntry,
	legacyDisabled map[string]bool,
	expander modelmetadata.AliasExpander,
	now time.Time,
) []catalogModelEntry {
	if len(aliases) == 0 || len(enabledCatalog) == 0 {
		return nil
	}
	modelsByAll := make(map[string]struct{}, len(enabledCatalog))
	modelsByProvider := make(map[string]map[string]struct{})
	for _, entry := range enabledCatalog {
		modelsByAll[entry.id] = struct{}{}
		if entry.provider != "" {
			pm := modelsByProvider[entry.provider]
			if pm == nil {
				pm = make(map[string]struct{})
				modelsByProvider[entry.provider] = pm
			}
			pm[entry.id] = struct{}{}
		}
	}

	hasTarget := func(target, targetProvider string) bool {
		if targetProvider == "" || targetProvider == modelalias.TargetProviderAuto {
			_, ok := modelsByAll[target]
			return ok
		}
		_, ok := modelsByProvider[targetProvider][target]
		return ok
	}

	out := make([]catalogModelEntry, 0)
	for _, alias := range aliases {
		if alias.Enabled != nil && !*alias.Enabled {
			continue
		}
		aliasName := strings.TrimSpace(alias.Alias)
		targetName := strings.TrimSpace(alias.Target)
		if aliasName == "" || targetName == "" {
			continue
		}
		if !hasTarget(targetName, strings.TrimSpace(alias.TargetProvider)) {
			continue
		}
		provider := strings.TrimSpace(alias.Provider)
		if provider == "" || provider == modelalias.ScopeAll {
			provider = ""
		}
		if !strings.HasSuffix(aliasName, "*") {
			if legacyDisabled[legacySettingKey("", aliasName)] || (provider != "" && legacyDisabled[legacySettingKey(provider, aliasName)]) {
				continue
			}
			out = append(out, catalogModelEntry{
				id:       aliasName,
				provider: provider,
				source:   "alias",
				enabled:  true,
			})
			continue
		}
		if expander == nil {
			continue
		}
		for _, expandedID := range expander.ListWildcardAliasModels(aliasName, now) {
			if legacyDisabled[legacySettingKey("", expandedID)] || (provider != "" && legacyDisabled[legacySettingKey(provider, expandedID)]) {
				continue
			}
			out = append(out, catalogModelEntry{
				id:       expandedID,
				provider: provider,
				source:   "alias",
				enabled:  true,
			})
		}
	}
	return out
}

func buildByProviderMap(
	modelCatalogProviders []string,
	data []OpenAIModelItem,
	finalEntries []catalogModelEntry,
	ownershipByID map[string]*modelOwnership,
	visibleByID map[string]struct{},
) map[string][]string {
	grouped := make(map[string]map[string]struct{}, len(modelCatalogProviders))
	for _, provider := range modelCatalogProviders {
		grouped[provider] = make(map[string]struct{})
	}
	for _, item := range data {
		provider := modelmetadata.ResolveOpenAIProviderFromModel(item.ID, item.OwnedBy)
		if provider != "" {
			if set := grouped[provider]; set != nil {
				set[item.ID] = struct{}{}
			}
		}
	}
	for _, entry := range finalEntries {
		if entry.provider == "" {
			continue
		}
		if set := grouped[entry.provider]; set != nil {
			set[entry.id] = struct{}{}
		}
	}
	for modelID, own := range ownershipByID {
		if _, visible := visibleByID[modelID]; !visible {
			continue
		}
		for provider := range own.providers {
			if set := grouped[provider]; set != nil {
				set[modelID] = struct{}{}
			}
		}
	}
	out := make(map[string][]string, len(modelCatalogProviders))
	for _, provider := range modelCatalogProviders {
		list := sortedSetKeys(grouped[provider])
		out[provider] = list
	}
	return out
}

func indexAccountModelSettings(
	settings modelcatalogsettings.Settings,
	refTable accountrefmap.Table,
) map[string]*modelcatalogsettings.AccountModel {
	out := make(map[string]*modelcatalogsettings.AccountModel, len(settings.AccountModels))
	for i := range settings.AccountModels {
		record := &settings.AccountModels[i]
		ref := record.AccountRef
		if mapped := refTable.GoRef(ref); mapped != "" {
			ref = mapped
		}
		key := ref + "\x00" + strings.ToLower(strings.TrimSpace(record.ID))
		if _, exists := out[key]; !exists {
			out[key] = record
		}
	}
	return out
}

func lookupAccountModelSetting(
	index map[string]*modelcatalogsettings.AccountModel,
	accountRef, modelID string,
) *modelcatalogsettings.AccountModel {
	if len(index) == 0 {
		return nil
	}
	return index[accountRef+"\x00"+strings.ToLower(strings.TrimSpace(modelID))]
}

func indexDisabledLegacyModels(settings modelcatalogsettings.Settings) map[string]bool {
	out := make(map[string]bool)
	for _, record := range settings.LegacyModels {
		if !record.Enabled {
			out[legacySettingKey(record.Provider, record.ID)] = true
		}
	}
	return out
}

func legacySettingKey(provider, modelID string) string {
	return strings.ToLower(strings.TrimSpace(provider)) + "\x00" + strings.ToLower(strings.TrimSpace(modelID))
}

func entrySourcePriority(source string) int {
	switch source {
	case "manual":
		return 4
	case "webui-probe":
		return 3
	case "account":
		return 2
	case "descriptor":
		return 1
	default:
		return 0
	}
}

func normalizeAuthType(raw string) string {
	norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "_", "-")
	switch norm {
	case "api-key", "apikey":
		return "api-key"
	case "auth-token", "authtoken", "claude-code-token":
		return "auth-token"
	case "oauth", "oauth-browser", "oauth-device":
		return norm
	default:
		return ""
	}
}

func sortedSetKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for item := range set {
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// mergeProviderEndpointCapabilities 把一组 Provider 的入口能力合并成模型级账本。
func mergeProviderEndpointCapabilities(
	catalog *providers.Catalog,
	providerIDs []string,
) []providers.EndpointCapability {
	if catalog == nil || len(providerIDs) == 0 {
		return nil
	}
	wires := providers.DefaultEndpointWires()
	perProvider := make([][]providers.EndpointCapability, 0, len(providerIDs))
	for _, providerID := range providerIDs {
		definition, found := catalog.Get(providerID)
		if !found {
			continue
		}
		perProvider = append(perProvider, definition.EndpointCapabilities(wires))
	}
	return providers.MergeEndpointCapabilities(perProvider)
}

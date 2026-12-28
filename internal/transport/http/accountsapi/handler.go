// Package accountsapi 提供 Go 账号应用层的版本化 HTTP 入站适配器。
//
// 该包只负责鉴权、路由、DTO、HTTP 错误和应用用例调用，不打开数据库、不处理 OAuth、
// 不读取凭据内容，也不依赖 Node Server 或 WebUI。
package accountsapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	usageapp "github.com/madou1217/ai_home/application/accountusage"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/accounts/gemini"
	usagecore "github.com/madou1217/ai_home/core/accountusage"
	accountcontract "github.com/madou1217/ai_home/internal/contracts/accountmanagement"
)

const (
	// CollectionPath 是账号管理 v1 集合资源的规范路径。
	CollectionPath = accountcontract.AccountsPath
	// AliasesPath 是 Provider 数字别名只读解析资源的规范集合前缀。
	AliasesPath = accountcontract.AccountAliasesPath
	// NativeImportPath 是 Codex、Claude 官方 artifact 导入资源的规范路径。
	NativeImportPath = accountcontract.NativeImportsPath
	// Sub2APIImportPath 是单账号 sub2api 迁移文档导入资源的规范路径。
	// DefaultsPath 是 Provider 默认启动账号资源的规范集合前缀。
	DefaultsPath = accountcontract.ProviderDefaultsPath
	// SelectionPath 是启动账号解析命令的规范路径。
	SelectionPath  = "/v1/management/account-selections/resolve"
	apiMaxPageSize = accountapp.MaxOverviewLimit - 1
)

// ErrInvalidDependencies 表示 Handler 缺少应用服务、凭据工厂或鉴权策略。
var ErrInvalidDependencies = errors.New("账号 HTTP Handler 依赖无效")

// Management 是 HTTP 查询和启停命令依赖的最小应用端口。
type Management interface {
	ListAccountOverviews(
		ctx context.Context,
		query accountapp.OverviewQuery,
	) ([]accountapp.AccountOverview, error)
	GetAccountOverview(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (accountapp.AccountOverview, error)
	GetAccountOverviewByCLIAccountID(
		ctx context.Context,
		providerID string,
		cliAccountID accountcore.CLIAccountID,
	) (accountapp.AccountOverview, error)
	SetAccountEnabled(
		ctx context.Context,
		accountRef accountcore.AccountRef,
		enabled bool,
	) (accountcore.Account, error)
	ReplaceAccountUIState(
		ctx context.Context,
		state accountcore.UIState,
	) error
	ListAccountUIStates(
		ctx context.Context,
	) ([]accountcore.UIState, error)
	ReplaceAccountBlock(
		ctx context.Context,
		block runtimecore.AccountBlock,
	) error
	DeleteAccountBlock(
		ctx context.Context,
		accountRef accountcore.AccountRef,
		kind runtimecore.FailureKind,
	) error
	ListAccountBlocks(
		ctx context.Context,
	) ([]runtimecore.AccountBlock, error)
	ReplaceAccountState(
		ctx context.Context,
		state runtimecore.AccountState,
	) error
	DeleteAccountState(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) error
	GetAccountState(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (runtimecore.AccountState, error)
	ListAccountStates(
		ctx context.Context,
	) ([]runtimecore.AccountState, error)
}

// ModelManagement 是账号模型子资源依赖的最小查询和命令端口。
type ModelManagement interface {
	ListAccountModels(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) ([]accountapp.AccountModel, error)
	SetManualModelPolicy(
		ctx context.Context,
		accountRef accountcore.AccountRef,
		modelID string,
		policy accountapp.ModelManualPolicy,
	) ([]accountapp.AccountModel, error)
	RefreshAccountModels(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) ([]accountapp.AccountModel, error)
}

// UsageManagement 是账号额度子资源依赖的离线读取和显式刷新端口。
type UsageManagement interface {
	GetUsage(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (usageapp.ReadResult, error)
	RefreshUsage(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (usageapp.ReadResult, error)
	ReplaceUsage(
		ctx context.Context,
		snapshot usagecore.Snapshot,
	) error
	ReplaceCollectedUsage(
		ctx context.Context,
		snapshot usagecore.Snapshot,
	) error
	ReplaceDocument(
		ctx context.Context,
		document usagecore.Document,
	) error
	ListDocuments(
		ctx context.Context,
		query usageapp.DocumentQuery,
	) ([]usagecore.Document, error)
	ReplaceDocumentQuotaState(
		ctx context.Context,
		state usageapp.DocumentQuotaState,
	) error
}

// AccountDeletion 是账号成员资源依赖的独立删除用例端口。
type AccountDeletion interface {
	DeleteAccount(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) error
}

// ProviderDefaultManagement 是默认启动账号资源依赖的独立应用端口。
type ProviderDefaultManagement interface {
	Get(
		ctx context.Context,
		providerID string,
	) (accountcore.ProviderDefault, error)
	Set(
		ctx context.Context,
		providerID string,
		accountRef accountcore.AccountRef,
	) (accountcore.ProviderDefault, error)
	Clear(ctx context.Context, providerID string) error
}

// LaunchAccountSelection 是 Provider CLI 启动账号解析依赖的应用端口。
type LaunchAccountSelection interface {
	Resolve(
		ctx context.Context,
		request accountapp.LaunchSelectionRequest,
	) (accountapp.LaunchSelection, error)
}

// StaticCredentialRotation 是静态凭据子资源依赖的原地轮换用例端口。
type StaticCredentialRotation interface {
	Rotate(
		ctx context.Context,
		accountRef accountcore.AccountRef,
		replacement accountapp.Credential,
	) (accountcore.Account, error)
	Edit(
		ctx context.Context,
		accountRef accountcore.AccountRef,
		edit accountapp.StaticCredentialEdit,
	) (accountcore.Account, error)
}

// AccountExporter 是账号成员导出资源依赖的单账号 JSON 输出端口。
type AccountExporter interface {
	// ExportAccount 返回一个账号在目标外部合同中的完整文档。
	ExportAccount(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) ([]byte, error)
}

// Registrar 是 HTTP 静态账号创建入口依赖的最小注册端口。
type Registrar interface {
	Register(
		ctx context.Context,
		credential accountapp.Credential,
		profile accountapp.PublicProfile,
	) (accountcore.Account, error)
}

// Importer 是外部账号文档进入统一新建、幂等或重登语义的最小应用端口。
type Importer interface {
	Import(
		ctx context.Context,
		credential accountapp.Credential,
		profile accountapp.PublicProfile,
	) (accountapp.AccountImportResult, error)
}

// NativeAccountDecoder 是 HTTP 导入入口依赖的 Provider 官方 artifact 反腐端口。
type NativeAccountDecoder interface {
	Supports(providerID string) bool
	Decode(
		providerID string,
		artifactsJSON []byte,
	) (accountapp.Credential, accountapp.PublicProfile, error)
}

// CredentialSnapshotReader 是导出入口按 AccountRef 读取当前凭据的最小端口。
type CredentialSnapshotReader interface {
	GetCredentialSnapshot(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (accountapp.CredentialSnapshot, error)
}

// Sub2APIAccountDecoder 是标准迁移 JSON 导入依赖的最小反腐端口。
type Sub2APIAccountDecoder interface {
	DecodeAccount(
		documentJSON []byte,
	) (accountapp.Credential, accountapp.PublicProfile, error)
}

// Dependencies 集中声明账号 HTTP 入站适配器的依赖。
type Dependencies struct {
	BackupAccounts      func(context.Context, string, []byte) ([]byte, error)
	Management          Management
	Models              ModelManagement
	Usage               UsageManagement
	QuotaStats          QuotaStatsManagement
	Deletion            AccountDeletion
	Defaults            ProviderDefaultManagement
	Selections          LaunchAccountSelection
	CredentialRotation  StaticCredentialRotation
	Sub2APIExporter     AccountExporter
	Registrar           Registrar
	Importer            Importer
	StaticCredentials   StaticCredentialFactory
	NativeAccounts      NativeAccountDecoder
	Sub2APIAccounts     Sub2APIAccountDecoder
	CredentialSnapshots CredentialSnapshotReader
	// AccountModels 是批量模型关系的只读端口，可为空（未装配时 503，WebUI 回落本地缓存）。
	AccountModels AccountModelReader
	// RuntimeStates 把持久化运行态投影到征召资格索引，可为空（纯管理端点/测试）。
	RuntimeStates RuntimeStateApplier
	// ProbeStates 持久化 Node 推送的额度探针结果；可为空（该端点返回 503）。
	ProbeStates ProbeStateWriter
	// RoutingExclusions 保存 Node 标记的账号级 Go 路由排除；可为空（该端点返回 503）。
	RoutingExclusions RoutingExclusionWriter
	// TokenUsage 是按账号的 token 用量读端口；可为空（该端点返回 503）。
	TokenUsage TokenUsageManagement
	Authorizer Authorizer
}

// RuntimeStateApplier 把持久化的账号运行态投影到征召资格索引。
//
// 账号 enabled 只表示用户意图；auth_invalid / cooldown 等阻塞走这里，路由判定
// 才能是 enabled && 无有效阻塞（见 docs/plans/2026-11-06-account-enable-unification.md）。
type RuntimeStateApplier interface {
	ApplyAccountState(ctx context.Context, state runtimecore.AccountState) error
	ClearAccountState(ctx context.Context, accountRef accountcore.AccountRef) error
}

// Handler 是可挂载到未来 Go Server Composition Root 的账号管理路由。
type Handler struct {
	backupAccounts      func(context.Context, string, []byte) ([]byte, error)
	management          Management
	models              ModelManagement
	usage               UsageManagement
	quotaStats          QuotaStatsManagement
	deletion            AccountDeletion
	defaults            ProviderDefaultManagement
	selections          LaunchAccountSelection
	credentialRotation  StaticCredentialRotation
	registrar           Registrar
	importer            Importer
	staticCredentials   StaticCredentialFactory
	native              NativeAccountDecoder
	probeStates         ProbeStateWriter
	routingExclusions   RoutingExclusionWriter
	credentialSnapshots CredentialSnapshotReader
	accountModels       AccountModelReader
	runtimeStates       RuntimeStateApplier
	tokenUsage          TokenUsageManagement
	authorizer          Authorizer
}

// NewHandler 创建依赖完整且默认失败关闭的账号 HTTP Handler。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Management == nil ||
		dependencies.Models == nil ||
		dependencies.Usage == nil ||
		dependencies.QuotaStats == nil ||
		dependencies.Deletion == nil ||
		dependencies.Defaults == nil ||
		dependencies.Selections == nil ||
		dependencies.CredentialRotation == nil ||
		dependencies.Registrar == nil ||
		dependencies.Importer == nil ||
		dependencies.StaticCredentials == nil ||
		dependencies.NativeAccounts == nil ||
		dependencies.CredentialSnapshots == nil ||
		dependencies.Authorizer == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		backupAccounts:      dependencies.BackupAccounts,
		management:          dependencies.Management,
		models:              dependencies.Models,
		usage:               dependencies.Usage,
		quotaStats:          dependencies.QuotaStats,
		deletion:            dependencies.Deletion,
		defaults:            dependencies.Defaults,
		selections:          dependencies.Selections,
		credentialRotation:  dependencies.CredentialRotation,
		registrar:           dependencies.Registrar,
		importer:            dependencies.Importer,
		staticCredentials:   dependencies.StaticCredentials,
		native:              dependencies.NativeAccounts,
		probeStates:         dependencies.ProbeStates,
		routingExclusions:   dependencies.RoutingExclusions,
		credentialSnapshots: dependencies.CredentialSnapshots,
		accountModels:       dependencies.AccountModels,
		runtimeStates:       dependencies.RuntimeStates,
		tokenUsage:          dependencies.TokenUsage,
		authorizer:          dependencies.Authorizer,
	}, nil
}

// ServeHTTP 先完成管理鉴权，再按集合或成员资源分发请求。
// exporterFor 按注册表取导出策略：未注册（或依赖缺失）返回 nil，
// 由 handleAccountExport 统一按不可用处理（fail-closed）。
func (handler *Handler) exporterFor(format exportFormat) AccountExporter {
	if format.Resolve == nil {
		return nil
	}
	return format.Resolve(handler)
}

func (handler *Handler) ServeHTTP(
	response http.ResponseWriter,
	request *http.Request,
) {
	if handler == nil ||
		handler.authorizer == nil ||
		!handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeAPIError(
			response,
			http.StatusUnauthorized,
			"unauthorized",
			"需要有效的 Management Key",
		)
		return
	}
	switch {
	case strings.HasPrefix(request.URL.Path, CollectionPath+"/backup/"):
		handler.handleBackupAccounts(response, request)
	case request.URL.Path == NativeImportPath+"/aih-accounts":
		handler.handleAihAccountsImport(response, request)
	case request.URL.Path == NativeImportPath:
		handler.handleNativeImport(response, request)
	case request.URL.Path == CollectionPath:
		handler.handleCollection(response, request)
	case strings.HasPrefix(request.URL.Path, AliasesPath+"/"):
		handler.handleAccountAlias(response, request)
	case request.URL.Path == SelectionPath:
		handler.handleLaunchSelection(response, request)
	case strings.HasPrefix(request.URL.Path, DefaultsPath+"/"):
		handler.handleProviderDefault(response, request)
	case request.URL.Path == AccountModelsCollectionPath:
		handler.handleAccountModelsCollection(response, request)
	case request.URL.Path == AccountUsageCollectionPath:
		handler.handleAccountUsageCollection(response, request)
	case request.URL.Path == AccountUsageDocumentCollectionPath:
		handler.handleAccountUsageDocuments(response, request)
	case request.URL.Path == AccountQuotaStateCollectionPath:
		handler.handleAccountQuotaStates(response, request)
	case request.URL.Path == AccountUIStateCollectionPath:
		handler.handleAccountUIStates(response, request)
	case request.URL.Path == AccountRuntimeBlockCollectionPath:
		handler.handleAccountRuntimeBlocks(response, request)
	case request.URL.Path == AccountRuntimeStateCollectionPath:
		handler.handleAccountRuntimeStates(response, request)
	case request.URL.Path == CollectionPath+"/export",
		request.URL.Path == CollectionPath+"/export/aih-accounts":
		handler.handleAccountsExport(response, request)
	case strings.HasPrefix(request.URL.Path, CollectionPath+"/"):
		handler.handleMember(response, request)
	default:
		writeAPIError(
			response,
			http.StatusNotFound,
			"route_not_found",
			"请求的账号资源不存在",
		)
	}
}

// handleCollection 分发账号列表和创建操作。
func (handler *Handler) handleCollection(
	response http.ResponseWriter,
	request *http.Request,
) {
	switch request.Method {
	case http.MethodGet:
		handler.listAccounts(response, request)
	case http.MethodPost:
		handler.createAccount(response, request)
	default:
		response.Header().Set("Allow", http.MethodGet+", "+http.MethodPost)
		writeMethodNotAllowed(response)
	}
}

// handleMember 校验 AccountRef 后分发详情和局部更新操作。
func (handler *Handler) handleMember(
	response http.ResponseWriter,
	request *http.Request,
) {
	resource, err := parseMemberResource(request.URL.Path)
	if err != nil {
		if errors.Is(err, accountapp.ErrUnsupportedAccountExport) {
			writeApplicationError(response, err)
			return
		}
		writeAPIError(
			response,
			http.StatusBadRequest,
			"invalid_account_ref",
			"账号引用格式无效",
		)
		return
	}
	accountRef := resource.accountRef
	switch resource.kind {
	case memberResourceAccount:
		handler.handleAccountMember(response, request, accountRef)
	case memberResourceCredential:
		handler.handleAccountCredential(response, request, accountRef)
	case memberResourceCredentialEdit:
		handler.handleAccountCredentialEdit(response, request, accountRef)
	case memberResourceModels:
		handler.handleAccountModels(response, request, accountRef)
	case memberResourceModelRefresh:
		handler.handleAccountModelRefresh(response, request, accountRef)
	case memberResourceUsage:
		handler.handleAccountUsage(response, request, accountRef)
	case memberResourceQuotaStats:
		handler.handleAccountQuotaStats(response, request, accountRef)
	case memberResourceUsageDocument:
		handler.handleAccountUsageDocument(response, request, accountRef)
	case memberResourceUIState:
		handler.handleAccountUIState(response, request, accountRef)
	case memberResourceRuntimeBlock:
		handler.handleAccountRuntimeBlock(response, request, accountRef)
	case memberResourceProbe:
		handler.handleAccountProbe(response, request, resource.accountRef)
	case memberResourceRouting:
		handler.handleAccountRouting(response, request, accountRef)
	case memberResourceRuntimeState:
		handler.handleAccountRuntimeState(response, request, accountRef)
	case memberResourceUsageRefresh:
		handler.handleAccountUsageRefresh(response, request, accountRef)
	case memberResourceTokenUsage:
		handler.handleAccountTokenUsage(response, request, accountRef)
	case memberResourceExport:
		// 导出格式由注册表决定（export_formats.go）：这里只按解析出的格式取策略，
		// 不再为每种格式写一条 case。
		exporter := handler.exporterFor(resource.exportFormat)
		handler.handleAccountExport(
			response,
			request,
			accountRef,
			exporter,
			resource.exportFormat.FileName,
		)
	default:
		writeAPIError(
			response,
			http.StatusNotFound,
			"route_not_found",
			"请求的账号资源不存在",
		)
	}
}

// handleAccountCredential 使用完整 PUT 语义轮换静态凭据并返回同一账号投影。
func (handler *Handler) handleAccountCredential(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if request.Method != http.MethodPut {
		response.Header().Set("Allow", http.MethodPut)
		writeMethodNotAllowed(response)
		return
	}
	if rejectUnexpectedQuery(response, request) {
		return
	}
	var input updateCredentialRequest
	if err := decodeJSONRequest(response, request, &input); err != nil {
		writeRequestDecodeError(response, err)
		return
	}
	current, err := handler.management.GetAccountOverview(
		request.Context(),
		accountRef,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	credential, err := handler.buildStaticCredential(
		current.Account().ProviderID(),
		input.Auth.Kind,
		input.Auth.APIKey,
		input.Auth.AuthToken,
		input.Auth.BaseURL,
		input.Auth.ModelIDs,
		input.Auth.Protocol,
	)
	if err != nil {
		writeStaticCredentialInputError(response, err)
		return
	}
	if _, err := handler.credentialRotation.Rotate(
		request.Context(),
		accountRef,
		credential,
	); err != nil {
		writeApplicationError(response, err)
		return
	}
	updated, err := handler.management.GetAccountOverview(
		request.Context(),
		accountRef,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(
		response,
		http.StatusOK,
		accountResponse{Data: newAccountView(updated)},
	)
}

// handleAccountCredentialEdit 应用 WebUI 形态的编辑（空密钥/未带地址沿用当前值）。
func (handler *Handler) handleAccountCredentialEdit(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if request.Method != http.MethodPut {
		response.Header().Set("Allow", http.MethodPut)
		writeMethodNotAllowed(response)
		return
	}
	if rejectUnexpectedQuery(response, request) {
		return
	}
	var input editCredentialRequest
	if err := decodeJSONRequest(response, request, &input); err != nil {
		writeRequestDecodeError(response, err)
		return
	}
	if _, err := handler.credentialRotation.Edit(
		request.Context(),
		accountRef,
		accountapp.StaticCredentialEdit{
			APIKey:         input.APIKey,
			BaseURL:        input.BaseURL,
			IncludeBaseURL: input.IncludeBaseURL,
			AuthKind:       input.AuthKind,
		},
	); err != nil {
		writeApplicationError(response, err)
		return
	}
	updated, err := handler.management.GetAccountOverview(
		request.Context(),
		accountRef,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(
		response,
		http.StatusOK,
		accountResponse{Data: newAccountView(updated)},
	)
}

// handleAccountExport 返回一个不缓存、不包含本地身份的标准附件。
func (handler *Handler) handleAccountExport(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
	exporter AccountExporter,
	fileName string,
) {
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeMethodNotAllowed(response)
		return
	}
	if rejectUnexpectedQuery(response, request) ||
		rejectUnexpectedBody(response, request) {
		return
	}
	if exporter == nil {
		writeApplicationError(response, accountapp.ErrUnsupportedAccountExport)
		return
	}
	document, err := exporter.ExportAccount(
		request.Context(),
		accountRef,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeExportJSON(response, document, fileName)
}

// handleAccountUsage 只允许离线读取最近一次成功快照。
func (handler *Handler) handleAccountUsage(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if rejectUnexpectedQuery(response, request) {
		return
	}
	switch request.Method {
	case http.MethodGet:
	case http.MethodPut:
		overview, err := handler.management.GetAccountOverview(
			request.Context(),
			accountRef,
		)
		if err != nil {
			writeApplicationError(response, err)
			return
		}
		var input replaceUsageRequest
		if err := decodeJSONRequest(response, request, &input); err != nil {
			writeRequestDecodeError(response, err)
			return
		}
		snapshot, err := buildUsageSnapshot(accountRef, overview.Account().ProviderID(), input)
		if err != nil {
			writeAPIError(response, http.StatusBadRequest, "invalid_usage_snapshot", "额度快照无效")
			return
		}
		if err := handler.replaceUsageSnapshot(
			request.Context(),
			snapshot,
			input.Collected,
		); err != nil {
			writeApplicationError(response, err)
			return
		}
	default:
		response.Header().Set("Allow", http.MethodGet+", "+http.MethodPut)
		writeMethodNotAllowed(response)
		return
	}
	result, err := handler.usage.GetUsage(request.Context(), accountRef)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, newAccountUsageResponse(result))
}

// replaceUsageSnapshot 区分「Go 自己的探针」与「采集方已确认」两条写入语义：
// 前者必须能解析当前凭据并做 CAS，后者已由采集方完成代次门禁。
func (handler *Handler) replaceUsageSnapshot(
	ctx context.Context,
	snapshot usagecore.Snapshot,
	collected bool,
) error {
	if collected {
		return handler.usage.ReplaceCollectedUsage(ctx, snapshot)
	}
	return handler.usage.ReplaceUsage(ctx, snapshot)
}

// buildUsageSnapshot 把 HTTP DTO 转成领域快照；未知枚举/越界数值 fail-closed。
func buildUsageSnapshot(
	accountRef accountcore.AccountRef,
	providerID string,
	input replaceUsageRequest,
) (usagecore.Snapshot, error) {
	capturedAt, err := parseUsageTime(input.CapturedAt)
	if err != nil {
		return usagecore.Snapshot{}, err
	}
	entries := make([]usagecore.EntryInput, 0, len(input.Entries))
	for _, entry := range input.Entries {
		if entry.RemainingBasisPoints < 0 || entry.RemainingBasisPoints > 10000 {
			return usagecore.Snapshot{}, errInvalidQuery
		}
		resetAt := time.Time{}
		if strings.TrimSpace(entry.ResetAt) != "" {
			parsed, parseErr := parseUsageTime(entry.ResetAt)
			if parseErr != nil {
				return usagecore.Snapshot{}, parseErr
			}
			resetAt = parsed
		}
		entries = append(entries, usagecore.EntryInput{
			LimitID:              entry.LimitID,
			LimitName:            entry.LimitName,
			Bucket:               entry.Bucket,
			Kind:                 usagecore.Kind(entry.Kind),
			Scope:                usagecore.Scope(entry.Scope),
			ScopeKey:             entry.ScopeKey,
			HasRemaining:         entry.HasRemaining,
			RemainingBasisPoints: uint16(entry.RemainingBasisPoints),
			WindowSeconds:        entry.WindowSeconds,
			ResetAt:              resetAt,
			Availability:         usagecore.Availability(entry.Availability),
		})
	}
	return usagecore.NewSnapshot(usagecore.SnapshotInput{
		AccountRef: accountRef,
		ProviderID: providerID,
		Source:     input.Source,
		PlanType:   input.PlanType,
		CapturedAt: capturedAt,
		Entries:    entries,
	})
}

func parseUsageTime(value string) (time.Time, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return time.Time{}, errInvalidQuery
	}
	if millis, err := strconv.ParseInt(text, 10, 64); err == nil {
		return time.UnixMilli(millis).UTC(), nil
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}, err
	}
	return parsed.UTC(), nil
}

// handleAccountUsageRefresh 显式请求一次上游刷新并返回已持久化快照。
func (handler *Handler) handleAccountUsageRefresh(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeMethodNotAllowed(response)
		return
	}
	if rejectUnexpectedQuery(response, request) ||
		rejectUnexpectedBody(response, request) {
		return
	}
	result, err := handler.usage.RefreshUsage(request.Context(), accountRef)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, newAccountUsageResponse(result))
}

// handleAccountMember 分发账号基础详情、启停和删除操作。
func (handler *Handler) handleAccountMember(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	switch request.Method {
	case http.MethodGet:
		handler.getAccount(response, request, accountRef)
	case http.MethodPatch:
		handler.updateAccount(response, request, accountRef)
	case http.MethodDelete:
		handler.deleteAccount(response, request, accountRef)
	default:
		response.Header().Set(
			"Allow",
			http.MethodGet+", "+http.MethodPatch+", "+http.MethodDelete,
		)
		writeMethodNotAllowed(response)
	}
}

// handleAccountModels 分发账号模型列表和人工策略维护。
func (handler *Handler) handleAccountModels(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	switch request.Method {
	case http.MethodGet:
		handler.listAccountModels(response, request, accountRef)
	case http.MethodPatch:
		handler.updateAccountModel(response, request, accountRef)
	default:
		response.Header().Set("Allow", http.MethodGet+", "+http.MethodPatch)
		writeMethodNotAllowed(response)
	}
}

// handleAccountModelRefresh 执行显式 Provider 目录刷新。
func (handler *Handler) handleAccountModelRefresh(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeMethodNotAllowed(response)
		return
	}
	handler.refreshAccountModels(response, request, accountRef)
}

// listAccounts 执行有界 keyset 查询并准确计算下一页。
func (handler *Handler) listAccounts(
	response http.ResponseWriter,
	request *http.Request,
) {
	query, visibleLimit, err := parseOverviewQuery(request)
	if err != nil {
		writeInvalidQuery(response)
		return
	}
	overviews, err := handler.management.ListAccountOverviews(
		request.Context(),
		query,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	hasMore := len(overviews) > visibleLimit
	if hasMore {
		overviews = overviews[:visibleLimit]
	}
	nextAfterRef := ""
	if hasMore && len(overviews) > 0 {
		nextAfterRef = overviews[len(overviews)-1].Account().Ref().String()
	}
	views := newAccountViews(overviews)
	// 探针结果单独读一次再贴上去：列表是高频接口，逐账号查询会放大成 N 次。
	if reader, ok := handler.probeStates.(ProbeStateReader); ok && reader != nil {
		if states, err := reader.LoadProbeStates(request.Context()); err == nil {
			views = attachProbeStates(views, states)
		}
	}
	writeJSON(response, http.StatusOK, accountListResponse{
		Data: views,
		Page: pageView{
			Limit:        visibleLimit,
			HasMore:      hasMore,
			NextAfterRef: nextAfterRef,
		},
	})
}

// getAccount 按稳定 AccountRef 返回单个公开管理投影。
func (handler *Handler) getAccount(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if rejectUnexpectedQuery(response, request) {
		return
	}
	overview, err := handler.management.GetAccountOverview(
		request.Context(),
		accountRef,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(
		response,
		http.StatusOK,
		accountResponse{Data: newAccountView(overview)},
	)
}

// staticProfileCredentialBuilder is the optional extension for providers whose
// static API key also carries a native client profile (model ids / protocol).
type staticProfileCredentialBuilder interface {
	BuildStaticWithProfile(providerID, kind, apiKey, authToken, baseURL string, modelIDs []string, protocol string) (accountapp.Credential, error)
}

func (handler *Handler) buildStaticCredential(providerID, kind, apiKey, authToken, baseURL string, modelIDs []string, protocol string) (accountapp.Credential, error) {
	if builder, ok := handler.staticCredentials.(staticProfileCredentialBuilder); ok &&
		(len(modelIDs) > 0 || protocol != "") {
		return builder.BuildStaticWithProfile(providerID, kind, apiKey, authToken, baseURL, modelIDs, protocol)
	}
	return handler.staticCredentials.BuildStatic(providerID, kind, apiKey, authToken, baseURL)
}

// createAccount 接受静态凭据，并返回脱敏账号投影。
func (handler *Handler) createAccount(
	response http.ResponseWriter,
	request *http.Request,
) {
	if rejectUnexpectedQuery(response, request) {
		return
	}
	var input createAccountRequest
	if err := decodeJSONRequest(response, request, &input); err != nil {
		writeRequestDecodeError(response, err)
		return
	}
	var credential accountapp.Credential
	var err error
	if input.Auth.Kind == gemini.AuthKindVertex {
		credential, err = handler.staticCredentials.BuildVertex(
			input.ProviderID,
			input.Auth.ProjectID,
			input.Auth.Location,
			input.Auth.APIKey,
			input.Auth.BaseURL,
			input.Auth.Placeholder,
		)
	} else {
		credential, err = handler.buildStaticCredential(
			input.ProviderID,
			input.Auth.Kind,
			input.Auth.APIKey,
			input.Auth.AuthToken,
			input.Auth.BaseURL,
			input.Auth.ModelIDs,
			input.Auth.Protocol,
		)
	}
	if err != nil {
		writeStaticCredentialInputError(response, err)
		return
	}
	account, err := handler.registrar.Register(
		request.Context(),
		credential,
		nil,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	// Registrar 返回已经提交的账号聚合；直接构造公开投影，避免提交后点查
	// 瞬时失败使客户端误以为账号没有创建并重复提交。
	overview, err := accountapp.NewAccountOverview(accountapp.AccountOverviewInput{
		Account:       account,
		HasCredential: true,
		AuthKind:      input.Auth.Kind,
	})
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(
		response,
		http.StatusCreated,
		accountResponse{Data: newAccountView(overview)},
	)
}

// updateAccount 当前只允许幂等设置 enabled 字段。
func (handler *Handler) updateAccount(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if rejectUnexpectedQuery(response, request) {
		return
	}
	var input updateAccountRequest
	if err := decodeJSONRequest(response, request, &input); err != nil {
		writeRequestDecodeError(response, err)
		return
	}
	if input.Enabled == nil {
		writeAPIError(
			response,
			http.StatusBadRequest,
			"invalid_request",
			"enabled 字段必填",
		)
		return
	}
	if _, err := handler.management.SetAccountEnabled(
		request.Context(),
		accountRef,
		*input.Enabled,
	); err != nil {
		writeApplicationError(response, err)
		return
	}
	overview, err := handler.management.GetAccountOverview(
		request.Context(),
		accountRef,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(
		response,
		http.StatusOK,
		accountResponse{Data: newAccountView(overview)},
	)
}

// deleteAccount 拒绝额外输入并返回无响应体的标准删除结果。
func (handler *Handler) deleteAccount(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if rejectUnexpectedQuery(response, request) ||
		rejectUnexpectedBody(response, request) {
		return
	}
	if err := handler.deletion.DeleteAccount(
		request.Context(),
		accountRef,
	); err != nil {
		writeApplicationError(response, err)
		return
	}
	writeNoContent(response)
}

// listAccountModels 返回自动发现、人工策略和最终有效性快照。
func (handler *Handler) listAccountModels(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if rejectUnexpectedQuery(response, request) {
		return
	}
	models, err := handler.models.ListAccountModels(request.Context(), accountRef)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, accountModelListResponse{
		Data: newAccountModelViews(models),
	})
}

// updateAccountModel 设置一个真实模型的人工覆盖策略并返回完整快照。
func (handler *Handler) updateAccountModel(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if rejectUnexpectedQuery(response, request) {
		return
	}
	var input updateAccountModelRequest
	if err := decodeJSONRequest(response, request, &input); err != nil {
		writeRequestDecodeError(response, err)
		return
	}
	policy, err := accountapp.ParseModelManualPolicy(input.ManualPolicy)
	if err != nil {
		writeAPIError(
			response,
			http.StatusUnprocessableEntity,
			"invalid_model_policy",
			"model_id 或 manual_policy 无效",
		)
		return
	}
	models, err := handler.models.SetManualModelPolicy(
		request.Context(),
		accountRef,
		input.ModelID,
		policy,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, accountModelListResponse{
		Data: newAccountModelViews(models),
	})
}

// refreshAccountModels 同步刷新一次完整上游目录，失败时保留旧快照。
func (handler *Handler) refreshAccountModels(
	response http.ResponseWriter,
	request *http.Request,
	accountRef accountcore.AccountRef,
) {
	if rejectUnexpectedQuery(response, request) ||
		rejectUnexpectedBody(response, request) {
		return
	}
	models, err := handler.models.RefreshAccountModels(
		request.Context(),
		accountRef,
	)
	if err != nil {
		writeApplicationError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, accountModelListResponse{
		Data: newAccountModelViews(models),
	})
}

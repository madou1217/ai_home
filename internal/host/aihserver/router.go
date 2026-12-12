package aihserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/sessionmodelalias"
	"github.com/madou1217/ai_home/internal/transport/http/accountauthapi"
	"github.com/madou1217/ai_home/internal/transport/http/accountoutcomesapi"
	accountrulesapi "github.com/madou1217/ai_home/internal/transport/http/accountrulesapi"
	"github.com/madou1217/ai_home/internal/transport/http/accountruntimeapi"
	"github.com/madou1217/ai_home/internal/transport/http/accountsapi"
	"github.com/madou1217/ai_home/internal/transport/http/accountusageeventsapi"
	"github.com/madou1217/ai_home/internal/transport/http/anthropicmessagesapi"
	"github.com/madou1217/ai_home/internal/transport/http/blobsapi"
	"github.com/madou1217/ai_home/internal/transport/http/clauderelayleaseapi"
	"github.com/madou1217/ai_home/internal/transport/http/clientpropsapi"
	"github.com/madou1217/ai_home/internal/transport/http/codexappserverapi"
	"github.com/madou1217/ai_home/internal/transport/http/codexresponsesws"
	"github.com/madou1217/ai_home/internal/transport/http/geminiapi"
	"github.com/madou1217/ai_home/internal/transport/http/imagesapi"
	"github.com/madou1217/ai_home/internal/transport/http/managementmetricsapi"
	"github.com/madou1217/ai_home/internal/transport/http/managementstatusapi"
	"github.com/madou1217/ai_home/internal/transport/http/modelaliasapi"
	"github.com/madou1217/ai_home/internal/transport/http/modelaliaswebui"
	"github.com/madou1217/ai_home/internal/transport/http/modelcatalogapi"
	"github.com/madou1217/ai_home/internal/transport/http/modelsapi"
	"github.com/madou1217/ai_home/internal/transport/http/openaichatcompletionsapi"
	"github.com/madou1217/ai_home/internal/transport/http/openairesponsesapi"
	"github.com/madou1217/ai_home/internal/transport/http/pluginapi"
	"github.com/madou1217/ai_home/internal/transport/http/plugincontrolapi"
	"github.com/madou1217/ai_home/internal/transport/http/shutdownapi"
	upstreammappingapi "github.com/madou1217/ai_home/internal/transport/http/upstreammappingapi"
	"github.com/madou1217/ai_home/internal/transport/http/usagestatsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiassets"
	"github.com/madou1217/ai_home/internal/transport/http/webuichatapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiplugintrustapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuipublicalias"
	"github.com/madou1217/ai_home/internal/transport/http/webuiterminalapi"
)

// systemStatusResponse 是公开存活和就绪检查的稳定响应。
//
// `/healthz` 只填 OK 与 Service，其余字段靠 omitempty 不出现，与 Node 的
// `{ok:true, service:'aih-server'}` 逐字段一致。
//
// `/readyz` 是 Node 契约的**超集**：Node 的 `ok` / `service` / `ready` / `accounts` /
// `gateway` 五个字段语义完全对齐（含 `gateway` 的 camelCase 键名），Go 额外的目录字段作为
// 追加信息保留——追加对 Node 的消费方无害，而缺字段会让它们静默拿到相反结论。
type systemStatusResponse struct {
	OK      bool   `json:"ok"`
	Service string `json:"service"`
	Ready   *bool  `json:"ready,omitempty"`
	// Accounts 是按 Provider 分组的启用账号数量；与 Node 一样覆盖**全部**受支持 Provider，
	// 没有账号的 Provider 记 0 而不是省略。
	Accounts              map[string]int `json:"accounts,omitempty"`
	Capabilities          []string       `json:"capabilities,omitempty"`
	InferenceCatalogReady bool           `json:"inference_catalog_ready,omitempty"`
	InferenceCatalogStale bool           `json:"inference_catalog_stale,omitempty"`
	ModelCount            int            `json:"model_count,omitempty"`
	RouteCount            int            `json:"route_count,omitempty"`
}

// catalogReadiness 是 Host 探针读取的低敏原子目录状态。
type catalogReadiness struct {
	ready      bool
	stale      bool
	modelCount int
	routeCount int
	// accounts 是按 Provider 分组的启用账号数量，已由 Composition Root 补齐全部 Provider。
	accounts map[string]int
}

// systemErrorResponse 是 Host 级路由错误的稳定响应。
type systemErrorResponse struct {
	Error systemErrorView `json:"error"`
}

// systemErrorView 只暴露安全错误码和固定消息。
type systemErrorView struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// newRouter 挂载系统、账号、推理和 Claude Native Relay 路由。
func newRouter(handlers serverHandlers) http.Handler {
	mux := http.NewServeMux()
	// /ui 与 /ui/ 同时挂：/ui 需要 302 到带斜杠的地址（相对路径基准不同）。
	if handlers.webUI != nil {
		mux.Handle("/ui", handlers.webUI)
		mux.Handle(webuiassets.Prefix, handlers.webUI)
	}
	if handlers.subAggregatorPublic != nil {
		mux.Handle(subaggregatorPublicRoutePrefix, handlers.subAggregatorPublic)
	}
	mux.HandleFunc("/healthz", handleHealth)
	mux.HandleFunc("/readyz", func(
		response http.ResponseWriter,
		request *http.Request,
	) {
		handleReadiness(response, request, handlers.catalogStatus)
	})
	mux.Handle(accountsapi.NativeImportPath, handlers.accounts)
	mux.Handle(accountsapi.NativeImportPath+"/", handlers.accounts)
	mux.Handle(accountsapi.CollectionPath, handlers.accounts)
	mux.Handle(accountsapi.CollectionPath+"/", handlers.accounts)
	mux.Handle(accountsapi.AliasesPath+"/", handlers.accounts)
	mux.Handle(accountsapi.AccountUsageCollectionPath, handlers.accounts)
	mux.Handle(accountsapi.AccountUsageDocumentCollectionPath, handlers.accounts)
	mux.Handle(accountsapi.AccountQuotaStateCollectionPath, handlers.accounts)
	mux.Handle(accountsapi.AccountUIStateCollectionPath, handlers.accounts)
	mux.Handle(accountsapi.AccountRuntimeBlockCollectionPath, handlers.accounts)
	mux.Handle(accountsapi.AccountRuntimeStateCollectionPath, handlers.accounts)
	mux.Handle(accountsapi.SelectionPath, handlers.accounts)
	// 浏览器对拍调试入口：必须显式带 ?source=go，返回 {ok,go:<doc>}。
	mux.Handle("GET /v0/webui/accounts/{provider}/{accountRef}/token-usage", publicTokenUsageHandler(handlers.accounts))
	if handlers.webuiAccounts != nil {
		mux.Handle(webuiaccountsapi.Path, handlers.webuiAccounts)
	}
	if handlers.fabricManagement != nil {
		mux.Handle(fabricManagementPrefix, handlers.fabricManagement)
	}
	// WebUI 管理面：各能力在 webuiroutes.go 声明方法 + 模式，这里统一挂载。
	for _, route := range handlers.webuiRoutes {
		mux.Handle(route.Pattern, route.Handler)
	}
	// 已承接的管理路由同时挂到浏览器前缀：/v0 不再需要 Node 逐个转发。
	mountPublicManagementAliases(mux, handlers.webuiRoutes)
	// 聊天入口：管理前缀 + 浏览器前缀（/v0/webui/chat/*，202 + 独立 SSE）都由 Go 应答。
	mountWebUIChat(mux, handlers.webUIChat)
	// WebUI terminal browser and management paths share one Go session owner.
	// The browser adapter excludes management-only launch/probe capabilities.
	if handlers.webUITerminal != nil {
		mux.Handle(webuiterminalapi.Prefix, handlers.webUITerminal)
		mux.Handle(webuiterminalapi.Prefix+"/", handlers.webUITerminal)
		browserTerminal := webuiterminalapi.BrowserHandler(handlers.webUITerminal)
		mux.Handle(webuiterminalapi.BrowserPrefix, browserTerminal)
		mux.Handle(webuiterminalapi.BrowserPrefix+"/", browserTerminal)
	}
	mux.Handle(accountsapi.DefaultsPath+"/", handlers.accounts)
	if handlers.accountOutcomes != nil {
		mux.Handle(accountoutcomesapi.Path, handlers.accountOutcomes)
	}
	if handlers.accountRuntime != nil {
		mux.Handle(accountruntimeapi.Path, handlers.accountRuntime)
	}
	if handlers.plugins.list != nil {
		mux.Handle(pluginapi.InventoryPath, handlers.plugins.list)
		mux.Handle(pluginapi.BrowserInventoryPath, handlers.plugins.list)
	}
	if handlers.plugins.projection != nil {
		mux.Handle(pluginapi.ProjectionPath, handlers.plugins.projection)
	}
	// 插件安装/卸载：制品生命周期（接受、签名、清单、CAS、文件清理）都在 Go。
	// 启用/停用/doctor/list 仍是 Node / Node 只读清单。
	if handlers.plugins.control != nil {
		mux.Handle(plugincontrolapi.InstallPath, handlers.plugins.control)
		mux.Handle(plugincontrolapi.UploadPath, handlers.plugins.control)
		mux.Handle(plugincontrolapi.UninstallPath, handlers.plugins.control)
		// enable/disable 的候选 CAS 提交：Node 计算候选，Go 是唯一写者。
		mux.Handle(plugincontrolapi.StatePath, handlers.plugins.control)
		// 实例启停入口（P2）：Go 编排 prepare → CAS → activate，Node 只做运行时宿主。
		for _, action := range []string{"enable", "disable"} {
			path := plugincontrolapi.InstancesPath + "/{instanceId}/" + action
			mux.Handle("POST "+path, handlers.plugins.control)
			mux.Handle("GET "+path, handlers.plugins.control)
		}
	}
	// 插件发布者信任根：三条都是管理密钥路径，写操作（trust/untrust）已收敛到 Go。
	if handlers.plugins.trust != nil {
		mux.Handle(webuiplugintrustapi.TrustedPath, handlers.plugins.trust)
		mux.Handle(webuiplugintrustapi.TrustPath, handlers.plugins.trust)
		mux.Handle(webuiplugintrustapi.UntrustPath, handlers.plugins.trust)
	}
	if handlers.accountUsageEvents != nil {
		mux.Handle(accountusageeventsapi.Path, handlers.accountUsageEvents)
	}
	if handlers.usageStats != nil {
		mux.Handle(usagestatsapi.Path, handlers.usageStats)
	}
	if handlers.usageModels != nil {
		mux.Handle(usagestatsapi.ModelsPath, handlers.usageModels)
	}
	if handlers.usageSessions != nil {
		mux.Handle(usagestatsapi.SessionsPath, handlers.usageSessions)
	}
	if handlers.usageAgentRuns != nil {
		mux.Handle(usagestatsapi.AgentRunsPath, handlers.usageAgentRuns)
		mux.Handle("/v0/webui/management/usage/agent-runs", handlers.usageAgentRuns)
	}
	if handlers.usageNativeSessions != nil {
		mux.Handle(usagestatsapi.NativeSessionsPath, handlers.usageNativeSessions)
		mux.Handle("/v0/webui/management/usage/native-sessions", handlers.usageNativeSessions)
	}
	if handlers.usageNativeRuns != nil {
		mux.Handle(usagestatsapi.NativeRunsPath, handlers.usageNativeRuns)
		mux.Handle("/v0/webui/management/usage/native-runs", handlers.usageNativeRuns)
	}
	if handlers.usageRunStorage != nil {
		mux.Handle(usagestatsapi.RunStoragePath, handlers.usageRunStorage)
		mux.Handle("/v0/webui/management/usage/run-storage", handlers.usageRunStorage)
	}
	if handlers.usageRunHistory != nil {
		mux.Handle(usagestatsapi.RunHistoryPath, handlers.usageRunHistory)
		mux.Handle("/v0/webui/management/usage/run-history", handlers.usageRunHistory)
	}
	if handlers.usageImport != nil {
		mux.Handle(usagestatsapi.ImportPath, handlers.usageImport)
	}
	if handlers.usageBuckets != nil {
		mux.Handle(usagestatsapi.BucketsPath, handlers.usageBuckets)
	}
	if handlers.usageQuotaBuckets != nil {
		mux.Handle(usagestatsapi.QuotaBucketsPath, handlers.usageQuotaBuckets)
	}
	mux.Handle(modelsapi.Path, handlers.models)
	// /v1/models/ 同时承载两条能力：单模型查询 GET /v1/models/{id}，
	// 以及 Gemini 的 POST /v1/models/{model}:generateContent[Stream]。dispatcher 先按
	// Gemini 的路径形态判断，避免 `:generateContent` 被单模型回显当成模型 ID 吞掉。
	modelsHandler := http.Handler(modelsDispatcher{
		models: handlers.models,
		gemini: handlers.gemini,
	})
	if handlers.relayGeminiStable != nil {
		if setter, ok := handlers.relayGeminiStable.(interface{ SetFallback(http.Handler) }); ok {
			setter.SetFallback(modelsHandler)
		}
		modelsHandler = handlers.relayGeminiStable
	}
	mux.Handle(modelsapi.PathPrefix, modelsHandler)
	// /v1beta/models 与 /v1beta/models/{model} 是 Gemini Models API 的标准
	// 集合/单模型查询路径；同一前缀下的 POST {model}:generateContent 仍归
	// Gemini 推理 Handler，由 dispatcher 按路径形态分流。
	mux.Handle(modelsapi.BetaPath, handlers.models)
	betaHandler := http.Handler(betaModelsDispatcher{
		models: handlers.models,
		gemini: handlers.gemini,
	})
	if handlers.relayGeminiBeta != nil {
		if setter, ok := handlers.relayGeminiBeta.(interface{ SetFallback(http.Handler) }); ok {
			setter.SetFallback(betaHandler)
		}
		betaHandler = handlers.relayGeminiBeta
	}
	mux.Handle(geminiapi.BetaPathPrefix, betaHandler)
	// /v1/blobs/{id}：取回被剥离出请求的图片字节，与其它 /v1 路由共用客户端密钥闸门。
	//
	// 挂载写成 `Path + "/"` 而不是直接引用 PathPrefix：路由采集器只把 `Ident.Ident + "/"`
	// 这种形态识别为前缀挂载，否则会记成 exact，与 Node 的 prefix 身份对不上。
	mux.Handle(blobsapi.Path+"/", handlers.blobs)
	// /v1/messages/count_tokens：纯本地估算，必须先于 /v1/messages 之外单独挂载，
	// 否则会被 Messages 入口当成推理请求。
	mux.Handle(anthropicmessagesapi.CountTokensPath, handlers.tokenCount)
	// /v1/images/*：图片生成与编辑，与其它 /v1 路由共用客户端密钥闸门。
	mux.Handle(imagesapi.GenerationsPath, handlers.images)
	mux.Handle(imagesapi.EditsPath, handlers.images)
	// 图片能力目录：与生图入口共用鉴权与 Handler，客户端可直接查询可交付格式。
	mux.Handle(imagesapi.ModelsPath, handlers.images)
	mux.Handle(clientpropsapi.Path, handlers.clientProps)
	mux.Handle(accountauthapi.CollectionPath, handlers.accountAuth)
	mux.Handle(accountauthapi.CollectionPath+"/", handlers.accountAuth)
	// 持久化 Job 快照与内存 Job 分开挂载：两条路径生命周期不同（见 accountauthapi.JobsPath）。
	mux.Handle(accountsapi.AccountModelsCollectionPath, handlers.accounts)
	mux.Handle(accountauthapi.JobsPath, handlers.accountAuth)
	mux.Handle(accountauthapi.JobsPath+"/", handlers.accountAuth)
	// 优雅退出端点：嵌入方（Node 宿主）在停机时显式请求，而不是依赖进程信号——
	// Windows 上 SIGTERM 实际是 TerminateProcess，进程内的关闭路径不会执行。
	if handlers.shutdown != nil {
		mux.Handle(shutdownapi.Path, handlers.shutdown)
	}
	// 模型别名投影：Node 在启动与别名变更后推送，Go 只读并编译进路由目录。
	if handlers.modelAliases != nil {
		mux.Handle(modelaliasapi.Path, handlers.modelAliases)
	}
	if handlers.modelAliasesWebUI != nil {
		// 不带尾斜杠的 pattern 只匹配精确路径；子路径（/{id}、/{id}/enabled）必须
		// 另外挂 Path + "/"，否则 DELETE/PUT 会落到兜底的 route_not_found。
		mux.Handle(modelaliaswebui.Path, handlers.modelAliasesWebUI)
		mux.Handle(modelaliaswebui.Path+"/", handlers.modelAliasesWebUI)
		// 浏览器数据面：/v0/webui/model-aliases* → 管理前缀（同一处理器）。
		publicAliases := webuipublicalias.Rewrite("/v0/webui/model-aliases", modelaliaswebui.Path, handlers.modelAliasesWebUI)
		mux.Handle("/v0/webui/model-aliases", publicAliases)
		mux.Handle("/v0/webui/model-aliases/", publicAliases)
	}
	// 账号级规则：路径带 {ref} 通配，必须用「方法 + 模式」注册，才能在
	// /v1/management/accounts/ 的既有前缀路由之前精确命中。
	if handlers.accountRules != nil {
		// 浏览器数据面：账号级上游错误规则只读视图（路径与 Node 旧入口一致）。
		mux.Handle("GET /v0/webui/account-upstream-error-rules", webuipublicalias.Rewrite("/v0/webui/account-upstream-error-rules", accountrulesapi.CollectionPath, handlers.accountRules))
		mux.Handle("GET "+accountrulesapi.CollectionPath, handlers.accountRules)
		mux.Handle("POST "+accountrulesapi.ImportPath, handlers.accountRules)
		mux.Handle("GET "+accountrulesapi.MemberPattern, handlers.accountRules)
		mux.Handle("PUT "+accountrulesapi.MemberPattern, handlers.accountRules)
		mux.Handle("DELETE "+accountrulesapi.MemberPattern, handlers.accountRules)
	}
	// 上游错误映射组：集合与成员是两个 pattern，不带尾斜杠只匹配精确路径。
	if handlers.upstreamMappingGroups != nil {
		mux.Handle(upstreammappingapi.Path, handlers.upstreamMappingGroups)
		mux.Handle(upstreammappingapi.Path+"/", handlers.upstreamMappingGroups)
	}
	if handlers.modelCatalog != nil {
		mux.Handle(modelcatalogapi.Path, handlers.modelCatalog)
	}
	if handlers.managementStatus != nil {
		mux.Handle(managementstatusapi.Path, handlers.managementStatus)
	}
	if handlers.managementMetrics != nil {
		mux.Handle(managementmetricsapi.Path, handlers.managementMetrics)
	}
	mux.Handle(
		clauderelayleaseapi.Path,
		handlers.claudeRelayLeases,
	)
	// 推理入口先过插件 gateway.request 闸门（只对 Node 带代次头的请求生效；WebSocket 升级直通）。
	responsesHandler := http.Handler(responsesDispatcher{
		canonical:  handlers.inference,
		nativeHTTP: handlers.codexResponsesHTTP,
		websocket:  handlers.codexResponsesWS,
		observe:    handlers.observeCodexClient,
	})
	// 跨协议桥只服务 relay-only 模型；POST 之外的请求（含 WebSocket 升级）与
	// 有 Canonical 路由的模型全部交回完整 dispatcher。
	if handlers.relayResponses != nil {
		if setter, ok := handlers.relayResponses.(interface{ SetFallback(http.Handler) }); ok {
			setter.SetFallback(responsesHandler)
		}
		responsesHandler = handlers.relayResponses
	}
	mux.Handle(openairesponsesapi.Path, handlers.plugins.wrap("openai_responses", responsesHandler))
	// chat completions 入口先过家族透传通道：能承载的家族请求（钉选 + 家族账号）由它
	// 直连家族官方端点，其余（非家族模型、钉选到别的 Provider、本通道表达不了的请求）
	// 由它内部交回 Canonical。未装配（含 router 单测）时保持 Canonical 直挂。
	chatCompletions := handlers.familyRelay
	if chatCompletions == nil {
		chatCompletions = handlers.inference
	}
	chatHandler := handlers.plugins.wrap("openai_chat", chatCompletions)
	mux.Handle(openaichatcompletionsapi.Path, chatHandler)
	// 智谱官方 SDK 默认把 base_url 指向 /api/paas/v4；这里只做路径别名，
	// 让标准 SDK 不改配置即可接入，协议与 Provider 路由仍是 OpenAI Chat + 模型目录。
	// 下游 Chat Handler 与家族透传都按规范路径判断合同，因此先把路径重写回
	// /v1/chat/completions，避免兼容入口被当成未注册路径。
	mux.Handle(openaichatcompletionsapi.ZhipuCompatPath, compatPathHandler{
		path:       openaichatcompletionsapi.Path,
		next:       chatHandler,
		stripNulls: true,
	})
	// 火山方舟官方 SDK 默认 base_url 是 /api/v3；方舟的请求/响应是 OpenAI Chat
	// 合同，因此同样只做路径别名，复用同一个处理链。
	mux.Handle(openaichatcompletionsapi.ArkCompatPath, compatPathHandler{
		path:       openaichatcompletionsapi.Path,
		next:       chatHandler,
		stripNulls: true,
	})
	// /v1/messages 统一进入透传入口：能无损透传的走字节转发，其余（跨协议、
	// 非 claude 模型、非官方端点凭据、不满足透传合同）由它自行交回 Canonical。
	//
	// 此前按 Relay Token 分流，等于只有官方 Claude Code 能用无损路径；其它
	// 客户端即使上游就是 claude 账号也被迫走 Canonical 重建——那是丢字段
	// （stop_details / service_tier / inference_geo / cache_creation）与错状态
	// 的来源，且同协议下这些信息本来是 1:1 的。
	messagesHandler := handlers.claudeNativeRelay
	if handlers.relayMessages != nil {
		messagesHandler = handlers.relayMessages
	}
	mux.Handle(anthropicmessagesapi.Path, handlers.plugins.wrap("anthropic_messages", messagesHandler))
	// 未命中任何注册路由时统一 404：Go 是唯一入口，未知路径不再转交给其它宿主。
	// 所有 WebUI / 插件管理 / 推理路由都必须显式注册；缺失即稳定 JSON 404。
	var fallback http.Handler = http.HandlerFunc(handleRouteNotFound)
	if handlers.codexAppServer != nil {
		mux.Handle(codexappserverapi.AppServerProxyPath, handlers.codexAppServer)
		mux.HandleFunc("/", func(response http.ResponseWriter, request *http.Request) {
			if redirectRootToWebUI(response, request, handlers.webUI) {
				return
			}
			if shouldDispatchCodexAppServerUpgrade(request) {
				handlers.codexAppServer.ServeHTTP(response, request)
				return
			}
			fallback.ServeHTTP(response, request)
		})
	} else {
		mux.HandleFunc("/", func(response http.ResponseWriter, request *http.Request) {
			if redirectRootToWebUI(response, request, handlers.webUI) {
				return
			}
			fallback.ServeHTTP(response, request)
		})
	}
	if handlers.metrics != nil {
		handlers.metrics.mux = mux
	}
	base := http.Handler(mux)
	if handlers.clientIdentity != nil {
		base = handlers.clientIdentity(base)
	}
	return withRequestID(withRemoteWebUIProxy(handlers.remoteWebUI, withSessionModelAliasPath(base)))
}

// handleHealth 返回不依赖账号数量的进程存活状态。
func handleHealth(response http.ResponseWriter, request *http.Request) {
	if !requireGet(response, request) {
		return
	}
	writeSystemJSON(response, http.StatusOK, systemStatusResponse{
		OK:      true,
		Service: "aih-server",
	})
}

// handleReadiness 报告「这个进程能不能真的服务请求」，并附带当前装配的稳定能力。
//
// 语义与 Node 的 `/readyz` 对齐，而不是按 Go 自己的目录健康重新定义：
//
//   - **状态码恒为 200**。Node 那边「HTTP 200 但 `ready=false`」是被文档依赖的诊断信号
//     （节点活着、缺的是 provider 账号）。若这里改成
//     503，同一条诊断会被读成「节点挂了」——结论反向。
//   - `ready` = 至少一个 Provider 有启用账号（Node：`accounts.some(count>0)`）。
//     「目录是否就绪」仍然可读，但走 `inference_catalog_ready` 这个追加字段。
//   - `accounts` 是 Node 的契约字段，不能缺：诊断逻辑会从 `accounts` 推导
//     `missing_provider_account:<provider>`。
//
// 账号数来自进程内索引，不是每次请求打 SQLite；这条性质是它能挂在未鉴权端点上的前提。
func handleReadiness(
	response http.ResponseWriter,
	request *http.Request,
	statusReader func() catalogReadiness,
) {
	if !requireGet(response, request) {
		return
	}
	status := catalogReadiness{}
	if statusReader != nil {
		status = statusReader()
	}
	ready := hasEnabledProviderAccount(status.accounts)
	writeSystemJSON(response, http.StatusOK, systemStatusResponse{
		OK:       true,
		Service:  "aih-server",
		Ready:    &ready,
		Accounts: status.accounts,
		Capabilities: []string{
			"account_management_v1",
			"account_usage_v1",
			"account_auth_jobs_v1",
			"local_model_catalog_v1",
			"canonical_inference_v1",
			"codex_responses_websocket_v1",
			"claude_relay_leases_v1",
			"claude_native_relay_v1",
		},
		InferenceCatalogReady: status.ready,
		InferenceCatalogStale: status.stale,
		ModelCount:            status.modelCount,
		RouteCount:            status.routeCount,
	})
}

// hasEnabledProviderAccount 判断是否至少有一个 Provider 有启用账号。
//
// 与 Node 的 `Object.values(accounts).some((count) => count > 0)` 同构。
func hasEnabledProviderAccount(accounts map[string]int) bool {
	for _, count := range accounts {
		if count > 0 {
			return true
		}
	}
	return false
}

// modelsDispatcher 让 /v1/models/ 子树按路径形态分流。
//
// 顺序很重要：Gemini 的 `:generateContent` 后缀必须先判定。单模型查询会把
// `/v1/models/gemini-3.0-pro:generateContent` 当成一个合法模型 ID 并回显 200，
// 一旦先走它，Gemini 入口就永远不可达且没有任何报错。
type modelsDispatcher struct {
	models http.Handler
	gemini http.Handler
}

func (dispatcher modelsDispatcher) ServeHTTP(
	response http.ResponseWriter,
	request *http.Request,
) {
	if _, isGemini := geminiapi.ParseTarget(request.URL.Path); isGemini {
		if dispatcher.gemini == nil {
			handleRouteNotFound(response, request)
			return
		}
		dispatcher.gemini.ServeHTTP(response, request)
		return
	}
	if dispatcher.models == nil {
		handleRouteNotFound(response, request)
		return
	}
	dispatcher.models.ServeHTTP(response, request)
}

// compatPathHandler 把兼容入口的路径重写成规范路径，再交给同一个处理器。
// 只改 URL 副本，不修改调用方请求对象；鉴权与统计仍能看到原始路径。
type compatPathHandler struct {
	path string
	next http.Handler
	// stripNulls 让官方 SDK 显式发送的顶层 null 可选字段按“未提供”处理。
	// 火山方舟 SDK 会把未设置的 function_call / stream_options / thinking 等
	// 全部序列化为 null；严格解码器会把这些键当成未知字段拒绝。
	stripNulls bool
}

func (handler compatPathHandler) ServeHTTP(
	response http.ResponseWriter,
	request *http.Request,
) {
	if handler.next == nil || handler.path == "" {
		handleRouteNotFound(response, request)
		return
	}
	cloned := request.Clone(request.Context())
	if handler.stripNulls {
		cloned = stripNullTopLevelFields(cloned)
	}
	urlCopy := *cloned.URL
	urlCopy.Path = handler.path
	urlCopy.RawPath = ""
	cloned.URL = &urlCopy
	handler.next.ServeHTTP(response, cloned)
}

// stripNullTopLevelFields 删除 JSON 对象中值为 null 的顶层键。
//
// 标准 SDK 常把未设置的可选参数显式序列化为 null（火山方舟 SDK 最典型）。
// 对严格解码器来说，这些键与“字段不存在”语义相同，但 DisallowUnknownFields
// 会先因未知键失败。兼容入口在这里做一次无损归一，不改变非 null 值。
func stripNullTopLevelFields(request *http.Request) *http.Request {
	if request == nil || request.Body == nil || request.ContentLength <= 0 {
		return request
	}
	const maxCompatBodyBytes = 32 << 20
	if request.ContentLength > maxCompatBodyBytes {
		return request
	}
	body, err := io.ReadAll(request.Body)
	if err != nil {
		request.Body = io.NopCloser(bytes.NewReader(body))
		return request
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil {
		request.Body = io.NopCloser(bytes.NewReader(body))
		return request
	}
	changed := false
	for key, value := range object {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			delete(object, key)
			changed = true
		}
	}
	if !changed {
		request.Body = io.NopCloser(bytes.NewReader(body))
		return request
	}
	normalized, err := json.Marshal(object)
	if err != nil {
		request.Body = io.NopCloser(bytes.NewReader(body))
		return request
	}
	request.Body = io.NopCloser(bytes.NewReader(normalized))
	request.ContentLength = int64(len(normalized))
	request.Header.Set("Content-Length", strconv.Itoa(len(normalized)))
	return request
}

// betaModelsDispatcher 让 /v1beta/models/ 子树按路径形态分流：
// Gemini 的 :generateContent / :streamGenerateContent 走推理 Handler，
// 其余 GET/HEAD 走标准 Models API Handler。
type betaModelsDispatcher struct {
	models http.Handler
	gemini http.Handler
}

func (dispatcher betaModelsDispatcher) ServeHTTP(
	response http.ResponseWriter,
	request *http.Request,
) {
	if _, isGemini := geminiapi.ParseTarget(request.URL.Path); isGemini {
		if dispatcher.gemini == nil {
			handleRouteNotFound(response, request)
			return
		}
		dispatcher.gemini.ServeHTTP(response, request)
		return
	}
	if dispatcher.models == nil {
		handleRouteNotFound(response, request)
		return
	}
	dispatcher.models.ServeHTTP(response, request)
}

// responsesDispatcher 让同一个标准路径按 HTTP 或 WebSocket 传输分流。
type responsesDispatcher struct {
	canonical  http.Handler
	nativeHTTP http.Handler
	websocket  http.Handler
	// observe 从已鉴权的真实 Codex 客户端学习客户端版本；可为空。
	observe func(*http.Request)
}

func (dispatcher responsesDispatcher) ServeHTTP(
	response http.ResponseWriter,
	request *http.Request,
) {
	if dispatcher.observe != nil {
		dispatcher.observe(request)
	}
	if codexresponsesws.IsUpgradeRequest(request) {
		if dispatcher.websocket == nil {
			handleRouteNotFound(response, request)
			return
		}
		dispatcher.websocket.ServeHTTP(response, request)
		return
	}
	if dispatcher.nativeHTTP != nil {
		dispatcher.nativeHTTP.ServeHTTP(response, request)
		return
	}
	if dispatcher.canonical == nil {
		handleRouteNotFound(response, request)
		return
	}
	dispatcher.canonical.ServeHTTP(response, request)
}

const (
	managementWebUIPrefix = "/v1/management/webui"
	publicWebUIPrefix     = "/v0/webui"
)

// mountPublicManagementAliases 给 webuiRoutes 里每条管理路由补一条同构的
// /v0/webui 路由（前缀重写，不复制处理器）。已手工挂载的公开路径先登记，避免重复注册。
// 内部窄入口（/internal/）保持只走管理面，不扩到浏览器前缀。
//
// 这是公开别名的唯一生成点：路由构建器只声明 /v1/management/webui 路径，
// 不要再手写同构的 /v0/webui 别名（会形成两份路由表并随管理路径漂移）。
// 仅三类例外允许在构建器里显式声明公开路由：
//   - 路径重命名（/v0/webui/fs/* → workspace/fs/*）；
//   - 旧 Node 路径名兼容（如 upstream-error-mapping-groups）；
//   - 公开面需要不同处理器或额外参数改写（如 public live alias、withGoRef）。
func mountPublicManagementAliases(mux *http.ServeMux, routes []webuiRoute) {
	if mux == nil {
		return
	}
	reserved := map[string]struct{}{
		publicWebUIPrefix + "/chat/sessions":                                         {},
		publicWebUIPrefix + "/chat/sessions/":                                        {},
		"GET " + publicWebUIPrefix + "/accounts/{provider}/{accountRef}/token-usage": {},
	}
	for _, route := range routes {
		reserved[route.Pattern] = struct{}{}
	}
	for _, route := range routes {
		if route.SkipPublicAlias {
			continue
		}
		alias, ok := publicAliasPattern(route.Pattern)
		if !ok {
			continue
		}
		if _, exists := reserved[alias]; exists {
			continue
		}
		reserved[alias] = struct{}{}
		mux.Handle(alias, webuipublicalias.Rewrite(publicWebUIPrefix, managementWebUIPrefix, route.Handler))
	}
}

// publicAliasPattern 把 "METHOD /v1/management/webui/..." 转成 "METHOD /v0/webui/..."。
func publicAliasPattern(pattern string) (string, bool) {
	method := ""
	path := strings.TrimSpace(pattern)
	if space := strings.IndexByte(path, ' '); space >= 0 {
		method = strings.TrimSpace(path[:space])
		path = strings.TrimSpace(path[space+1:])
	}
	if !strings.HasPrefix(path, managementWebUIPrefix) {
		return "", false
	}
	if strings.Contains(path, "/internal/") {
		return "", false
	}
	alias := publicWebUIPrefix + strings.TrimPrefix(path, managementWebUIPrefix)
	if method != "" {
		return method + " " + alias, true
	}
	return alias, true
}

// mountWebUIChat 只在装配方提供了 Handler 时挂载内部聊天入口。
//
// nil 表示本进程没有聊天能力（例如只跑账号管理的嵌入形态）；此时保持 404，
// 而不是挂一个空 Handler 让调用方收到 500。
func mountWebUIChat(mux *http.ServeMux, handler http.Handler) {
	if handler == nil {
		return
	}
	mux.Handle(webuichatapi.ManagementCollectionPath, handler)
	// 浏览器数据面：聊天会话集合与子路径（含 202 + 独立 SSE 流）由 Go 直接应答。
	publicChat := webuipublicalias.Rewrite("/v0/webui/chat/sessions", webuichatapi.ManagementCollectionPath, handler)
	mux.Handle("/v0/webui/chat/sessions", publicChat)
	mux.Handle("/v0/webui/chat/sessions/", publicChat)
}

// redirectRootToWebUI 让浏览器直接打开域名时进入 WebUI。
// 只有托管了 WebUI 构件且是 GET/HEAD 的根路径才重定向；其余路径与 404 语义不变。
func redirectRootToWebUI(response http.ResponseWriter, request *http.Request, webUI http.Handler) bool {
	if webUI == nil || request == nil || request.URL == nil || request.URL.Path != "/" {
		return false
	}
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		return false
	}
	http.Redirect(response, request, "/ui/", http.StatusFound)
	return true
}

// handleRouteNotFound 返回 JSON 404，避免标准库默认纯文本泄漏合同差异。
func handleRouteNotFound(response http.ResponseWriter, _ *http.Request) {
	writeSystemJSON(response, http.StatusNotFound, systemErrorResponse{
		Error: systemErrorView{
			Code:    "route_not_found",
			Message: "请求的资源不存在",
		},
	})
}

// requireGet 让系统探针只接受安全的 GET 和 HEAD。
func requireGet(response http.ResponseWriter, request *http.Request) bool {
	if request.Method == http.MethodGet || request.Method == http.MethodHead {
		return true
	}
	response.Header().Set("Allow", http.MethodGet+", "+http.MethodHead)
	writeSystemJSON(response, http.StatusMethodNotAllowed, systemErrorResponse{
		Error: systemErrorView{
			Code:    "method_not_allowed",
			Message: "HTTP 方法不受支持",
		},
	})
	return false
}

// writeSystemJSON 写入禁止缓存的 Host 级 JSON 响应。
func writeSystemJSON(
	response http.ResponseWriter,
	status int,
	payload any,
) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

// withSessionModelAliasPath 在路由匹配前剥离 /-/ma/<token> 前缀，并把规则写入
// 标准请求头，后续 Canonical 入口与直接透传使用同一份语义。
func withSessionModelAliasPath(next http.Handler) http.Handler {
	if next == nil {
		return http.HandlerFunc(handleRouteNotFound)
	}
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		rule, stripped, ok := sessionmodelalias.SplitPath(request.URL.Path)
		if !ok {
			next.ServeHTTP(response, request)
			return
		}
		cloned := request.Clone(request.Context())
		urlCopy := *request.URL
		urlCopy.Path = stripped
		urlCopy.RawPath = ""
		cloned.URL = &urlCopy
		cloned.Header.Set(sessionmodelalias.HeaderName, rule.String())
		next.ServeHTTP(response, cloned)
	})
}

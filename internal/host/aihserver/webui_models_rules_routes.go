package aihserver

import (
	"fmt"

	upstreammappingapp "github.com/madou1217/ai_home/application/upstreammapping"
	"github.com/madou1217/ai_home/internal/adapters/accountrefmap"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/modelcatalogjobhistory"
	"github.com/madou1217/ai_home/internal/adapters/modelcatalogsettings"
	"github.com/madou1217/ai_home/internal/runtime/pricingresolver"
	"github.com/madou1217/ai_home/internal/transport/http/upstreammappingapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuimodelsyncapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuipublicalias"
)

// buildWebUIModelsRulesRoutes 装配 WebUI 模型目录管理与上游错误映射组路由。
//
// 模型别名写入口（/v1/management/webui/model-aliases 及 /{id}/toggle 等子路径）已由
// composition/router 挂载 handlers.modelAliasesWebUI（prefix "/" 匹配），此处不重复注册以免
// http.ServeMux 模式冲突。
// 规范模型目录接口使用 /models 前缀（/v0/webui/models* 公开路径由 router 从管理路径自动派生）；
// 旧的 /openai-models* 公开与管理路径仍保留为兼容别名，但不再是前端调用目标。
// webuiopenaimodelsapi（GET /openai-models）与 webuiopenaimodelswriteapi
// （POST /openai-models/refresh、/delete）仍保留在 webuiroutes.go 中以维持管理面既有契约。
func buildWebUIModelsRulesRoutes(dependencies webuiRouteDependencies) ([]webuiRoute, error) {
	if dependencies.Authorizer == nil || dependencies.Store == nil {
		return nil, nil
	}

	upstreamMappingService, err := upstreammappingapp.NewService(
		sqliteaccount.NewUpstreamErrorMappingRepository(dependencies.Store),
		providerIDs(dependencies.Catalog),
	)
	if err != nil {
		return nil, fmt.Errorf("创建 WebUI 上游错误映射组服务失败: %w", err)
	}
	upstreamMappingsHandler, err := upstreammappingapi.NewHandler(upstreammappingapi.Dependencies{
		Authorizer: dependencies.Authorizer,
		Service:    upstreamMappingService,
		BasePath:   upstreammappingapi.WebUIPath,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 WebUI 上游错误映射组接口失败: %w", err)
	}

	pricingResolver, _ := pricingresolver.Default()
	var settingsStore modelcatalogsettings.Store
	var historyStore *modelcatalogjobhistory.Store
	if dbPath, pathErr := appstate.DatabasePath(dependencies.AIHomeDir); pathErr == nil {
		settingsStore = modelcatalogsettings.Store{DatabasePath: dbPath}
		historyStore = modelcatalogjobhistory.NewStore(dbPath)
	}
	modelsSyncHandler, err := webuimodelsyncapi.NewHandler(webuimodelsyncapi.Dependencies{
		Authorizer:     dependencies.Authorizer,
		Store:          dependencies.Store,
		PricingConfig:  dependencies.Store,
		Resolver:       pricingResolver,
		Settings:       settingsStore,
		History:        historyStore,
		RefMapper:      accountrefmap.Dir{AIHomeDir: dependencies.AIHomeDir},
		Catalog:        dependencies.Catalog,
		Modalities:     dependencies.ModelModalities,
		AliasExpander:  dependencies.ModelAliasExpander,
		AccountRows:    dependencies.AccountRows,
		ModelRefresher: dependencies.ModelRefresher,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 WebUI 模型管理同步接口失败: %w", err)
	}

	return []webuiRoute{
		{Pattern: "GET " + upstreammappingapi.WebUIPath, Handler: upstreamMappingsHandler},
		{Pattern: "POST " + upstreammappingapi.WebUIPath, Handler: upstreamMappingsHandler},
		{Pattern: "GET " + upstreammappingapi.WebUIPath + "/{id}", Handler: upstreamMappingsHandler},
		{Pattern: "PUT " + upstreammappingapi.WebUIPath + "/{id}", Handler: upstreamMappingsHandler},
		{Pattern: "DELETE " + upstreammappingapi.WebUIPath + "/{id}", Handler: upstreamMappingsHandler},
		{Pattern: "POST " + upstreammappingapi.WebUIPath + "/{id}/toggle", Handler: upstreamMappingsHandler},
		// 浏览器数据面：/v0/webui/upstream-error-mappings* → 管理前缀（同一处理器）。
		// 管理路径的 /v0 同构别名由 router 统一生成；这里只保留旧 Node 路径名兼容。
		// 兼容 Node 时代的路径名（前端仍在用 -mapping-groups）：同构重写到 Go 的集合路径。
		{Pattern: "GET /v0/webui/upstream-error-mapping-groups", Handler: webuipublicalias.Rewrite("/v0/webui/upstream-error-mapping-groups", upstreammappingapi.WebUIPath, upstreamMappingsHandler)},
		{Pattern: "POST /v0/webui/upstream-error-mapping-groups", Handler: webuipublicalias.Rewrite("/v0/webui/upstream-error-mapping-groups", upstreammappingapi.WebUIPath, upstreamMappingsHandler)},
		{Pattern: "GET /v0/webui/upstream-error-mapping-groups/{id}", Handler: webuipublicalias.Rewrite("/v0/webui/upstream-error-mapping-groups", upstreammappingapi.WebUIPath, upstreamMappingsHandler)},
		{Pattern: "PUT /v0/webui/upstream-error-mapping-groups/{id}", Handler: webuipublicalias.Rewrite("/v0/webui/upstream-error-mapping-groups", upstreammappingapi.WebUIPath, upstreamMappingsHandler)},
		{Pattern: "DELETE /v0/webui/upstream-error-mapping-groups/{id}", Handler: webuipublicalias.Rewrite("/v0/webui/upstream-error-mapping-groups", upstreammappingapi.WebUIPath, upstreamMappingsHandler)},
		{Pattern: "POST /v0/webui/upstream-error-mapping-groups/{id}/toggle", Handler: webuipublicalias.Rewrite("/v0/webui/upstream-error-mapping-groups", upstreammappingapi.WebUIPath, upstreamMappingsHandler)},
		// 规范模型目录接口：公开 /v0/webui/models* 由 router 自动派生。
		{Pattern: "GET " + webuimodelsyncapi.CatalogPath, Handler: modelsSyncHandler},
		{Pattern: "GET " + webuimodelsyncapi.PricingConfigPath, Handler: modelsSyncHandler},
		{Pattern: "PUT " + webuimodelsyncapi.PricingConfigPath, Handler: modelsSyncHandler},
		{Pattern: "POST " + webuimodelsyncapi.BasePath, Handler: modelsSyncHandler},
		{Pattern: "PATCH " + webuimodelsyncapi.BasePath, Handler: modelsSyncHandler},
		{Pattern: "POST " + webuimodelsyncapi.CatalogDeletePath, Handler: modelsSyncHandler},
		{Pattern: "POST " + webuimodelsyncapi.CatalogRefreshPath, Handler: modelsSyncHandler},
		{Pattern: "GET " + webuimodelsyncapi.WatchPath, Handler: modelsSyncHandler},
		// 旧 /openai-models 公开路径兼容（只改路径，查询串、方法与请求体原样保留）。
		{Pattern: "GET /v0/webui/openai-models", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.CatalogPath, modelsSyncHandler)},
		{Pattern: "GET /v0/webui/openai-models/pricing-config", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.PricingConfigPath, modelsSyncHandler)},
		{Pattern: "PUT /v0/webui/openai-models/pricing-config", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.PricingConfigPath, modelsSyncHandler)},
		{Pattern: "POST /v0/webui/openai-models", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.BasePath, modelsSyncHandler)},
		{Pattern: "PATCH /v0/webui/openai-models", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.BasePath, modelsSyncHandler)},
		{Pattern: "POST /v0/webui/openai-models/refresh", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.CatalogRefreshPath, modelsSyncHandler)},
		{Pattern: "POST /v0/webui/openai-models/delete", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.CatalogDeletePath, modelsSyncHandler)},
		{Pattern: "GET /v0/webui/openai-models/watch", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.WatchPath, modelsSyncHandler)},
		// 旧管理面模型目录路径兼容（不派生新的公开别名）。
		{Pattern: "POST /v1/management/webui/openai-models", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.BasePath, modelsSyncHandler), SkipPublicAlias: true},
		{Pattern: "PATCH /v1/management/webui/openai-models", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.BasePath, modelsSyncHandler), SkipPublicAlias: true},
		{Pattern: "GET /v1/management/webui/openai-models/catalog", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.CatalogPath, modelsSyncHandler), SkipPublicAlias: true},
		{Pattern: "GET /v1/management/webui/openai-models/pricing-config", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.PricingConfigPath, modelsSyncHandler), SkipPublicAlias: true},
		{Pattern: "PUT /v1/management/webui/openai-models/pricing-config", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.PricingConfigPath, modelsSyncHandler), SkipPublicAlias: true},
		{Pattern: "POST /v1/management/webui/openai-models/catalog/delete", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.CatalogDeletePath, modelsSyncHandler), SkipPublicAlias: true},
		{Pattern: "POST /v1/management/webui/openai-models/catalog/refresh", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.CatalogRefreshPath, modelsSyncHandler), SkipPublicAlias: true},
		{Pattern: "GET /v1/management/webui/openai-models/watch", Handler: webuipublicalias.RewritePath(webuimodelsyncapi.WatchPath, modelsSyncHandler), SkipPublicAlias: true},
	}, nil
}

package aihserver

import (
	"context"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/inprocesshttp"

	"github.com/madou1217/ai_home/application/accountcredentials"
	"github.com/madou1217/ai_home/application/accountrouting"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/accounts/agy"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/agyoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/claudeoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/clineoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/codexoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/geminioauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/grokoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/kimioauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/kirooauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/staticcredential"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/tokenrefresh"
	"github.com/madou1217/ai_home/internal/adapters/accounts/kirocred"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	agycodeassist "github.com/madou1217/ai_home/internal/adapters/agy/codeassist"
	agyprojection "github.com/madou1217/ai_home/internal/adapters/agy/projection"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/images"
	"github.com/madou1217/ai_home/internal/adapters/modelcatalogsettings"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/imageexecution"
	"github.com/madou1217/ai_home/internal/runtime/imagestudio"
	"github.com/madou1217/ai_home/internal/runtime/translation"
	"github.com/madou1217/ai_home/internal/transport/http/codebuddyfamilyrelay"
	"github.com/madou1217/ai_home/internal/transport/http/imagesapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiimagestudioapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuitranslationapi"
)

const translationStudioOverviewPageLimit = 200

type translationStudioOverviewLister struct {
	store *sqliteaccount.Store
}

func (l translationStudioOverviewLister) ListAccountOverviews(ctx context.Context) ([]accountapp.AccountOverview, error) {
	if l.store == nil {
		return nil, nil
	}
	var all []accountapp.AccountOverview
	cursor := accountcore.AccountRef("")
	for page := 0; page < translationStudioOverviewPageLimit; page++ {
		query, err := accountapp.NewOverviewQuery(cursor, accountapp.MaxOverviewLimit)
		if err != nil {
			return nil, err
		}
		batch, err := l.store.ListAccountOverviews(ctx, query)
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		all = append(all, batch...)
		if len(batch) < accountapp.MaxOverviewLimit {
			break
		}
		next := batch[len(batch)-1].Account().Ref()
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return all, nil
}

// buildWebUITranslationStudioRoutes 装配 AI 翻译页与生图工作台的全部 Go 管理端路由。
//
// 翻译设置、多语种判定、Provider 凭据/路由与流式对冲全部落在 internal/runtime/translation 与
// internal/transport/http/webuitranslationapi；Image Studio 会话、资产与生图编排落在
// internal/runtime/imagestudio 与 internal/transport/http/webuiimagestudioapi；Node 侧只做薄代理。
func resolveTranslationStudioAIHomeDir(dependencies webuiRouteDependencies) string {
	aiHomeDir := strings.TrimSpace(dependencies.AIHomeDir)
	if aiHomeDir == "" && strings.TrimSpace(dependencies.HostHomeDir) != "" {
		aiHomeDir = filepath.Join(strings.TrimSpace(dependencies.HostHomeDir), ".ai_home")
	}
	return aiHomeDir
}

func buildTranslationCatalogDependencies(
	dependencies webuiRouteDependencies,
	aiHomeDir string,
) translation.CatalogDependencies {
	var translationAccounts translation.AccountOverviewLister
	var translationModels translation.AccountModelLister
	var translationAliases translation.ModelAliasLister
	var translationExclusions translation.RoutingExclusionReader
	if dependencies.Store != nil {
		overviewLister := translationStudioOverviewLister{store: dependencies.Store}
		translationAccounts = overviewLister
		translationModels = dependencies.Store
		translationAliases = dependencies.Store
		translationExclusions = dependencies.Store
	}
	translationRuntime, _ := dependencies.AccountRuntime.(translation.EligibilityChecker)
	var settingsReader translation.ModelSettingsReader
	if aiHomeDir != "" {
		if resolved, err := appstate.DatabasePath(aiHomeDir); err == nil {
			settingsReader = modelcatalogsettings.Reader{DatabasePath: resolved}
		}
	}
	return translation.CatalogDependencies{
		Accounts:      translationAccounts,
		AccountModels: translationModels,
		Aliases:       translationAliases,
		Exclusions:    translationExclusions,
		Runtime:       translationRuntime,
		Providers:     dependencies.Catalog,
		Modalities:    dependencies.ModelModalities,
		Settings:      settingsReader,
	}
}

func buildWebUITranslationStudioRoutes(dependencies webuiRouteDependencies) ([]webuiRoute, error) {
	return BuildWebUITranslationStudioRoutesWithOptions(dependencies, TranslationGatewayOptions{})
}

// BuildWebUITranslationStudioRoutesWithOptions 允许注入进程内网关或运行期监听地址，
// 使翻译推理直接走 Go 本机网关而不回落到 Node。
func BuildWebUITranslationStudioRoutesWithOptions(
	dependencies webuiRouteDependencies,
	gatewayOpts TranslationGatewayOptions,
) ([]webuiRoute, error) {
	if dependencies.Authorizer == nil {
		return nil, fmt.Errorf("翻译与生图工作台路由缺少 Authorizer")
	}

	aiHomeDir := resolveTranslationStudioAIHomeDir(dependencies)

	var overviewLister translationStudioOverviewLister
	var studioAccounts imagestudio.AccountOverviewLister
	var studioModels imagestudio.AccountModelLister
	var studioExclusions imagestudio.RoutingExclusionReader

	if dependencies.Store != nil {
		overviewLister = translationStudioOverviewLister{store: dependencies.Store}
		studioAccounts = overviewLister
		studioModels = dependencies.Store
		studioExclusions = dependencies.Store
	}

	studioRuntime, _ := dependencies.AccountRuntime.(imagestudio.EligibilityChecker)
	usageRecorder, _ := dependencies.AccountRuntime.(imagesapi.UsageRecorder)
	imageOutcomes, _ := dependencies.AccountRuntime.(imagesapi.ImageOutcomes)

	translationHandler, err := webuitranslationapi.NewHandler(webuitranslationapi.Dependencies{
		Plugins:    dependencies.PluginHostService,
		Authorizer: dependencies.Authorizer,
		AIHomeDir:  aiHomeDir,
		Catalog:    buildTranslationCatalogDependencies(dependencies, aiHomeDir),
		Gateway:    BuildTranslationGatewayConfig(dependencies, gatewayOpts),
		OnSettingsUpdated: func(translation.Settings) {
			if dependencies.DesktopSettingsChanged != nil {
				dependencies.DesktopSettingsChanged()
			}
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建 AI 翻译 HTTP 处理器失败: %w", err)
	}

	studioStore, err := imagestudio.NewStore(imagestudio.StoreOptions{
		AIHomeDir: aiHomeDir,
		Now:       time.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("初始化 Image Studio 存储失败: %w", err)
	}

	imageAccountSource, err := buildImageStudioAccountSource(dependencies, aiHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建 Image Studio 账号征召器失败: %w", err)
	}

	imageFetcher := images.NewFetcher(http.DefaultClient)
	imageRegistry := images.NewRegistry(
		images.EffectiveCodexImageBaseURL(),
		agycodeassist.GenerateContentURL(),
		imageFetcher,
	)
	var studioExecutor *imageexecution.Executor
	if imageAccountSource != nil {
		var legacyFailure imageexecution.LegacyFailureRecorder
		var legacySuccess imageexecution.LegacySuccessRecorder
		if imageOutcomes != nil {
			outcomes := imageOutcomes
			legacyFailure = outcomes.RecordImageFailure
			legacySuccess = outcomes.RecordImageSuccess
		}
		studioExecutor = imageexecution.NewExecutor(imageexecution.Dependencies{
			Surface:                "image_studio",
			Registry:               imageRegistry,
			Accounts:               imageAccountSource,
			HTTP:                   http.DefaultClient,
			AccountEgress:          dependencies.ImageExecutionDependencies.AccountEgress,
			Upstream429Retries:     dependencies.ImageExecutionDependencies.Upstream429Retries,
			Attempts:               dependencies.ImageExecutionDependencies.Attempts,
			CredentialObservations: dependencies.ImageExecutionDependencies.CredentialObservations,
			Rules:                  dependencies.ImageExecutionDependencies.Rules,
			LegacyFailure:          legacyFailure,
			LegacySuccess:          legacySuccess,
			Clock:                  time.Now,
		})
	}
	studioService, err := imagestudio.NewService(imagestudio.ServiceDependencies{
		Store: studioStore,
		Catalog: imagestudio.CatalogDependencies{
			Accounts:      studioAccounts,
			AccountModels: studioModels,
			Exclusions:    studioExclusions,
			Runtime:       studioRuntime,
			Providers:     dependencies.Catalog,
			Modalities:    dependencies.ModelModalities,
		},
		Registry:      imageRegistry,
		Accounts:      imageAccountSource,
		Execution:     studioExecutor,
		HTTP:          http.DefaultClient,
		AccountEgress: dependencies.ImageExecutionDependencies.AccountEgress,
		Fetcher:       imageFetcher,
		Usage:         usageRecorder,
		Outcomes:      imageOutcomes,
		Now:           time.Now,
		// WebUI 的提交走内部队列：并发上限在网关内部排队，客户端不再被阻塞。
		MaxConcurrentRuns: imagestudio.MaxConcurrentRunsFromEnv(),
	})
	if err != nil {
		return nil, fmt.Errorf("创建 Image Studio 领域服务失败: %w", err)
	}

	studioHandler, err := webuiimagestudioapi.NewHandler(webuiimagestudioapi.Dependencies{
		Authorizer: dependencies.Authorizer,
		Service:    studioService,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 Image Studio HTTP 处理器失败: %w", err)
	}

	routes := []webuiRoute{
		{Pattern: "OPTIONS " + webuitranslationapi.Path + "/{rest...}", Handler: translationHandler},
		{Pattern: "GET " + webuitranslationapi.Path + "/settings", Handler: translationHandler},
		{Pattern: "POST " + webuitranslationapi.Path + "/settings", Handler: translationHandler},
		{Pattern: "GET " + webuitranslationapi.Path + "/providers", Handler: translationHandler},
		{Pattern: "POST " + webuitranslationapi.Path + "/providers", Handler: translationHandler},
		{Pattern: "GET " + webuitranslationapi.Path + "/languages", Handler: translationHandler},
		{Pattern: "POST " + webuitranslationapi.Path + "/detect", Handler: translationHandler},
		{Pattern: "GET " + webuitranslationapi.Path + "/models", Handler: translationHandler},
		{Pattern: "POST " + webuitranslationapi.Path + "/stream", Handler: translationHandler},
		{Pattern: "GET " + webuiimagestudioapi.Path + "/models", Handler: studioHandler},
		{Pattern: "GET " + webuiimagestudioapi.Path + "/sessions", Handler: studioHandler},
		{Pattern: "POST " + webuiimagestudioapi.Path + "/sessions", Handler: studioHandler},
		{Pattern: "GET " + webuiimagestudioapi.Path + "/sessions/{sessionId}", Handler: studioHandler},
		{Pattern: "PATCH " + webuiimagestudioapi.Path + "/sessions/{sessionId}", Handler: studioHandler},
		{Pattern: "DELETE " + webuiimagestudioapi.Path + "/sessions/{sessionId}", Handler: studioHandler},
		{Pattern: "DELETE " + webuiimagestudioapi.Path + "/sessions/{sessionId}/revisions/{revisionId}", Handler: studioHandler},
		{Pattern: "POST " + webuiimagestudioapi.Path + "/sessions/{sessionId}/runs", Handler: studioHandler},
		{Pattern: "GET " + webuiimagestudioapi.Path + "/sessions/{sessionId}/assets/{assetId}", Handler: studioHandler},
		// 浏览器数据面：同一处理器同时挂 /v0/webui/studio/image/*，
		// 迁移后不再经 Node 做前缀改写与转发。
		{Pattern: webuiimagestudioapi.PublicPath + "/", Handler: webuiimagestudioapi.NewPublicAlias(studioHandler)},
		// 翻译推理与桌面 helper 状态分别由聚焦处理器注册；router 自动补公开别名。
		// 不使用 catch-all，未知路径不被伪装成已迁能力。
	}
	if gatewayOpts.GatewayHandler != nil {
		client := translationHandler.ClientHandler(gatewayOpts.GatewayHandler)
		routes = append(routes,
			webuiRoute{Pattern: "GET " + webuitranslationapi.Path + "/cache", Handler: translationHandler},
			webuiRoute{Pattern: "POST " + webuitranslationapi.Path + "/cache/clear", Handler: translationHandler},
			webuiRoute{Pattern: "GET " + webuitranslationapi.ClientPath + "/cache", Handler: client, SkipPublicAlias: true},
			webuiRoute{Pattern: "POST " + webuitranslationapi.ClientPath + "/cache/clear", Handler: client, SkipPublicAlias: true},
			webuiRoute{Pattern: "OPTIONS " + webuitranslationapi.ClientPath + "/{rest...}", Handler: client, SkipPublicAlias: true},
			webuiRoute{Pattern: "GET " + webuitranslationapi.ClientPath + "/capabilities", Handler: client, SkipPublicAlias: true},
			webuiRoute{Pattern: "POST " + webuitranslationapi.ClientPath + "/stream", Handler: client, SkipPublicAlias: true})
	}
	return routes, nil
}

const (
	defaultGoGatewayPort            = "9527"
	translationWarmupFirstDelay     = 1200 * time.Millisecond
	translationWarmupMinInterval    = 4 * time.Minute
	translationWarmupMaxInterval    = 6 * time.Minute
	translationWarmupRequestTimeout = 30 * time.Second
)

// TranslationGatewayOptions 描述翻译自路由网关的运行期地址、密钥与进程内传输配置。
type TranslationGatewayOptions struct {
	BaseURL        func() string
	ClientKey      func() string
	RoundTripper   http.RoundTripper
	GatewayHandler http.Handler
}

func buildTranslationGatewayConfig(dependencies webuiRouteDependencies) translation.GatewayConfig {
	return BuildTranslationGatewayConfig(dependencies, TranslationGatewayOptions{})
}

// BuildTranslationGatewayConfig 构建仅指向 Go 本机网关的翻译配置，绝不回落到 Node。
func BuildTranslationGatewayConfig(
	dependencies webuiRouteDependencies,
	opts TranslationGatewayOptions,
) translation.GatewayConfig {
	var httpClient translation.AdapterClient
	if opts.RoundTripper != nil {
		httpClient = &http.Client{Transport: opts.RoundTripper}
	} else if opts.GatewayHandler != nil {
		httpClient = &http.Client{Transport: NewTranslationInProcessTransport(opts.GatewayHandler)}
	}

	return translation.GatewayConfig{
		HTTPClient: httpClient,
		BaseURL: func() string {
			if envBase := strings.TrimSpace(os.Getenv("AIH_GATEWAY_BASE_URL")); envBase != "" {
				return envBase
			}
			host := strings.TrimSpace(os.Getenv("AIH_SERVER_HOST"))
			if host == "" {
				host = "127.0.0.1"
			}
			port := strings.TrimSpace(os.Getenv("AIH_SERVER_PORT"))
			if port != "" && port != "0" {
				return "http://" + net.JoinHostPort(host, port)
			}
			if opts.BaseURL != nil {
				if runtimeBase := strings.TrimSpace(opts.BaseURL()); runtimeBase != "" {
					return runtimeBase
				}
			}
			return "http://" + net.JoinHostPort(host, defaultGoGatewayPort)
		},
		ClientKey: func() string {
			if key := strings.TrimSpace(os.Getenv("AIH_GATEWAY_API_KEY")); key != "" {
				return key
			}
			if key := strings.TrimSpace(os.Getenv("AIH_SERVER_API_KEY")); key != "" {
				return key
			}
			if opts.ClientKey != nil {
				if key := strings.TrimSpace(opts.ClientKey()); key != "" {
					return key
				}
			}
			if dependencies.ManagementKey != nil {
				return strings.TrimSpace(dependencies.ManagementKey())
			}
			return ""
		},
	}
}

// NewTranslationInProcessTransport retains the translation composition API
// while sharing the cancellable gateway stream transport with ordinary Chat.
func NewTranslationInProcessTransport(handler http.Handler) http.RoundTripper {
	return inprocesshttp.NewTransport(handler)
}

type translationWarmupSchedule struct {
	firstDelay  time.Duration
	minInterval time.Duration
	maxInterval time.Duration
	maxTicks    int
}

// WarmTranslationModelCatalog 预热翻译模型目录与默认路由解析（替代 Node 的 warmTranslationModelCatalog）。
func WarmTranslationModelCatalog(
	ctx context.Context,
	dependencies webuiRouteDependencies,
) (translation.ModelCatalog, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return translation.ModelCatalog{}, err
	}
	aiHomeDir := resolveTranslationStudioAIHomeDir(dependencies)
	catalogDeps := buildTranslationCatalogDependencies(dependencies, aiHomeDir)

	var dbPath string
	if aiHomeDir != "" {
		if resolved, pathErr := appstate.DatabasePath(aiHomeDir); pathErr == nil {
			dbPath = resolved
		}
	}

	var savedSettings *translation.Settings
	if dbPath != "" {
		if loaded, err := translation.ReadSettings(ctx, dbPath); err == nil {
			savedSettings = loaded
		}
	}
	catalog, err := translation.BuildTranslationModelCatalog(ctx, catalogDeps, savedSettings)
	if err != nil {
		return translation.ModelCatalog{}, err
	}
	fallbackCatalog := translation.ResolveTranslationFallbackCatalog(catalog, savedSettings)
	_, _, _, _ = translation.ResolveTranslationRequestRoutes(
		false, nil, "", "", "selection", fallbackCatalog, savedSettings,
	)
	return catalog, nil
}

// StartTranslationWarmup 启动 Go 翻译预热循环：先预热模型目录，再按 1.2s 首延迟与
// 4-6 分钟抖动周期预热翻译设置/模型目录及进程内路由处理器，随 ctx 取消退出。
func StartTranslationWarmup(
	ctx context.Context,
	dependencies webuiRouteDependencies,
	gatewayHandler http.Handler,
) {
	if ctx == nil {
		ctx = context.Background()
	}
	_ = startTranslationWarmupWithSchedule(ctx, dependencies, gatewayHandler, translationWarmupSchedule{
		firstDelay:  translationWarmupFirstDelay,
		minInterval: translationWarmupMinInterval,
		maxInterval: translationWarmupMaxInterval,
	})
}

func startTranslationWarmupWithSchedule(
	ctx context.Context,
	dependencies webuiRouteDependencies,
	gatewayHandler http.Handler,
	schedule translationWarmupSchedule,
) <-chan struct{} {
	done := make(chan struct{})
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		defer close(done)
		_, _ = WarmTranslationModelCatalog(ctx, dependencies)
		if !waitTranslationWarmupTimer(ctx, schedule.firstDelay) {
			return
		}
		ticks := 0
		for {
			if ctx.Err() != nil {
				return
			}
			runTranslationWarmupCycle(ctx, dependencies, gatewayHandler)
			ticks++
			if schedule.maxTicks > 0 && ticks >= schedule.maxTicks {
				return
			}
			delay := nextTranslationWarmupDelay(schedule.minInterval, schedule.maxInterval)
			if !waitTranslationWarmupTimer(ctx, delay) {
				return
			}
		}
	}()
	return done
}

func runTranslationWarmupCycle(
	ctx context.Context,
	dependencies webuiRouteDependencies,
	gatewayHandler http.Handler,
) {
	_, _ = WarmTranslationModelCatalog(ctx, dependencies)
	if path, err := appstate.DatabasePath(resolveTranslationStudioAIHomeDir(dependencies)); err == nil {
		cleanup, cancel := context.WithTimeout(ctx, time.Second)
		config := translation.DefaultSettings()
		if saved, e := translation.ReadSettings(cleanup, path); e == nil {
			if saved != nil {
				config = *saved
			}
			_ = translation.PruneTranslationCache(cleanup, path, config.CacheDays)
		}
		cancel()
	}

	if gatewayHandler == nil {
		return
	}
	token := ""
	if dependencies.ManagementKey != nil {
		token = strings.TrimSpace(dependencies.ManagementKey())
	}
	if token == "" {
		return
	}
	for _, path := range []string{
		webuitranslationapi.Path + "/models",
		webuitranslationapi.Path + "/settings",
	} {
		if ctx.Err() != nil {
			return
		}
		dispatchWarmupGET(ctx, gatewayHandler, path, token, translationWarmupRequestTimeout)
	}
}

func nextTranslationWarmupDelay(minInterval, maxInterval time.Duration) time.Duration {
	if minInterval <= 0 {
		minInterval = translationWarmupMinInterval
	}
	if maxInterval < minInterval {
		return minInterval
	}
	span := maxInterval - minInterval
	if span <= 0 {
		return minInterval
	}
	return minInterval + time.Duration(rand.Int64N(int64(span)+1))
}

func waitTranslationWarmupTimer(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func buildImageStudioAccountSource(
	dependencies webuiRouteDependencies,
	aiHomeDir string,
) (images.AccountSource, error) {
	if dependencies.Store == nil || dependencies.Catalog == nil {
		return nil, nil
	}
	runtimeEligibility, ok := dependencies.AccountRuntime.(accountrouting.RuntimeEligibilitySource)
	if !ok || runtimeEligibility == nil {
		return nil, nil
	}
	weights, _ := dependencies.AccountRuntime.(accountrouting.AccountWeightSource)

	credentials, err := buildImageStudioCredentialResolver(dependencies.Store, aiHomeDir)
	if err != nil {
		return nil, err
	}

	strategy, err := accountrouting.ParseSelectionStrategy(os.Getenv("AIH_SERVER_STRATEGY"))
	if err != nil {
		return nil, err
	}

	var usageGate accountrouting.UsageGate
	if dependencies.UsageService != nil && aiHomeDir != "" {
		usageGate = newUsageSchedulingGate(dependencies.UsageService, aiHomeDir, time.Now)
	}

	recruiter, err := accountrouting.NewRecruiter(accountrouting.Dependencies{
		Candidates:  dependencies.Store,
		Runtime:     runtimeEligibility,
		Credentials: credentials,
		Weights:     weights,
		Usage:       usageGate,
		Scheduling:  newSchedulingEvaluator(),
		Strategy:    strategy,
	})
	if err != nil {
		return nil, err
	}

	return imageAccountSource{
		catalog:    dependencies.Catalog,
		recruiter:  recruiter,
		transports: imageTransportPolicy{},
	}, nil
}

func buildImageStudioCredentialResolver(
	store *sqliteaccount.Store,
	aiHomeDir string,
) (*accountcredentials.Resolver, error) {
	oauthClient := &http.Client{
		Timeout:       oauthHTTPTimeout,
		CheckRedirect: rejectOAuthRedirect,
	}
	kiroRefresher, err := kirocred.New(
		store,
		&http.Client{
			Timeout:       modelCatalogHTTPTimeout,
			CheckRedirect: rejectOAuthRedirect,
		},
		time.Now,
	)
	if err != nil {
		return nil, err
	}
	kiroProvider, err := kirooauth.New(kiroRefresher)
	if err != nil {
		return nil, err
	}
	kimiProvider, err := kimioauth.New(oauthClient, kimioauth.Options{ClientVersion: kimiClientVersion()})
	if err != nil {
		return nil, err
	}
	codexProvider, err := codexoauth.New(oauthClient, time.Now)
	if err != nil {
		return nil, err
	}
	claudeProvider, err := claudeoauth.New(oauthClient, time.Now)
	if err != nil {
		return nil, err
	}

	agyEgress := runtimeegress.NewAccountResolver(aiHomeDir)
	agyProvider, err := agyoauth.NewWithEgress(
		oauthClient,
		func(proxyURL string) agyoauth.HTTPClient {
			return newOAuthEgressClient(proxyURL, oauthHTTPTimeout)
		},
		func(ctx context.Context, accountRef accountcore.AccountRef) (agyoauth.Egress, error) {
			decision, resolveErr := agyEgress.Resolve(ctx, accountRef)
			if resolveErr != nil {
				return agyoauth.Egress{}, resolveErr
			}
			if !decision.Bound {
				return agyoauth.Egress{Mode: "default"}, nil
			}
			if decision.Target.Direct || strings.TrimSpace(decision.Target.ProxyURL) == "" {
				return agyoauth.Egress{Mode: "direct"}, nil
			}
			return agyoauth.Egress{Mode: "proxy", ProxyURL: decision.Target.ProxyURL}, nil
		},
	)
	if err != nil {
		return nil, err
	}

	geminiProvider, err := geminioauth.New(oauthClient, geminioauth.Options{})
	if err != nil {
		return nil, err
	}
	grokProvider, err := grokoauth.New(oauthClient, grokoauth.Options{})
	if err != nil {
		return nil, err
	}
	clineProvider, err := clineoauth.New(oauthClient, clineoauth.Options{})
	if err != nil {
		return nil, err
	}
	geminiStrategy, err := tokenrefresh.NewStrategy(geminiProvider)
	if err != nil {
		return nil, err
	}
	grokStrategy, err := tokenrefresh.NewStrategy(grokProvider)
	if err != nil {
		return nil, err
	}
	clineStrategy, err := tokenrefresh.NewStrategy(clineProvider)
	if err != nil {
		return nil, err
	}

	strategies := []accountcredentials.RefreshStrategy{
		codexProvider,
		claudeProvider,
		agyProvider,
		kimiProvider,
		kiroProvider,
		geminiStrategy,
		grokStrategy,
		clineStrategy,
	}
	staticProviders := append(
		append([]string{}, codebuddyfamilyrelay.FamilyProviders...),
		"qoder",
		"qodercn",
		"zcode",
	)
	for _, providerID := range staticProviders {
		strategy, staticErr := staticcredential.New(providerID)
		if staticErr != nil {
			return nil, staticErr
		}
		strategies = append(strategies, strategy)
	}

	appStateDBPath, appStatePathErr := appstate.DatabasePath(aiHomeDir)
	delegateRefresh := strings.EqualFold(strings.TrimSpace(os.Getenv("AIH_SERVER_CREDENTIAL_REFRESH")), "delegated")

	return accountcredentials.NewResolver(accountcredentials.Dependencies{
		Store:            store,
		Strategies:       strategies,
		Clock:            time.Now,
		RefreshDelegated: delegateRefresh,
		OwnsRefresh: func(accountRef accountcore.AccountRef) bool {
			if overview, overviewErr := store.GetAccountOverview(context.Background(), accountRef); overviewErr == nil &&
				overview.Account().ProviderID() == "agy" {
				return true
			}
			if appStatePathErr != nil {
				return false
			}
			_, found, lookupErr := appstate.LookupAccountProvider(
				context.Background(),
				appStateDBPath,
				accountRef.String(),
			)
			if lookupErr != nil {
				return false
			}
			return !found
		},
		OnCredentialRefreshed: func(accountRef accountcore.AccountRef, credential accountapp.Credential) {
			auth, ok := credential.(*agy.OAuthAuth)
			if !ok || auth == nil {
				return
			}
			if writeErr := agyprojection.Write(aiHomeDir, accountRef.String(), auth); writeErr != nil {
				log.Printf("agy 凭据投影同步失败: account=%s err=%v", accountRef, writeErr)
			}
			if hostHome, homeErr := os.UserHomeDir(); homeErr == nil {
				syncCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = syncDefaultAgyAuthToHost(syncCtx, store, hostHome, accountRef, auth)
				cancel()
			}
		},
	})
}

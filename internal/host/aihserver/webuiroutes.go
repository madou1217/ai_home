package aihserver

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/madou1217/ai_home/application/modelalias"
	"github.com/madou1217/ai_home/application/modelmetadata"
	"net/http"
	"os"
	"runtime"
	"time"

	accountauth "github.com/madou1217/ai_home/application/accountauth"
	"github.com/madou1217/ai_home/application/accountoutcomes"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	usageapp "github.com/madou1217/ai_home/application/accountusage"
	"github.com/madou1217/ai_home/contracts/modelpricing"
	"github.com/madou1217/ai_home/core/providers"
	accountactivityadapter "github.com/madou1217/ai_home/internal/adapters/accountactivity"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/oauthloopback"
	"github.com/madou1217/ai_home/internal/adapters/accountrefmap"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/hostapps"
	"github.com/madou1217/ai_home/internal/adapters/hostdetect"
	"github.com/madou1217/ai_home/internal/adapters/hostexec"
	"github.com/madou1217/ai_home/internal/adapters/modelcatalogsettings"
	"github.com/madou1217/ai_home/internal/adapters/swapctl"
	"github.com/madou1217/ai_home/internal/host/aihloginjob"
	"github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/remoteexecution"
	"github.com/madou1217/ai_home/internal/runtime/accountmcps"
	"github.com/madou1217/ai_home/internal/runtime/agysession"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/codexagents"
	"github.com/madou1217/ai_home/internal/runtime/codexhistoryscope"
	"github.com/madou1217/ai_home/internal/runtime/collaboration"
	"github.com/madou1217/ai_home/internal/runtime/imageexecution"
	"github.com/madou1217/ai_home/internal/runtime/mailplugin"
	"github.com/madou1217/ai_home/internal/runtime/managementops"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
	"github.com/madou1217/ai_home/internal/runtime/pricingcatalog"
	"github.com/madou1217/ai_home/internal/runtime/providercliupgrade"
	"github.com/madou1217/ai_home/internal/runtime/proxyserve"
	"github.com/madou1217/ai_home/internal/runtime/remotesessions"
	"github.com/madou1217/ai_home/internal/runtime/requirementruntime"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/sessionprotocol"
	"github.com/madou1217/ai_home/internal/runtime/sshproxy"
	"github.com/madou1217/ai_home/internal/runtime/subaggregator"
	"github.com/madou1217/ai_home/internal/runtime/taskhub"
	"github.com/madou1217/ai_home/internal/runtime/tokenrefreshdaemon"
	"github.com/madou1217/ai_home/internal/runtime/upstreamfailurepolicy"
	"github.com/madou1217/ai_home/internal/runtime/windowactivation"
	"github.com/madou1217/ai_home/internal/runtime/workspaceconnector"
	"github.com/madou1217/ai_home/internal/transport/http/proxyleaseapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccount429retryapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountactivityapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountaddapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountbrowserapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountconfigapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountdeleteapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountdetectapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountegressapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountfingerprintapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountimportapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountjobsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountliveapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountmcppolicyapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountquotastatsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountreauthapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountsexportapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountstatusapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountupdateapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiagysessionapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuialiaspoolapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiappentriesapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiarchivedsessionsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuichatpasteapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiclaudepreflightapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicodexagentsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicodexhistoryscopeapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicodexresetcreditapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicollaborationapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplanebootstrapapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifsaccessapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifsmediaapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifsreadapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifstreeapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifstrustapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuigitapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuimanagementkeyapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuimobileaccountapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuimodelcontextapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuimodelsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuimodelsettingsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiopenaimodelsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiopenaimodelswriteapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiopenappapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiprojectsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiproviderauthsourcesapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiproviderhooksapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuipublicalias"
	"github.com/madou1217/ai_home/internal/transport/http/webuiquotaresetapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiremotesessionsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiremotetargetsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuirestoreschedulingapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiroutingrulesapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiserverconfigapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisessioneventsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisessionhookapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisessionmessagesapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisessionpreviewsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisessionprotocolapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisessionslifecycleapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisessionslistapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisetdefaultapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuislashcommandsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisshapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisshwriteapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiswapapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiterminalapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuitoolappsettingswriteapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuitoolkitenvapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuitoolkittargetsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuitoolsettingsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiusageconfigapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiworkspaceconnectorapi"
	"github.com/madou1217/ai_home/internal/transport/http/workspaceop"
	"github.com/madou1217/ai_home/internal/webuifile"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// webuiRoute 是 WebUI 管理面的单条路由；Pattern 含方法，直接交给 ServeMux。
type webuiRoute struct {
	Pattern string
	Handler http.Handler
	// SkipPublicAlias 表示该管理路由的 /v0 公开入口由专门的分发器承接，
	// router 不再自动生成同构别名（通常是模式会与其它公开路由冲突）。
	SkipPublicAlias bool
}

// webuiRouteDependencies 是 WebUI 路由装配的全部输入。
//
// 这里刻意只收「跨切片共享」的依赖：新增一个 WebUI 能力时，在 buildWebUIRoutes
// 里加一个 constructor + 路由条目即可，composition/router 不再逐切片增长。
type webuiRouteDependencies struct {
	uninstall              *uninstallGuard
	DesktopSettingsChanged func()
	Authorizer             interface{ Authorized(*http.Request) bool }
	// FingerprintPolicies 下发全部 Provider 的出站客户端指纹策略（账号列表指纹徽标）。
	FingerprintPolicies func() []webuiaccountfingerprintapi.ProviderPolicy
	AIHomeDir           string
	// ManagementKeyRotated 让轮换接口把新 Key 推回进程内鉴权。
	ManagementKeyRotated func(string)
	Catalog              *providers.Catalog
	ModelModalities      modelmetadata.Catalog
	ModelAliasExpander   modelmetadata.AliasExpander
	// ModelAliasDisplay 提供已发布的具体别名，作为关键设置的模型候选。
	ModelAliasDisplay modelalias.DisplayReader
	MetadataResolver  modelpricing.Resolver
	// 出口、代理与隧道能力统一由嵌入的窄结构提供，出口相关切片可单独取用。
	webuiEgressDependencies
	ImageExecutionDependencies imageexecution.Dependencies
	HostHomeDir                string
	Store                      *sqliteaccount.Store
	UsageStore                 *managementops.UsageStore
	TokenEvents                *tokenEventBus
	NativeWorkPreparer         webuiNativePreparer
	AccountRuntime             any
	// AuthJobs 是 OAuth 作业服务：重新认证与新增账号都直接复用它的作业状态机。
	AuthJobs *accountauth.Service
	// LoginJobs 是 CLI code-paste 登录作业单例；account-add 与 login-jobs 共用。
	LoginJobs *aihloginjob.Manager
	// AccountsHandler 是 accountsapi 的账号端点：HTTP 分发之外还提供导入作业需要的
	// 逐条导入用例（ImportAihAccounts），两条入口共用同一份导入语义。
	AccountsHandler interface {
		http.Handler
		webuiaccountimportapi.DocumentImporter
	}
	// AccountRows 是账号页读模型数据源（watch 快照与列表共用同一份行）。
	AccountRows webuiaccountsapi.Source
	// CredentialEditor 是静态凭据编辑用例（update 路由复用）。
	CredentialEditor webuiaccountupdateapi.CredentialEditor
	// ProviderDefaults 是 Go 的 provider 默认账号关系。
	ProviderDefaults *accountapp.ProviderDefaults
	// ModelRefresher 是账号模型目录刷新端口（账号刷新作业的 models 段）。
	ModelRefresher accountapp.AccountModelRefresher
	// UsageService 是额度应用服务（账号刷新作业的 usage 段与 refresh-usage 入口）。
	UsageService *usageapp.Service
	// QuotaStats 是账号额度窗口统计服务（与账号行共用同一份额度/用量端口与定价）。
	QuotaStats *usageapp.QuotaStatsService
	// CodexInventory 仅跟踪原生重置卡查询，不代理消费或核对操作。
	CodexInventory      *webuicodexresetcreditapi.InventoryReads
	WorkspaceOperations *workspaceop.Operations
	WorkspaceSSH        *webuiremoteworkspace.Transports
	SettingsReader      *sql.DB
	SSHOpens            *webuisshapi.TerminalOperations
	// AccountDeletion 是账号删除用例（WebUI 的 DELETE 承接者）。
	AccountDeletion webuiaccountdeleteapi.AccountDeletion
	// AccountHostGrant 回收停用账号在宿主上的直连授权（当前只有 codex）。
	AccountHostGrant webuiaccountstatusapi.HostGrantRevoker
	// NodeBaseURL 是可选 Node 宿主回环地址：仅用于兼容宿主回调与自反向判定。
	NodeBaseURL string
	// SelfBaseURL 是本进程回环地址：内部回调（审批桥）直接回 Go。
	SelfBaseURL string
	// ManagementKey 返回当前服务的管理密钥。
	ManagementKey func() string
	// ProxyServeManager 是本机代理入口子进程的唯一生命周期所有者。
	ProxyServeManager *proxyserve.Manager
	// RequestShutdown is the host graceful-exit port shared by both restart entry points.
	RequestShutdown func()
	// TerminalHandler 供 SSH 工作区终端直接复用意图一致的 PTY 会话创建逻辑。
	TerminalHandler *webuiterminalapi.Handler
	// SubAggregator 由组合根注入，供 WebUI 管理路由与公开 /sub/ 拉取共享状态与缓存。
	SubAggregator *subaggregator.Service
	// SessionEventBus 由组合根注入，让 Codex 通知队列桥接与 sessions/watch SSE 共用同一事件总线。
	SessionEventBus *sessionevents.Bus
	// SessionProtocol 由组合根注入，为会话窗口提供原生协议级介入。
	SessionProtocol *sessionprotocol.Service
	Mail            *mailplugin.Service
	// CodexHooks 为运行中的 Codex Hook 与通知桥接守护句柄（用于诊断状态查询）。
	CodexHooks *codexHooksRuntime
	// PluginHostService 与 PricingService 由插件宿主、WebUI 插件管理与后台定价刷新共享。
	PluginHostService *pluginhost.Service
	PricingService    *pricingcatalog.Service
	// MetricsRecorder 与 StartedAt 为管理面监控提供实时指标与运行时长。
	MetricsRecorder *metricsRecorder
	StartedAt       time.Time
	// UpgradeScheduler 与 WindowScheduler 由组合根统一启停托管。
	UpgradeScheduler *providercliupgrade.Scheduler
	WindowScheduler  *windowactivation.Scheduler
	// OutcomeRecorder 与 AccountActivity 供原生会话轮询与 provider hook 共用。
	OutcomeRecorder *accountoutcomes.Recorder
	AccountActivity webuisessionhookapi.AccountActivityTracker
	NativeTurns     webuisessionhookapi.NativeTurnRecorder
	// AccountImporter、ClientKey 与 TranslationGateway 供原生账号探测与翻译预热/转发复用。
	AccountImporter    *accountapp.AccountImporter
	ClientKey          func() string
	TranslationGateway http.Handler
	ChatGateway        http.Handler
	ChatModels         chatruntime.GatewayModelReader

	// CredentialRefresher shares the canonical resolver with request-time credential refresh.
	CredentialRefresher tokenrefreshdaemon.CredentialRefresher
	StageCredentials    requirementruntime.StageCredentials
	// DelegateCredentialRefresh keeps refresh ownership with an embedding host when requested.
	DelegateCredentialRefresh bool
}

func buildWebUIRoutes(dependencies webuiRouteDependencies) ([]webuiRoute, error) {
	authorizer := dependencies.Authorizer
	proxyRuntime := dependencies.ProxyRuntime
	if proxyRuntime == nil {
		proxyRuntime = sshproxy.NewLeaseManager(dependencies.SSHProxies, dependencies.AIHomeDir, dependencies.EgressManager)
		dependencies.ProxyRuntime = proxyRuntime
	}
	proxyAPI := &proxyleaseapi.Handler{Authorizer: authorizer, Runtime: proxyRuntime}

	toolSettingsSource, err := webuitoolsettingsapi.OpenSettingsSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建工具启动权限设置数据源失败: %w", err)
	}
	toolSettings, err := webuitoolsettingsapi.NewHandler(webuitoolsettingsapi.Dependencies{
		Authorizer: authorizer, Providers: dependencies.Catalog,
		Settings: toolSettingsSource, HostHomeDir: dependencies.HostHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建工具启动权限设置接口失败: %w", err)
	}

	quotaResetSource, err := webuiquotaresetapi.OpenSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建额度重置历史数据源失败: %w", err)
	}
	quotaReset, err := webuiquotaresetapi.NewHandler(webuiquotaresetapi.Dependencies{
		Authorizer: authorizer, Accounts: quotaResetSource, Events: quotaResetSource,
	})
	if err != nil {
		return nil, fmt.Errorf("创建额度重置历史接口失败: %w", err)
	}
	// 账号额度统计：窗口维度来自 QuotaStatsService，日/周用量来自 aih.db 账本。
	// 账号解析复用 handler 内的 aih.db / app-state 回退，不需要额外台账端口。
	var accountQuotaStats *webuiaccountquotastatsapi.Handler
	if dependencies.QuotaStats != nil && dependencies.Store != nil {
		accountQuotaStats, err = webuiaccountquotastatsapi.NewHandler(webuiaccountquotastatsapi.Dependencies{
			Authorizer:   authorizer,
			AIHomeDir:    dependencies.AIHomeDir,
			QuotaStats:   dependencies.QuotaStats,
			UsageBuckets: dependencies.Store,
			Now:          time.Now,
		})
		if err != nil {
			return nil, fmt.Errorf("创建账号额度统计接口失败: %w", err)
		}
	}

	aliasSource, err := webuialiaspoolapi.OpenSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建别名池设置数据源失败: %w", err)
	}
	aliasPool, err := webuialiaspoolapi.NewHandler(webuialiaspoolapi.Dependencies{Authorizer: authorizer, Store: aliasSource})
	if err != nil {
		return nil, fmt.Errorf("创建别名池设置接口失败: %w", err)
	}

	chatPasteSource, err := webuichatpasteapi.OpenSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建粘贴设置数据源失败: %w", err)
	}
	chatPaste, err := webuichatpasteapi.NewHandler(webuichatpasteapi.Dependencies{Authorizer: authorizer, Store: chatPasteSource.WithReader(dependencies.SettingsReader)})
	if err != nil {
		return nil, fmt.Errorf("创建粘贴设置接口失败: %w", err)
	}

	usageConfigSource, err := webuiusageconfigapi.OpenSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建用量配置数据源失败: %w", err)
	}
	usageConfig, err := webuiusageconfigapi.NewHandler(webuiusageconfigapi.Dependencies{Authorizer: authorizer, Store: usageConfigSource})
	if err != nil {
		return nil, fmt.Errorf("创建用量配置接口失败: %w", err)
	}

	claudePreflightSource, err := webuiclaudepreflightapi.OpenSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建首屏检查配置数据源失败: %w", err)
	}
	claudePreflight, err := webuiclaudepreflightapi.NewHandler(webuiclaudepreflightapi.Dependencies{Authorizer: authorizer, Store: claudePreflightSource})
	if err != nil {
		return nil, fmt.Errorf("创建首屏检查配置接口失败: %w", err)
	}

	sshSource, sshCoreRoutes, err := buildWebUISSHCoreRoutes(dependencies)
	if err != nil {
		return nil, err
	}

	workspaceDatabase, err := appstate.DatabasePath(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("解析工作区 Connector 数据库失败: %w", err)
	}
	workspaceStore, err := workspaceconnector.NewStore(workspaceDatabase)
	if err != nil {
		return nil, fmt.Errorf("创建工作区 Connector 存储失败: %w", err)
	}
	workspaceHub := workspaceconnector.NewHub()
	remoteSessionStore, err := remotesessions.NewStore(workspaceDatabase)
	if err != nil {
		return nil, fmt.Errorf("创建远程执行会话存储失败: %w", err)
	}

	remoteTargetSource := webuiremotetargetsapi.FactsSource{
		ServerID: func(ctx context.Context) (string, error) {
			return webuiaccountbrowserapi.ReadServerID(ctx, dependencies.AIHomeDir)
		},
		Connections:       sshSource,
		Workspaces:        sshSource,
		Catalog:           dependencies.Catalog,
		AccountModels:     dependencies.Store,
		AccountDetails:    dependencies.Store,
		AccountBlocks:     dependencies.Store,
		RoutingExclusions: dependencies.Store,
		ConnectorWorkspaces: func(ctx context.Context) ([]remoteexecution.WorkspaceFact, error) {
			workspaces, listErr := workspaceStore.List(ctx)
			if listErr != nil {
				return nil, listErr
			}
			facts := make([]remoteexecution.WorkspaceFact, 0, len(workspaces))
			for _, workspace := range workspaces {
				state := "offline"
				switch {
				case workspace.Revoked():
					state = "revoked"
				case workspaceHub.Online(workspace.ID):
					state = "online"
				}
				facts = append(facts, remoteexecution.WorkspaceFact{
					ID: workspace.ID, Transport: remoteexecution.TransportConnector,
					ConnectorID: workspace.ConnectorID, State: state,
					Label: workspace.Label, RootLabel: workspace.RootLabel,
				})
			}
			return facts, nil
		},
		ConnectorLiveStatus: func(_ context.Context, workspaceID string) (webuiremotetargetsapi.ConnectorSessionProbe, bool) {
			status, ok := workspaceHub.Status(workspaceID)
			if !ok {
				return webuiremotetargetsapi.ConnectorSessionProbe{}, false
			}
			return webuiremotetargetsapi.ConnectorSessionProbe{
				Online:      status.Online,
				SessionID:   status.SessionID,
				ConnectedAt: status.ConnectedAt,
				LastSeenAt:  status.LastSeenAt,
				Platform:    status.Platform,
				RunCommand:  status.Capabilities.RunCommand,
			}, true
		},
	}
	remoteTargets, err := webuiremotetargetsapi.NewHandler(webuiremotetargetsapi.Dependencies{
		Authorizer: authorizer,
		Source:     remoteTargetSource,
	})
	if err != nil {
		return nil, fmt.Errorf("创建远程执行目标接口失败: %w", err)
	}
	collaborationHandler, err := webuicollaborationapi.NewHandler(webuicollaborationapi.Dependencies{
		Authorizer: authorizer,
		RoomDirs:   collaboration.DefaultRoomDirs(dependencies.AIHomeDir),
	})
	if err != nil {
		return nil, fmt.Errorf("创建会话协作接口失败: %w", err)
	}

	agyDatabase, err := appstate.DatabasePath(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("解析 AGY 会话数据库失败: %w", err)
	}
	agySessionManager := agysession.New(agysession.Dependencies{
		AIHomeDir:    dependencies.AIHomeDir,
		HostHomeDir:  dependencies.HostHomeDir,
		DatabasePath: agyDatabase,
	})
	agySessions, err := webuiagysessionapi.NewHandler(webuiagysessionapi.Dependencies{
		Authorizer: authorizer,
		Manager:    agySessionManager,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 AGY 会话接口失败: %w", err)
	}

	sessionProtocol := dependencies.SessionProtocol
	if sessionProtocol == nil {
		sessionProtocol = sessionprotocol.NewService(sessionprotocol.Dependencies{
			AIHomeDir:   dependencies.AIHomeDir,
			HostHomeDir: dependencies.HostHomeDir,
			CodexServers: func(home string) []sessionprotocol.LocalCodexServerInfo {
				return listLocalCodexServers(home)
			},
		})
	}
	sessionProtocol.SetAGYSessions(agySessionManager)
	if dependencies.TerminalHandler != nil {
		sessionProtocol.SetNativeSessions(liveSessionFunc(dependencies.TerminalHandler.NativeRows))
	} else {
		sessionProtocol.SetNativeSessions(&persistent.TmuxSessionStore{
			AIHomeDir: dependencies.AIHomeDir, Platform: runtime.GOOS, SkipMissingSockets: true,
		})
	}
	sessionProtocolHandler, err := webuisessionprotocolapi.NewHandler(webuisessionprotocolapi.Dependencies{
		Authorizer: authorizer,
		Service:    sessionProtocol,
	})
	if err != nil {
		return nil, fmt.Errorf("创建会话协议介入接口失败: %w", err)
	}

	swapHandler, err := webuiswapapi.NewHandler(webuiswapapi.Dependencies{
		Authorizer: authorizer,
		Manager:    swapctl.New(nil),
	})
	if err != nil {
		return nil, fmt.Errorf("创建交换空间接口失败: %w", err)
	}

	var connectorLauncher webuisshapi.TerminalLauncher
	if dependencies.TerminalHandler != nil {
		connectorLauncher = webuiTerminalLauncherAdapter{handler: dependencies.TerminalHandler}
	}
	connectorAgentTerminal, err := webuisshapi.NewConnectorAgentTerminalHandler(webuisshapi.ConnectorAgentTerminalDependencies{
		Authorizer: authorizer,
		Workspaces: workspaceStore,
		LiveCapabilities: func(workspaceID string) (remoteconnector.Capabilities, bool) {
			status, online := workspaceHub.Status(workspaceID)
			return status.Capabilities, online
		},
		Sessions:      remoteSessionStore,
		Grants:        workspaceStore,
		AccountModels: dependencies.Store.ListAccountModels,
		ServerID: func(ctx context.Context) (string, error) {
			return webuiaccountbrowserapi.ReadServerID(ctx, dependencies.AIHomeDir)
		},
		StopTerminal: dependencies.TerminalHandler.CloseManagedSession,
		AIHomeDir:    dependencies.AIHomeDir,
		SelfBaseURL:  dependencies.SelfBaseURL,
		Launcher:     connectorLauncher,
		Preparer:     dependencies.NativeWorkPreparer,
	})
	if err != nil {
		return nil, fmt.Errorf("创建工作区 Connector Agent 入口失败: %w", err)
	}
	if dependencies.TerminalHandler != nil {
		dependencies.TerminalHandler.SetConnectorTerminalLifecycle(connectorAgentTerminal)
	}
	workspaceConnectors, err := webuiworkspaceconnectorapi.NewHandler(webuiworkspaceconnectorapi.Dependencies{
		Authorizer:            authorizer,
		Store:                 workspaceStore,
		Hub:                   workspaceHub,
		AIHomeDir:             dependencies.AIHomeDir,
		EnableNativeWorkspace: os.Getenv("AIH_ENABLE_NATIVE_WORKSPACE") == "1",
		ServerID: func(ctx context.Context) (string, error) {
			return webuiaccountbrowserapi.ReadServerID(ctx, dependencies.AIHomeDir)
		},
		OnRevoke: connectorAgentTerminal.RetireWorkspaceSessions,
		OnPurge: func(ctx context.Context, workspaceID string) error {
			if remoteSessionStore == nil {
				return nil
			}
			return remoteSessionStore.DeleteByWorkspace(ctx, workspaceID)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建工作区 Connector 接口失败: %w", err)
	}
	remoteSessionUsage := dependencies.Store.QueryRemoteSessionUsage
	remoteSessionUsageBatch := dependencies.Store.QueryRemoteSessionUsageBatch
	remoteSessions, err := webuiremotesessionsapi.NewHandler(webuiremotesessionsapi.Dependencies{
		Authorizer: authorizer, Store: remoteSessionStore, StopConnectorSession: connectorAgentTerminal.StopConnectorSession,
		TerminalStatus: func(termID string) string {
			if dependencies.TerminalHandler == nil {
				return "unavailable"
			}
			for _, snapshot := range dependencies.TerminalHandler.SessionSnapshots() {
				if snapshot.ID == termID {
					return string(snapshot.Status)
				}
			}
			return ""
		},
		StopTerminal: func(termID string) error {
			if dependencies.TerminalHandler == nil {
				return fmt.Errorf("terminal service is unavailable")
			}
			return dependencies.TerminalHandler.KillSession(termID)
		},
		Usage:      remoteSessionUsage,
		UsageBatch: remoteSessionUsageBatch,
	})
	if err != nil {
		return nil, fmt.Errorf("创建远程执行会话接口失败: %w", err)
	}

	serverConfigSource, err := webuiserverconfigapi.OpenSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建 server 配置数据源失败: %w", err)
	}
	serverConfig, err := webuiserverconfigapi.NewHandler(webuiserverconfigapi.Dependencies{
		Authorizer: authorizer,
		Store:      serverConfigSource,
		OnSaved: func(saved webuiserverconfigapi.ConfigView) {
			if dependencies.ProxyPool != nil {
				_ = dependencies.ProxyPool.Update(saved.ProxyURL)
			}
			if dependencies.Upstream429RetryStore != nil {
				dependencies.Upstream429RetryStore.UpdateGlobal(saved.Upstream429Retry)
			}
			// 写路径已做过 dry-run 校验；这里只做原子应用，失败不应改写已保存配置。
			_ = upstreamfailurepolicy.Configure(saved.UpstreamFailurePolicy)
			applyAdmissionConcurrency(saved.Concurrency)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建 server 配置接口失败: %w", err)
	}
	var accountUpstream429Retry http.Handler
	if dependencies.Upstream429RetryStore != nil {
		accountUpstream429Retry, err = webuiaccount429retryapi.NewHandler(webuiaccount429retryapi.Dependencies{
			Authorizer: authorizer,
			AIHomeDir:  dependencies.AIHomeDir,
			Store:      dependencies.Upstream429RetryStore,
		})
		if err != nil {
			return nil, fmt.Errorf("创建账号 429 重试设置接口失败: %w", err)
		}
	}

	accountMCPStore, err := accountmcps.NewStore(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建账号 MCP 设置存储失败: %w", err)
	}
	accountMCPPolicy, err := webuiaccountmcppolicyapi.NewHandler(webuiaccountmcppolicyapi.Dependencies{
		Authorizer: authorizer,
		AIHomeDir:  dependencies.AIHomeDir,
		Store:      accountMCPStore,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号 MCP 设置接口失败: %w", err)
	}
	codexHistoryScopeStore, err := codexhistoryscope.NewStore(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建 Codex 会话范围存储失败: %w", err)
	}
	codexHistoryScope, err := webuicodexhistoryscopeapi.NewHandler(authorizer, codexHistoryScopeStore)
	if err != nil {
		return nil, fmt.Errorf("创建 Codex 会话范围接口失败: %w", err)
	}
	codexAgentsStore, err := codexagents.NewStore(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建 Codex Agents 存储失败: %w", err)
	}
	codexAgents, err := webuicodexagentsapi.NewHandler(webuicodexagentsapi.Dependencies{
		Authorizer: authorizer,
		Store:      codexAgentsStore,
		Ladders:    dependencies.ModelModalities,
		Aliases:    dependencies.ModelAliasDisplay,
		Models:     dependencies.ChatModels,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 Codex Agents 接口失败: %w", err)
	}

	toolkitTargets, err := webuitoolkittargetsapi.NewHandler(webuitoolkittargetsapi.Dependencies{Authorizer: authorizer, Store: sshSource})
	if err != nil {
		return nil, fmt.Errorf("创建 toolkit 执行目标接口失败: %w", err)
	}
	accountConfig, err := webuiaccountconfigapi.NewHandler(webuiaccountconfigapi.Dependencies{
		Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir, Catalog: dependencies.Catalog,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号配置查看接口失败: %w", err)
	}
	modelContext, err := webuimodelcontextapi.NewHandler(webuimodelcontextapi.Dependencies{
		Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir,
		Catalog: dependencies.Catalog, Metadata: dependencies.ModelModalities,
	})
	if err != nil {
		return nil, fmt.Errorf("创建模型上下文接口失败: %w", err)
	}
	// 账号出口绑定：设置存储与运行态解析/切换回滚全部由 Go 承接。
	accountEgress, err := webuiaccountegressapi.NewHandler(webuiaccountegressapi.Dependencies{
		Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir,
		Catalog: dependencies.Catalog, Store: agyegress.NewStore(dependencies.AIHomeDir),
		Runtime: dependencies.EgressManager,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号出口设置接口失败: %w", err)
	}
	controlPlane, err := webuicontrolplaneapi.NewHandler(webuicontrolplaneapi.Dependencies{
		Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir,
		ManagementKey: dependencies.ManagementKey,
	})
	if err != nil {
		return nil, fmt.Errorf("创建控制面接口失败: %w", err)
	}

	controlPlaneBootstrap, err := webuicontrolplanebootstrapapi.NewHandler(webuicontrolplanebootstrapapi.Dependencies{
		Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir, ManagementKey: dependencies.ManagementKey,
	})
	if err != nil {
		return nil, fmt.Errorf("创建控制面引导接口失败: %w", err)
	}

	// 强制恢复调度是可选能力：运行态不提供时不挂载，不阻塞服务启动。
	var restoreScheduling http.Handler
	if restoreRuntime, ok := dependencies.AccountRuntime.(webuirestoreschedulingapi.RuntimeRestorer); ok {
		restoreScheduling, err = webuirestoreschedulingapi.NewHandler(webuirestoreschedulingapi.Dependencies{
			Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir, Runtime: restoreRuntime,
		})
		if err != nil {
			return nil, fmt.Errorf("创建强制恢复调度接口失败: %w", err)
		}
	}
	databasePath, err := appstate.DatabasePath(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("解析 app-state 路径失败: %w", err)
	}
	refTable, _ := accountrefmap.Load(context.Background(), dependencies.AIHomeDir)
	refResolver := accountrefmap.NewResolver(true, refTable)
	accountExport, err := webuiaccountsexportapi.NewHandler(webuiaccountsexportapi.Dependencies{
		Authorizer: authorizer, Overviews: dependencies.Store, Credentials: dependencies.Store, Resolver: refResolver,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号导出接口失败: %w", err)
	}
	modelsRead, err := webuimodelsapi.NewHandler(webuimodelsapi.Dependencies{
		Authorizer: authorizer, Reader: dependencies.Store,
		Settings: modelcatalogsettings.Reader{DatabasePath: databasePath},
		Refs:     refResolver,
		Metadata: dependencies.MetadataResolver,
	})
	if err != nil {
		return nil, fmt.Errorf("创建模型只读投影接口失败: %w", err)
	}
	openaiModelsRead, err := webuiopenaimodelsapi.NewHandler(webuiopenaimodelsapi.Dependencies{
		Authorizer: authorizer, Reader: dependencies.Store,
		Settings:    modelcatalogsettings.Reader{DatabasePath: databasePath},
		AccountRefs: refResolver,
		Metadata:    dependencies.MetadataResolver,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 OpenAI 模型读模型接口失败: %w", err)
	}
	archivedSessions, err := webuiarchivedsessionsapi.NewHandler(webuiarchivedsessionsapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建归档会话接口失败: %w", err)
	}
	setMobile, err := webuimobileaccountapi.NewSetMobileHandler(webuimobileaccountapi.Dependencies{
		Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 Codex App 绑定接口失败: %w", err)
	}
	clearMobile, err := webuimobileaccountapi.NewClearMobileHandler(webuimobileaccountapi.Dependencies{
		Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 Codex App 解绑接口失败: %w", err)
	}
	trustSource, err := webuifstrustapi.OpenSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建可信目录数据源失败: %w", err)
	}
	fsTrust, err := webuifstrustapi.NewHandler(webuifstrustapi.Dependencies{
		Authorizer: authorizer, Store: trustSource,
		AIHomeDir: dependencies.AIHomeDir, HostHomeDir: dependencies.HostHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建可信目录接口失败: %w", err)
	}
	fsAccess, err := webuifsaccessapi.NewHandler(webuifsaccessapi.Dependencies{
		Authorizer: authorizer,
		Env:        webuifile.Env{AIHomeDir: dependencies.AIHomeDir, HostHomeDir: dependencies.HostHomeDir},
		TrustedRoots: func() []webuifile.TrustedRoot {
			roots, _ := trustSource.ReadTrustedRoots(context.Background())
			return roots
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建文件访问预检接口失败: %w", err)
	}
	hooks, err := webuiproviderhooksapi.NewHandler(webuiproviderhooksapi.Dependencies{
		Authorizer: authorizer, Catalog: dependencies.Catalog,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 provider hooks 读模型失败: %w", err)
	}
	installHooks, err := webuiproviderhooksapi.NewInstallHandler(webuiproviderhooksapi.InstallDependencies{
		Authorizer: authorizer, Catalog: dependencies.Catalog, HostHomeDir: dependencies.HostHomeDir,
		AIHomeDir: dependencies.AIHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 provider hooks 安装接口失败: %w", err)
	}
	fsRead, err := webuifsreadapi.NewHandler(webuifsreadapi.Dependencies{
		Authorizer: authorizer,
		Env:        webuifile.Env{AIHomeDir: dependencies.AIHomeDir, HostHomeDir: dependencies.HostHomeDir},
		TrustedRoots: func() []webuifile.TrustedRoot {
			roots, _ := trustSource.ReadTrustedRoots(context.Background())
			return roots
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建文件读取接口失败: %w", err)
	}
	fsTree, err := webuifstreeapi.NewHandler(webuifstreeapi.Dependencies{
		Authorizer:  authorizer,
		HostHomeDir: dependencies.HostHomeDir,
		// 目录树和项目快照必须用同一份已登记根：否则 UI 能列出项目，文件面板却
		// 因登记表为空返回 unknown_project_root。
		ProjectRegistered: func(ctx context.Context, root string) (bool, error) {
			return webuiprojectsapi.RegisteredProjectRoot(ctx, dependencies.HostHomeDir, dependencies.AIHomeDir, root)
		},
		TrustedRoots: func() []webuifile.TrustedRoot {
			roots, _ := trustSource.ReadTrustedRoots(context.Background())
			return roots
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建文件树接口失败: %w", err)
	}
	fsMedia, err := webuifsmediaapi.NewHandler(webuifsmediaapi.Dependencies{
		Authorizer: authorizer,
		Env:        webuifile.Env{AIHomeDir: dependencies.AIHomeDir, HostHomeDir: dependencies.HostHomeDir},
		TrustedRoots: func() []webuifile.TrustedRoot {
			roots, _ := trustSource.ReadTrustedRoots(context.Background())
			return roots
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建媒体预览接口失败: %w", err)
	}
	sshWriteSource, err := webuisshwriteapi.OpenSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建 SSH 写入数据源失败: %w", err)
	}
	sshWrite, err := webuisshwriteapi.NewHandler(webuisshwriteapi.Dependencies{
		Authorizer:  authorizer,
		Store:       sshWriteSource,
		HostHomeDir: dependencies.HostHomeDir,
		OnConnectionsChanged: func(_ context.Context, rawConnections []byte) {
			if dependencies.SSHProbes != nil {
				dependencies.SSHProbes.Invalidate()
			}
			if dependencies.ReverseTunnels != nil {
				_ = dependencies.ReverseTunnels.Reconcile(rawConnections)
			}
			if dependencies.SSHProxies != nil {
				_ = dependencies.SSHProxies.Reconcile(rawConnections)
			}
		},
		OnWorkspacesChanged: func(ctx context.Context) {
			webuiprojectsapi.NotifyWatchers(ctx, dependencies.AIHomeDir)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建 SSH 写入接口失败: %w", err)
	}
	accountStatus, err := webuiaccountstatusapi.NewHandler(webuiaccountstatusapi.Dependencies{
		Authorizer: authorizer, Accounts: dependencies.Store,
		HostGrant: dependencies.AccountHostGrant,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号启停接口失败: %w", err)
	}
	accountUpdate, err := webuiaccountupdateapi.NewHandler(webuiaccountupdateapi.Dependencies{
		Authorizer: authorizer, Accounts: dependencies.Store, Editor: dependencies.CredentialEditor,
		Rows: dependencies.AccountRows,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号编辑接口失败: %w", err)
	}
	// 浏览器编辑入口的 Node→Go ref 翻译：链接表缺失时按恒等（与 Node 同规则）。
	updateRefTable, _ := accountrefmap.Load(context.Background(), dependencies.AIHomeDir)
	updateRefResolver := accountrefmap.NewResolver(true, updateRefTable)
	publicAccountUpdate := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		provider := request.PathValue("provider")
		goRef := updateRefResolver.GoRef(request.PathValue("accountRef"))
		cloned := request.Clone(request.Context())
		cloned.URL.Path = "/v1/management/webui/accounts/" + provider + "/" + goRef + "/update"
		cloned.URL.RawPath = ""
		cloned.SetPathValue("accountRef", goRef)
		accountUpdate.ServeHTTP(response, cloned)
	})
	modelsSettings, err := webuimodelsettingsapi.NewHandler(webuimodelsettingsapi.Dependencies{
		Authorizer: authorizer, Store: modelSettingsStore{store: dependencies.Store},
	})
	if err != nil {
		return nil, fmt.Errorf("创建模型设置写入接口失败: %w", err)
	}
	routingAdapters, err := webuiroutingrulesapi.OpenAdapters(context.Background(), dependencies.AIHomeDir, dependencies.Store)
	if err != nil {
		return nil, fmt.Errorf("创建调度规则写入适配器失败: %w", err)
	}
	runtimeClearer, _ := dependencies.AccountRuntime.(webuiroutingrulesapi.RuntimeBlockClearer)
	routingRules, err := webuiroutingrulesapi.NewHandler(webuiroutingrulesapi.Dependencies{
		Authorizer: authorizer, Accounts: routingAdapters.Accounts,
		Catalog: dependencies.Catalog, Runtime: runtimeClearer,
	})
	if err != nil {
		return nil, fmt.Errorf("创建调度规则接口失败: %w", err)
	}
	accountDelete, err := webuiaccountdeleteapi.NewHandler(webuiaccountdeleteapi.Dependencies{
		Authorizer: authorizer, Deletion: dependencies.AccountDeletion,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号删除接口失败: %w", err)
	}
	publicAccountDelete := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		goRef := updateRefResolver.GoRef(request.PathValue("accountRef"))
		cloned := request.Clone(request.Context())
		cloned.Method = http.MethodDelete
		cloned.URL.Path = "/v1/management/webui/accounts/" + goRef
		cloned.URL.RawPath = ""
		cloned.SetPathValue("accountRef", goRef)
		cloned.URL.RawQuery = request.URL.RawQuery
		accountDelete.ServeHTTP(response, cloned)
	})
	loopbackCapture := oauthloopback.New()
	accountJobs, err := webuiaccountjobsapi.NewHandler(webuiaccountjobsapi.Dependencies{
		Authorizer:     authorizer,
		Jobs:           dependencies.AuthJobs,
		LoginJobs:      dependencies.LoginJobs,
		LoopbackStatus: loopbackCapture.Status,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号作业快照接口失败: %w", err)
	}
	setDefault, err := webuisetdefaultapi.NewHandler(webuisetdefaultapi.BuildDependencies(
		authorizer, dependencies.AIHomeDir, dependencies.Catalog, dependencies.ProviderDefaults,
		buildSetDefaultHostProjection(dependencies.AIHomeDir, dependencies.HostHomeDir),
	))
	if err != nil {
		return nil, fmt.Errorf("创建默认账号接口失败: %w", err)
	}

	// 宿主面只读能力：git / 项目聚合 / slash 命令 / 应用入口 / 工具链环境。
	// 统一以 HostHomeDir 为边界，越界由各包自己拒绝。
	gitRead, err := webuigitapi.NewHandler(webuigitapi.Dependencies{
		Operations: dependencies.WorkspaceOperations,
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir,
		// Git 和项目快照共用同一份已登记根：手动打开/会话所在的 HOME 外项目也要能看变更。
		ProjectPaths: func(ctx context.Context) []string {
			paths, _ := webuiprojectsapi.ListAuthorizedProjectPaths(ctx, dependencies.HostHomeDir, dependencies.AIHomeDir)
			return paths
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建 git 只读接口失败: %w", err)
	}
	projects, err := webuiprojectsapi.NewHandler(webuiprojectsapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir, AiHomeDir: dependencies.AIHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建项目聚合接口失败: %w", err)
	}
	slashCommands, err := webuislashcommandsapi.NewHandler(webuislashcommandsapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 slash 命令接口失败: %w", err)
	}
	appEntries, err := webuiappentriesapi.NewHandler(webuiappentriesapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir,
		AIHomeDir:  dependencies.AIHomeDir,
		Accounts:   hostapps.NewSource(dependencies.AIHomeDir),
		PluginApps: dependencies.PluginHostService,
	})
	if err != nil {
		return nil, fmt.Errorf("创建应用入口探测接口失败: %w", err)
	}
	// 打开应用：契约、启动计划、资格/出口校验与进程生命周期全部在 Go 原生执行器里，
	// 不再回环调用 Node 的 /v0/internal/accounts/launch-app。
	openAppLauncher := newWebUIOpenAppLauncher(dependencies)
	openApp, err := webuiopenappapi.NewHandler(webuiopenappapi.Dependencies{
		Authorizer: authorizer, Accounts: dependencies.Store,
		AIHomeDir: dependencies.AIHomeDir, HostHomeDir: dependencies.HostHomeDir,
		Launcher: openAppLauncher,
	})
	if err != nil {
		return nil, fmt.Errorf("创建打开应用接口失败: %w", err)
	}
	// 运行环境：探测、计划、执行与作业状态机都在 Go。
	toolkitEnvironmentActions, err := webuitoolkitenvapi.NewHandler(webuitoolkitenvapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir, AIHomeDir: dependencies.AIHomeDir,
		Executor: hostexec.Executor{}, Transports: dependencies.WorkspaceSSH,
	})
	if err != nil {
		return nil, fmt.Errorf("创建运行环境操作接口失败: %w", err)
	}
	sessionMessages, err := webuisessionmessagesapi.NewHandler(webuisessionmessagesapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir, AIHomeDir: dependencies.AIHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建会话消息接口失败: %w", err)
	}
	sessionPreviews, err := webuisessionpreviewsapi.NewHandler(webuisessionpreviewsapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir, AIHomeDir: dependencies.AIHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建会话预览接口失败: %w", err)
	}
	sessionEvents, err := webuisessioneventsapi.NewHandler(webuisessioneventsapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir, AIHomeDir: dependencies.AIHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建会话事件接口失败: %w", err)
	}

	managementKeySource, err := webuimanagementkeyapi.OpenSource(dependencies.AIHomeDir)
	if err != nil {
		return nil, fmt.Errorf("创建管理密钥数据源失败: %w", err)
	}
	managementKey, err := webuimanagementkeyapi.NewHandler(webuimanagementkeyapi.Dependencies{
		Authorizer: authorizer, Store: managementKeySource, OnRotated: dependencies.ManagementKeyRotated,
	})
	if err != nil {
		return nil, fmt.Errorf("创建管理密钥轮换接口失败: %w", err)
	}
	// 模型目录刷新：Go 侧按账号扇出，Provider 适配器由各自的模型发现模块注册。
	// 这里不按 Provider 写分支——模型目录响应保持 OpenAI 兼容形状，
	// 但不是 Provider 范围。依赖缺失时保持 nil，写接口返回 501。
	modelCatalogRefresher := newWebUIModelCatalogRefresher(
		dependencies.Store,
		dependencies.ModelRefresher,
		time.Now,
	)
	openaiModelsWrite, err := webuiopenaimodelswriteapi.NewHandler(webuiopenaimodelswriteapi.Dependencies{
		Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir,
		Store:     modelSettingsStore{store: dependencies.Store},
		Catalog:   dependencies.Store,
		Refresher: modelCatalogRefresher,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 OpenAI 模型写入接口失败: %w", err)
	}

	toolAppSettings, err := webuitoolappsettingswriteapi.NewHandler(webuitoolappsettingswriteapi.Dependencies{
		Authorizer: authorizer, Providers: dependencies.Catalog, AIHomeDir: dependencies.AIHomeDir,
		HostHomeDir: dependencies.HostHomeDir,
	})
	if err != nil {
		return nil, fmt.Errorf("创建工具应用设置写入接口失败: %w", err)
	}
	sessionsList, err := webuisessionslistapi.NewHandler(webuisessionslistapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir, AIHomeDir: dependencies.AIHomeDir,
		Index: dependencies.Store,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号会话列表接口失败: %w", err)
	}
	sessionsLifecycle, err := webuisessionslifecycleapi.NewHandler(webuisessionslifecycleapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir, AIHomeDir: dependencies.AIHomeDir,
		Codex: buildCodexLifecycleDialer(dependencies.HostHomeDir),
	})
	if err != nil {
		return nil, fmt.Errorf("创建会话生命周期接口失败: %w", err)
	}
	reauthStarter, err := webuiaccountreauthapi.NewAccountAuthStarter(dependencies.AuthJobs)
	if err != nil {
		return nil, fmt.Errorf("创建重新认证作业启动器失败: %w", err)
	}
	reauth, err := webuiaccountreauthapi.NewHandler(webuiaccountreauthapi.Dependencies{
		Authorizer: authorizer, AIHomeDir: dependencies.AIHomeDir,
		Accounts: dependencies.Store, Jobs: reauthStarter,
		LoginJobs:       dependencies.LoginJobs,
		LoopbackCapture: loopbackCapture,
	})
	if err != nil {
		return nil, fmt.Errorf("创建重新认证接口失败: %w", err)
	}
	publicAccountReauth := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		goRef := updateRefResolver.GoRef(request.PathValue("accountRef"))
		cloned := request.Clone(request.Context())
		cloned.URL.Path = "/v1/management/webui/accounts/" + request.PathValue("provider") + "/" + goRef + "/reauth"
		cloned.URL.RawPath = ""
		cloned.SetPathValue("accountRef", goRef)
		reauth.ServeHTTP(response, cloned)
	})
	// 新增账号作业：作业引擎与重新认证共用 application/accountauth，本切片只把
	// 开始/查询/回调/取消/安装确认/本机导入六条路径的权威入口搬到 Go。
	addJobs, err := webuiaccountaddapi.NewAccountAuthJobs(dependencies.AuthJobs)
	if err != nil {
		return nil, fmt.Errorf("创建新增账号作业适配器失败: %w", err)
	}
	accountAdd, err := webuiaccountaddapi.NewHandler(webuiaccountaddapi.Dependencies{
		Authorizer:      authorizer,
		Jobs:            addJobs,
		LoginJobs:       dependencies.LoginJobs,
		LocalImporter:   NewAccountJobLocalImporter(dependencies),
		LoopbackCapture: loopbackCapture,
	})
	if err != nil {
		return nil, fmt.Errorf("创建新增账号作业接口失败: %w", err)
	}
	staticAddAccount, staticErr := newStaticAccountHandler(dependencies)
	if staticErr != nil {
		return nil, fmt.Errorf("创建静态账号入库处理器失败: %w", staticErr)
	}

	// 认证来源链：installable 由 Go 按 Provider 合同的安装声明判定；alreadyImported 需要
	// 两侧身份指纹，端口在这里接到账号存储与官方 artifact 读取器上（见同目录
	// webuiproviderauthsources_ports.go）；插件账号来源直接查询 Go pluginhost.Service。
	authSources, err := webuiproviderauthsourcesapi.NewHandler(webuiproviderauthsourcesapi.Dependencies{
		Authorizer: authorizer, HostHomeDir: dependencies.HostHomeDir, AIHomeDir: dependencies.AIHomeDir,
		ExistingIdentities:  providerAuthIdentities(dependencies.Store),
		LocalSourceIdentity: providerLocalAuthIdentity(dependencies.HostHomeDir),
		PluginSources: func(ctx context.Context, provider string) ([]webuiproviderauthsourcesapi.PluginSource, error) {
			return collectProviderPluginAuthSources(ctx, dependencies.PluginHostService, provider)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建 Provider 授权来源接口失败: %w", err)
	}

	// 账号活动：由 Go 管理任务状态、校验与限流，执行交给原生活动执行器。
	activityLister, activityErr := accountactivityadapter.NewCredentialAccountLister(dependencies.AIHomeDir)
	if activityErr != nil {
		return nil, fmt.Errorf("创建账号活动账号来源失败: %w", activityErr)
	}
	opsHub := taskhub.NewHub()
	activityService, activityErr := accountactivityadapter.NewService(accountactivityadapter.ServiceDependencies{
		Catalog:  activityCatalogFor(dependencies),
		Accounts: activityLister,
		Executor: newNativeActivityExecutor(dependencies),
		Jobs:     accountactivityadapter.NewJobManager(time.Now, taskhub.AccountActivityChangedHandler(opsHub)),
		Now:      time.Now,
	})
	if activityErr != nil {
		return nil, fmt.Errorf("创建账号活动服务失败: %w", activityErr)
	}
	accountActivity, activityErr := webuiaccountactivityapi.NewHandler(webuiaccountactivityapi.Dependencies{
		Authorizer: authorizer,
		Service:    activityService,
	})
	if activityErr != nil {
		return nil, fmt.Errorf("创建账号活动接口失败: %w", activityErr)
	}

	// 账号实时视图：Go 装配快照、计算增量并提供 SSE。
	accountLive, liveErr := webuiaccountliveapi.NewHandler(webuiaccountliveapi.Dependencies{
		Authorizer:      authorizer,
		Rows:            dependencies.AccountRows,
		Runtime:         accountRuntimeSnapshotter(dependencies.AccountRuntime),
		States:          dependencies.Store,
		TokenUsage:      dependencies.Store,
		Catalog:         dependencies.Catalog,
		ActivityCatalog: activityService.Catalog(),
		AIHomeDir:       dependencies.AIHomeDir,
	})
	if liveErr != nil {
		return nil, fmt.Errorf("创建账号实时视图接口失败: %w", liveErr)
	}
	if dependencies.PluginHostService != nil {
		dependencies.PluginHostService.Runtime().AddRuntimeChangeListener(accountLive.RefreshActivityCapabilities)
	}
	if dependencies.TokenEvents != nil {
		dependencies.TokenEvents.SetPublisher(accountLive.Publish)
	}
	// 编辑成功后的响应必须用 live 行：局部读模型的零值会在前端 merge 时覆盖派生字段。
	accountUpdate.SetLiveRows(accountLive)
	// 账号导入作业：状态机、上传解码、文档解析与逐条导入都在 Go。事件走同一条
	// 账号 watch 流（import-job 帧）。
	accountImport, importErr := webuiaccountimportapi.NewHandler(webuiaccountimportapi.Dependencies{
		Authorizer: authorizer,
		Importer:   dependencies.AccountsHandler,
		Publisher:  accountLive,
	})
	if importErr != nil {
		return nil, fmt.Errorf("创建账号导入作业接口失败: %w", importErr)
	}

	// 账号发现：路由/鉴权/契约/扫描与写入全部在 Go 原生完成（详见 hostdetect.NewNativeDetector）。
	accountDetect, detectErr := webuiaccountdetectapi.NewHandler(webuiaccountdetectapi.Dependencies{
		Authorizer: authorizer,
		Detector: hostdetect.NewNativeDetector(hostdetect.NativeDetectorOptions{
			AIHomeDir:     dependencies.AIHomeDir,
			HostHomeDir:   dependencies.HostHomeDir,
			Store:         dependencies.Store,
			Catalog:       dependencies.Catalog,
			Importer:      dependencies.AccountImporter,
			ManagementKey: dependencies.ManagementKey,
			ClientKey:     dependencies.ClientKey,
		}),
	})
	if detectErr != nil {
		return nil, fmt.Errorf("创建账号发现接口失败: %w", detectErr)
	}

	routes := []webuiRoute{
		// 浏览器实时通道（watch / snapshot）由 router 统一派生 /v0 别名。
		{Pattern: "GET " + webuiaccountliveapi.Path, Handler: accountLive},
		// 浏览器账号列表（全量）：直接走 Go 的实时列表端点。
		{Pattern: "GET /v0/webui/accounts", Handler: webuiaccountliveapi.NewPublicLiveAlias(accountLive)},
		{Pattern: "GET /v0/webui/accounts/live", Handler: webuiaccountliveapi.NewPublicLiveAlias(accountLive)},
		{Pattern: "POST " + webuiaccountliveapi.SnapshotPath, Handler: accountLive},
		// 宿主注入实时事件（token-consumed / account-activity）到同一条 watch 流。
		{Pattern: "GET " + webuiaccountliveapi.LivePath, Handler: http.HandlerFunc(accountLive.ServeLiveHTTP)},
		// 浏览器入口：账号发现与导出都由 router 统一派生公开别名。
		{Pattern: "POST " + webuiaccountdetectapi.Path, Handler: accountDetect},
		{Pattern: "GET " + webuiaccountsexportapi.Path, Handler: accountExport},
		{Pattern: "GET " + webuimodelsapi.Path, Handler: modelsRead},
		{Pattern: "PUT " + webuimodelsettingsapi.Path, Handler: modelsSettings},
		{Pattern: "POST " + webuimodelsettingsapi.Path, Handler: modelsSettings},
		{Pattern: "GET " + webuiopenaimodelsapi.Path, Handler: openaiModelsRead},
		// 浏览器数据面（/v0/webui/models*）由 router 从规范管理路由自动派生，
		// 旧 /v0/webui/openai-models* 兼容别名由 buildWebUIModelsRulesRoutes 承接；
		// 这里保留只读管理契约，避免方法落到错处理器。
		{Pattern: "GET " + webuiarchivedsessionsapi.Path, Handler: archivedSessions},
		{Pattern: "POST " + webuimobileaccountapi.SetMobilePath, Handler: setMobile},
		{Pattern: "POST " + webuimobileaccountapi.ClearMobilePath, Handler: clearMobile},
		{Pattern: "GET " + webuitoolsettingsapi.Path + "/{appId}/settings", Handler: toolSettings},
		// 旧 Node 公开路径兼容：浏览器仍会请求 /v0/webui/toolkit/apps/*/settings。
		// 与 tool-apps 是同一份能力，只做前缀重写，不复制处理器。
		{Pattern: "GET /v0/webui/toolkit/apps/{appId}/settings", Handler: webuipublicalias.Rewrite("/v0/webui/toolkit/apps", webuitoolsettingsapi.Path, toolSettings), SkipPublicAlias: true},
		{Pattern: "PUT /v0/webui/toolkit/apps/{appId}/settings", Handler: webuipublicalias.Rewrite("/v0/webui/toolkit/apps", webuitoolappsettingswriteapi.Path, toolAppSettings), SkipPublicAlias: true},
		// 公开入口（quota-reset-events / reset-history）与 activity jobs 的模式
		// 互不更具体，统一交给 publicAccountsDispatcher；这里关闭自动别名，
		// 避免 ServeMux 启动期 panic。
		{Pattern: "GET " + webuiquotaresetapi.Path + "/{provider}/{accountRef}/quota-reset-events", Handler: quotaReset, SkipPublicAlias: true},
		{Pattern: "GET " + publicAccountsPrefix + "/", Handler: newPublicAccountsDispatcher(quotaReset, accountActivity, accountImport)},
		{Pattern: "GET " + webuialiaspoolapi.Path + "/{provider}/{accountRef}/alias-pool", Handler: aliasPool},
		{Pattern: "POST " + webuialiaspoolapi.Path + "/{provider}/{accountRef}/alias-pool", Handler: aliasPool},
		// 浏览器数据面：同一处理器 + 前缀重写。
		{Pattern: "GET " + webuialiaspoolapi.PublicAccountPrefix + "/{provider}/{accountRef}/alias-pool", Handler: webuialiaspoolapi.NewPublicAlias(aliasPool)},
		{Pattern: "POST " + webuialiaspoolapi.PublicAccountPrefix + "/{provider}/{accountRef}/alias-pool", Handler: webuialiaspoolapi.NewPublicAlias(aliasPool)},
		{Pattern: "GET " + webuichatpasteapi.Path, Handler: chatPaste},
		{Pattern: "POST " + webuichatpasteapi.Path, Handler: chatPaste},
		// 浏览器数据面。
		{Pattern: "GET " + webuichatpasteapi.PublicPath, Handler: webuichatpasteapi.NewPublicAlias(chatPaste)},
		{Pattern: "POST " + webuichatpasteapi.PublicPath, Handler: webuichatpasteapi.NewPublicAlias(chatPaste)},
		{Pattern: "GET " + webuiusageconfigapi.Path, Handler: usageConfig},
		{Pattern: "POST " + webuiusageconfigapi.Path, Handler: usageConfig},
		{Pattern: "GET " + webuiclaudepreflightapi.Path, Handler: claudePreflight},
		{Pattern: "POST " + webuiclaudepreflightapi.Path, Handler: claudePreflight},
		{Pattern: "POST " + webuiclaudepreflightapi.ProbePath, Handler: claudePreflight},
		{Pattern: "GET " + webuiremotetargetsapi.Path, Handler: remoteTargets},
		{Pattern: "GET " + webuiremotetargetsapi.ResolvePath, Handler: remoteTargets},
		{Pattern: "GET " + webuiremotetargetsapi.DoctorPath, Handler: remoteTargets},
		{Pattern: "GET " + webuicollaborationapi.RoomsPath, Handler: collaborationHandler},
		{Pattern: "GET " + webuicollaborationapi.TopologyPath, Handler: collaborationHandler},
		{Pattern: "GET " + webuicollaborationapi.MessagesPath, Handler: collaborationHandler},
		{Pattern: "POST " + webuicollaborationapi.AckPath, Handler: collaborationHandler},
		{Pattern: "GET " + webuisessionprotocolapi.TargetPath, Handler: sessionProtocolHandler},
		{Pattern: "POST " + webuisessionprotocolapi.TargetSendPath, Handler: sessionProtocolHandler},
		{Pattern: "GET " + webuiagysessionapi.Path, Handler: agySessions, SkipPublicAlias: true},
		{Pattern: "POST " + webuiagysessionapi.Path, Handler: agySessions, SkipPublicAlias: true},
		{Pattern: "GET " + webuiagysessionapi.DetailPath, Handler: agySessions, SkipPublicAlias: true},
		{Pattern: "DELETE " + webuiagysessionapi.DetailPath, Handler: agySessions, SkipPublicAlias: true},
		{Pattern: "POST " + webuiagysessionapi.MessagePath, Handler: agySessions, SkipPublicAlias: true},
		{Pattern: "GET " + webuiagysessionapi.EventPath, Handler: agySessions, SkipPublicAlias: true},
		{Pattern: "POST " + webuiagysessionapi.ClosePath, Handler: agySessions, SkipPublicAlias: true},
		{Pattern: "POST " + webuiagysessionapi.ResumePath, Handler: agySessions, SkipPublicAlias: true},
		{Pattern: "GET " + webuiswapapi.Path, Handler: swapHandler, SkipPublicAlias: true},
		{Pattern: "POST " + webuiswapapi.Path, Handler: swapHandler, SkipPublicAlias: true},
		{Pattern: "DELETE " + webuiswapapi.Path, Handler: swapHandler, SkipPublicAlias: true},
		// WebUI 客户端走受控的 /v0 命名空间（axios 基址），与管理 API 同一处理器。
		{Pattern: "GET /v0/webui/system/swap", Handler: swapHandler},
		{Pattern: "POST /v0/webui/system/swap", Handler: swapHandler},
		{Pattern: "DELETE /v0/webui/system/swap", Handler: swapHandler},
		{Pattern: "GET " + webuiworkspaceconnectorapi.Path, Handler: workspaceConnectors},
		{Pattern: "POST " + webuiworkspaceconnectorapi.EnrollmentsPath, Handler: workspaceConnectors},
		{Pattern: "GET " + webuiworkspaceconnectorapi.ConnectPath, Handler: workspaceConnectors, SkipPublicAlias: true},
		{Pattern: "DELETE " + webuiworkspaceconnectorapi.WorkspacePath, Handler: workspaceConnectors},
		{Pattern: "GET " + webuiworkspaceconnectorapi.EntriesPath, Handler: workspaceConnectors},
		{Pattern: "POST " + webuiworkspaceconnectorapi.RPCPath, Handler: workspaceConnectors},
		{Pattern: "GET " + webuiworkspaceconnectorapi.ApprovalsPath, Handler: workspaceConnectors},
		{Pattern: "POST " + webuiworkspaceconnectorapi.ApprovalsPath, Handler: workspaceConnectors},
		{Pattern: "GET " + webuiworkspaceconnectorapi.ConflictsPath, Handler: workspaceConnectors},
		{Pattern: "DELETE " + webuiworkspaceconnectorapi.ConflictsPath, Handler: workspaceConnectors},
		{Pattern: "POST " + remoteconnector.MirrorPath, Handler: workspaceConnectors},
		{Pattern: "POST " + remoteconnector.MirrorSyncPath, Handler: workspaceConnectors},
		{Pattern: "DELETE " + remoteconnector.MirrorItemPath, Handler: workspaceConnectors},
		{Pattern: "GET " + webuiremotesessionsapi.Path, Handler: remoteSessions},
		{Pattern: "GET " + webuiremotesessionsapi.DetailPath, Handler: remoteSessions},
		{Pattern: "POST " + webuiremotesessionsapi.StopPath, Handler: remoteSessions},
		{Pattern: "POST " + webuiworkspaceconnectorapi.ToolPath, Handler: workspaceConnectors, SkipPublicAlias: true},
		{Pattern: "POST " + remoteconnector.AgentTerminalPath, Handler: connectorAgentTerminal},
		{Pattern: "POST " + remoteconnector.AgentTerminalPath + "/bridge", Handler: connectorAgentTerminal},
		{Pattern: "GET " + proxyleaseapi.CandidatesPath, Handler: proxyAPI},
		{Pattern: "POST " + proxyleaseapi.LeasesPath, Handler: proxyAPI},
		{Pattern: "POST " + proxyleaseapi.InspectPath, Handler: proxyAPI},
		{Pattern: "POST " + proxyleaseapi.OutcomePath, Handler: proxyAPI},
		{Pattern: "DELETE " + proxyleaseapi.LeasesPath + "/{id}", Handler: proxyAPI},
		{Pattern: "POST " + proxyleaseapi.LeasesPath + "/{id}/renew", Handler: proxyAPI},
		{Pattern: "GET " + proxyleaseapi.LeasesPath + "/{id}/connect", Handler: proxyAPI},
		{Pattern: "GET /v1/management/webui/proxy-candidates", Handler: proxyAPI},
		{Pattern: "GET " + webuiserverconfigapi.Path, Handler: serverConfig},
		{Pattern: "POST " + webuiserverconfigapi.Path, Handler: serverConfig},
		{Pattern: "GET " + webuiserverconfigapi.SecretsPath, Handler: http.HandlerFunc(serverConfig.ServeSecrets)},
		{Pattern: "GET " + webuitoolkittargetsapi.Path, Handler: toolkitTargets},
		{Pattern: "GET " + webuiaccountconfigapi.Path + "/{provider}/{accountRef}/config-files", Handler: accountConfig},
		{Pattern: "GET " + webuimodelcontextapi.Path + "/{provider}/{accountRef}/model-context", Handler: modelContext},
		{Pattern: "POST " + webuimodelcontextapi.Path + "/{provider}/{accountRef}/model-context", Handler: modelContext},
		{Pattern: "DELETE " + webuimodelcontextapi.Path + "/{provider}/{accountRef}/model-context", Handler: modelContext},
		{Pattern: "POST " + webuimodelcontextapi.Path + "/{provider}/model-context/bulk", Handler: http.HandlerFunc(modelContext.ServeBulkHTTP)},
		{Pattern: "GET " + webuiaccountegressapi.Path + "/{provider}/{accountRef}/egress", Handler: accountEgress},
		{Pattern: "POST " + webuiaccountegressapi.Path + "/{provider}/{accountRef}/egress", Handler: accountEgress},
		// 浏览器数据面（bootstrap/endpoints/profiles）由 router 统一派生。
		{Pattern: "GET " + webuicontrolplaneapi.Path + "/profiles", Handler: controlPlane},
		{Pattern: "POST " + webuicontrolplaneapi.Path + "/profiles", Handler: controlPlane},
		{Pattern: "POST " + webuicontrolplaneapi.Path + "/profiles/active", Handler: controlPlane},
		{Pattern: "DELETE " + webuicontrolplaneapi.Path + "/profiles/{profileId}", Handler: controlPlane},
		{Pattern: "DELETE " + webuicontrolplaneapi.Path + "/profiles/{profileId}/routes/{routeId}", Handler: controlPlane},
		{Pattern: "GET " + webuicontrolplaneapi.Path + "/endpoints", Handler: controlPlane},
		{Pattern: "POST " + webuifstrustapi.TrustPath, Handler: fsTrust},
		{Pattern: "GET " + webuifsaccessapi.Path, Handler: fsAccess},
		{Pattern: "GET " + webuiproviderhooksapi.Path, Handler: hooks},
		{Pattern: "POST " + webuiproviderhooksapi.InstallPath, Handler: installHooks},
		{Pattern: "GET " + webuifsreadapi.Path, Handler: fsRead},
		{Pattern: "GET " + webuifstreeapi.Path, Handler: fsTree},
		{Pattern: "GET " + webuifsmediaapi.Path, Handler: fsMedia},
		{Pattern: "POST " + webuisshwriteapi.CollectionPath, Handler: sshWrite},
		{Pattern: "PUT " + webuisshwriteapi.ItemPath, Handler: sshWrite},
		{Pattern: "DELETE " + webuisshwriteapi.ItemPath, Handler: sshWrite},
		{Pattern: "POST " + webuiaccountimportapi.Path, Handler: accountImport},
		{Pattern: "GET " + webuiaccountimportapi.Path + webuiaccountimportapi.JobsSuffix, Handler: accountImport},
		// 浏览器数据面：导入作业（公开路径多 accounts/ 段，目标少 accounts 段）。
		{Pattern: "POST /v0/webui/accounts/import", Handler: webuipublicalias.Rewrite("/v0/webui/accounts/import", "/v1/management/webui/account-import", accountImport)},

		{Pattern: "POST " + webuiaccountstatusapi.Path + webuiaccountstatusapi.RouteSuffix, Handler: accountStatus},
		{Pattern: "DELETE " + webuiaccountdeleteapi.Path + webuiaccountdeleteapi.DeleteSuffix, Handler: accountDelete},
		accountDeletionRecoveryRoute(dependencies),
		// 账号授权作业快照：新前缀避开 /accounts/{provider}/{accountRef}/<action> 的模式冲突。
		{Pattern: "GET " + webuiaccountjobsapi.Path + "/{jobId}", Handler: accountJobs},
		{Pattern: "GET /v0/webui/account-jobs/{jobId}", Handler: webuipublicalias.Rewrite("/v0/webui/account-jobs", webuiaccountjobsapi.Path, accountJobs)},
		// 作业动作：取消/回调/安装/本机导入（公开前缀 → account-add/jobs）。
		{Pattern: "POST /v0/webui/account-jobs/{jobId}/cancel", Handler: webuipublicalias.Rewrite("/v0/webui/account-jobs", "/v1/management/webui/account-add/jobs", accountAdd)},
		{Pattern: "POST /v0/webui/account-jobs/{jobId}/callback", Handler: webuipublicalias.Rewrite("/v0/webui/account-jobs", "/v1/management/webui/account-add/jobs", accountAdd)},
		{Pattern: "POST /v0/webui/account-jobs/{jobId}/install", Handler: webuipublicalias.Rewrite("/v0/webui/account-jobs", "/v1/management/webui/account-add/jobs", accountAdd)},
		{Pattern: "POST /v0/webui/account-jobs/{jobId}/local-import", Handler: webuipublicalias.Rewrite("/v0/webui/account-jobs", "/v1/management/webui/account-add/jobs", accountAdd)},

		{Pattern: "POST " + webuiaccountupdateapi.UpdatePath, Handler: accountUpdate},
		// 浏览器数据面：编辑入口（ref 先翻译成 Go ref）。
		{Pattern: "POST /v0/webui/accounts/{provider}/{accountRef}/update", Handler: publicAccountUpdate},
		// 浏览器使用 DELETE；保留已有 POST 别名，二者复用 Go 删除用例。
		{Pattern: "DELETE /v0/webui/accounts/{provider}/{accountRef}", Handler: publicAccountDelete},
		{Pattern: "POST /v0/webui/accounts/{provider}/{accountRef}", Handler: publicAccountDelete},
		{Pattern: "POST " + webuiroutingrulesapi.Path, Handler: routingRules},
		{Pattern: "POST " + webuisetdefaultapi.Path + webuisetdefaultapi.SetDefaultRouteSuffix, Handler: setDefault},
		{Pattern: "POST " + webuisetdefaultapi.Path + webuisetdefaultapi.ClearDefaultRouteSuffix, Handler: setDefault},
		{Pattern: "GET " + webuigitapi.Path + webuigitapi.SummarySuffix, Handler: gitRead},
		{Pattern: "GET " + webuigitapi.Path + webuigitapi.DiffSuffix, Handler: gitRead},
		{Pattern: "GET " + webuiprojectsapi.Path, Handler: projects},
		{Pattern: "GET " + webuiprojectsapi.SessionsPath, Handler: projects},
		{Pattern: "GET " + webuiprojectsapi.WatchPath, Handler: projects},
		{Pattern: "POST " + webuiprojectsapi.SnapshotPath, Handler: projects},
		{Pattern: "GET " + webuisessionmessagesapi.Path, Handler: sessionMessages},
		{Pattern: "GET " + webuisessioneventsapi.Path, Handler: sessionEvents},
		{Pattern: "GET " + webuislashcommandsapi.Path, Handler: slashCommands},
		{Pattern: "GET " + webuiappentriesapi.Path, Handler: appEntries},

		{Pattern: "POST " + webuiopenappapi.Path + webuiopenappapi.OpenAppSuffix, Handler: openApp},
		{Pattern: "GET " + webuitoolkitenvapi.Path, Handler: toolkitEnvironmentActions},
		{Pattern: "GET " + webuitoolkitenvapi.GuidePath, Handler: toolkitEnvironmentActions},
		{Pattern: "POST " + webuitoolkitenvapi.PlanPath, Handler: toolkitEnvironmentActions},
		{Pattern: "POST " + webuitoolkitenvapi.ExecutePath, Handler: toolkitEnvironmentActions},
		{Pattern: "GET " + webuitoolkitenvapi.JobsPath, Handler: toolkitEnvironmentActions},
		{Pattern: "GET " + webuitoolkitenvapi.JobsWatchPath, Handler: toolkitEnvironmentActions},
		{Pattern: "GET " + webuitoolkitenvapi.JobPath, Handler: toolkitEnvironmentActions},
		{Pattern: "GET " + webuitoolkitenvapi.JobWatchPath, Handler: toolkitEnvironmentActions},
		{Pattern: "POST " + webuitoolkitenvapi.JobCancelPath, Handler: toolkitEnvironmentActions},
		{Pattern: "POST " + webuisessionpreviewsapi.Path, Handler: sessionPreviews},
		{Pattern: "POST " + webuimanagementkeyapi.Path, Handler: managementKey},
		{Pattern: "POST " + webuiopenaimodelswriteapi.RefreshPath, Handler: openaiModelsWrite},
		{Pattern: "POST " + webuiopenaimodelswriteapi.DeletePath, Handler: openaiModelsWrite},
		{Pattern: "PUT " + webuitoolappsettingswriteapi.Path + webuitoolappsettingswriteapi.SettingsSuffix, Handler: toolAppSettings},
		{Pattern: "GET " + webuisessionslistapi.Path + "/{provider}/{accountRef}", Handler: sessionsList},
		{Pattern: "GET " + webuisessionslifecycleapi.LifecycleCapabilitiesPath, Handler: sessionsLifecycle},
		{Pattern: "POST " + webuisessionslifecycleapi.ArchivePath, Handler: sessionsLifecycle},
		{Pattern: "POST " + webuiaccountreauthapi.Path + webuiaccountreauthapi.ReauthSuffix, Handler: reauth},
		// 浏览器重新认证入口（ref 先翻译成 Go ref）。
		{Pattern: "POST /v0/webui/accounts/{provider}/{accountRef}/reauth", Handler: publicAccountReauth},
		{Pattern: "POST " + webuiaccountaddapi.Path, Handler: accountAdd},
		// 浏览器新增账号入口：按 authMode 分流到 OAuth 作业或静态入库。
		{Pattern: "POST /v0/webui/accounts/add", Handler: newPublicAddAccountHandler(accountAdd, webuiaccountaddapi.Path, staticAddAccount)},
		{Pattern: "GET " + webuiaccountaddapi.Path + webuiaccountaddapi.JobsSuffix, Handler: accountAdd},
		{Pattern: "POST " + webuiaccountaddapi.Path + webuiaccountaddapi.CallbackSuffix, Handler: accountAdd},
		{Pattern: "POST " + webuiaccountaddapi.Path + webuiaccountaddapi.CodeSuffix, Handler: accountAdd},
		{Pattern: "POST " + webuiaccountaddapi.Path + webuiaccountaddapi.CancelSuffix, Handler: accountAdd},
		{Pattern: "POST " + webuiaccountaddapi.Path + webuiaccountaddapi.LocalImportSuffix, Handler: accountAdd},
		{Pattern: "POST " + webuiaccountaddapi.Path + webuiaccountaddapi.InstallSuffix, Handler: accountAdd},
		{Pattern: "GET " + webuicontrolplanebootstrapapi.Path, Handler: controlPlaneBootstrap},
		{Pattern: "GET " + webuiproviderauthsourcesapi.Path, Handler: authSources},
		{Pattern: "POST " + webuiaccountactivityapi.RunPath, Handler: accountActivity},
		{Pattern: "POST " + webuiaccountactivityapi.ProbePath, Handler: accountActivity},
		{Pattern: "GET " + webuiaccountactivityapi.JobsPath, Handler: accountActivity},
		{Pattern: "GET " + webuiaccountactivityapi.ParamsPath, Handler: accountActivity},
		// 浏览器数据面：Node 的 accounts/activity/* 对应 Go 的 account-activity/*（前缀不同名）。
		// jobs/{jobId} 暂不能注册：与 /accounts/{provider}/{accountRef}/quota-reset-events
		// 是互不更具体的 ServeMux 模式，需要独立的账号路径分发器。
		{Pattern: "GET /v0/webui/accounts/activity/params", Handler: webuipublicalias.Rewrite("/v0/webui/accounts/activity", "/v1/management/webui/account-activity", accountActivity)},
		{Pattern: "POST /v0/webui/accounts/activity/run", Handler: webuipublicalias.Rewrite("/v0/webui/accounts/activity", "/v1/management/webui/account-activity", accountActivity)},
		{Pattern: "POST /v0/webui/accounts/activity/probe", Handler: webuipublicalias.Rewrite("/v0/webui/accounts/activity", "/v1/management/webui/account-activity", accountActivity)},
		{Pattern: "POST " + webuiaccountactivityapi.AccountActionPath, Handler: accountActivity},
	}
	if accountUpstream429Retry != nil {
		routes = append(routes,
			webuiRoute{
				Pattern: "GET " + webuiaccount429retryapi.Path + "/{provider}/{accountRef}" + webuiaccount429retryapi.RouteSuffix,
				Handler: accountUpstream429Retry,
			},
			webuiRoute{
				Pattern: "POST " + webuiaccount429retryapi.Path + "/{provider}/{accountRef}" + webuiaccount429retryapi.RouteSuffix,
				Handler: accountUpstream429Retry,
			},
		)
	}
	routes = append(routes,
		webuiRoute{
			Pattern: "GET " + webuiaccountmcppolicyapi.Path + "/{provider}/{accountRef}" + webuiaccountmcppolicyapi.RouteSuffix,
			Handler: accountMCPPolicy,
		},
		webuiRoute{
			Pattern: "POST " + webuiaccountmcppolicyapi.Path + "/{provider}/{accountRef}" + webuiaccountmcppolicyapi.RouteSuffix,
			Handler: accountMCPPolicy,
		},
		webuiRoute{
			Pattern: "GET " + webuicodexhistoryscopeapi.AccountPath + "/{provider}/{accountRef}" + webuicodexhistoryscopeapi.AccountRouteSuffix,
			Handler: http.HandlerFunc(codexHistoryScope.ServeAccount),
		},
		webuiRoute{
			Pattern: "POST " + webuicodexhistoryscopeapi.AccountPath + "/{provider}/{accountRef}" + webuicodexhistoryscopeapi.AccountRouteSuffix,
			Handler: http.HandlerFunc(codexHistoryScope.ServeAccount),
		},
		webuiRoute{Pattern: "GET " + webuicodexhistoryscopeapi.GlobalPath, Handler: http.HandlerFunc(codexHistoryScope.ServeGlobal)},
		webuiRoute{Pattern: "POST " + webuicodexhistoryscopeapi.GlobalPath, Handler: http.HandlerFunc(codexHistoryScope.ServeGlobal)},
		webuiRoute{
			Pattern: "GET " + webuicodexagentsapi.AccountPath + "/{provider}/{accountRef}" + webuicodexagentsapi.AccountRouteSuffix,
			Handler: http.HandlerFunc(codexAgents.ServeAccount),
		},
		webuiRoute{
			Pattern: "POST " + webuicodexagentsapi.AccountPath + "/{provider}/{accountRef}" + webuicodexagentsapi.AccountRouteSuffix,
			Handler: http.HandlerFunc(codexAgents.ServeAccount),
		},
		webuiRoute{Pattern: "GET " + webuicodexagentsapi.GlobalPath, Handler: http.HandlerFunc(codexAgents.ServeGlobal)},
		webuiRoute{Pattern: "POST " + webuicodexagentsapi.GlobalPath, Handler: http.HandlerFunc(codexAgents.ServeGlobal)},
	)
	if restoreScheduling != nil {
		routes = append(routes, webuiRoute{
			Pattern: "POST " + webuirestoreschedulingapi.Path + webuirestoreschedulingapi.RouteSuffix,
			Handler: restoreScheduling,
		})
	}
	routes, err = appendWebUIFeatureRoutes(routes, dependencies, webuiFeatureRoutePorts{
		OpsHub:                    opsHub,
		ToolkitEnvironmentActions: toolkitEnvironmentActions,
		ActivityService:           activityService,
		SSHRoutes:                 sshCoreRoutes,
	})
	if err != nil {
		return nil, err
	}
	// 账号额度统计：管理面路由由 router 自动补 /v0 公开别名。
	if accountQuotaStats != nil {
		routes = append(routes, webuiRoute{
			Pattern: "GET " + webuiaccountquotastatsapi.Path + "/{provider}/{accountRef}/" + webuiaccountquotastatsapi.Suffix,
			Handler: accountQuotaStats,
		})
	}
	dbBackupRoutes, dbBackupErr := buildWebUIDBBackupRoutes(dependencies)
	if dbBackupErr != nil {
		return nil, dbBackupErr
	}
	routes = append(routes, dbBackupRoutes...)
	watchWSRoutes, err := buildWebUIWatchWSRoutes(dependencies, routes)
	if err != nil {
		return nil, err
	}
	routes = append(routes, watchWSRoutes...)
	return routes, nil
}

// accountRuntimeSnapshotter 把组合根传入的运行态对象收敛成 watch 需要的只读投影。
//
// dependencies.AccountRuntime 声明为 any 是为了让「恢复调度 / 清阻塞」等可选能力
// 按接口断言取用；watch 只关心 RuntimeSnapshot，因此在这里做一次防御性断言，
// 没实现时返回 nil（对应字段留空），而不是让整个路由构建失败。
func accountRuntimeSnapshotter(value any) webuiaccountliveapi.RuntimeSource {
	snapshotter, _ := value.(webuiaccountliveapi.RuntimeSource)
	return snapshotter
}

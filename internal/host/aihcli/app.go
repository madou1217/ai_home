// Package aihcli 装配并执行 Codex、Claude 官方 CLI 的 Gateway 与 Native 双模式。
package aihcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/term"

	"github.com/madou1217/ai_home/application/accountcredentials"
	appprojection "github.com/madou1217/ai_home/application/accountprojection"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/providerlaunch"
	"github.com/madou1217/ai_home/application/providerruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/accounts/agy"
	"github.com/madou1217/ai_home/core/accounts/codex"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/agyoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/claudeoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/clineoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/codexoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/geminioauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/grokoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/kimioauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/staticcredential"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/tokenrefresh"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	agyprojection "github.com/madou1217/ai_home/internal/adapters/agy/projection"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	claudecli "github.com/madou1217/ai_home/internal/adapters/claude/clilaunch"
	codebuddyfamilycli "github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/clilaunch"
	"github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/sharedbinding"
	codexcli "github.com/madou1217/ai_home/internal/adapters/codex/clilaunch"
	geminicli "github.com/madou1217/ai_home/internal/adapters/gemini/clilaunch"
	opencodecli "github.com/madou1217/ai_home/internal/adapters/opencode/clilaunch"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage"
	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	zcodecli "github.com/madou1217/ai_home/internal/adapters/zcode/clilaunch"
	opencodecontent "github.com/madou1217/ai_home/internal/host/aihdefault/content/opencode"
	"github.com/madou1217/ai_home/internal/runtime/accountadmission"
	runtimeprojection "github.com/madou1217/ai_home/internal/runtime/accountprojection"
	"github.com/madou1217/ai_home/internal/runtime/codebuddymodels"
	"github.com/madou1217/ai_home/internal/runtime/codexagents"
	"github.com/madou1217/ai_home/internal/runtime/codexexecintent"
	"github.com/madou1217/ai_home/internal/runtime/codexhostauth"
	"github.com/madou1217/ai_home/internal/runtime/codexstatepage"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/freelimit"
	"github.com/madou1217/ai_home/internal/runtime/launchsettings"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
	"github.com/madou1217/ai_home/internal/runtime/providersettings"
	"github.com/madou1217/ai_home/internal/runtime/pty"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/permissionlaunch"
)

const oauthHTTPTimeout = 15 * time.Second

var (
	// ErrInvalidOptions 表示组合根缺少唯一数据目录或终端 I/O。
	ErrInvalidOptions = errors.New("AIH CLI 组合配置无效")
	// ErrInvalidRunRequest 表示 Context、Provider 或 Gateway 配置无效。
	ErrInvalidRunRequest = errors.New("AIH CLI 启动请求无效")
)

// Options 是生产组合根唯一允许的外部依赖。
type Options struct {
	// AIHomeDir 是 Native Direct 使用的本地业务数据库根；Gateway Relay 可以为空。
	AIHomeDir string
	// GatewayAccounts 是目标 Server 的固定账号解析端口；账号池模式不需要它。
	GatewayAccounts providerlaunch.GatewayAccountResolver
	// Stdin、Stdout、Stderr 原样连接当前前台官方 CLI。
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// OAuthHTTPClient 仅供测试替换 OAuth 刷新网络边界。
	OAuthHTTPClient *http.Client
	// ProviderHTTPClient 仅供本地 Claude 代理转发请求。
	ProviderHTTPClient *http.Client
	// HostHomeDir 覆盖账号投影的宿主家目录；为空时从进程环境解析。
	HostHomeDir string
	// CodexHomeDir 是 Gateway 启动共享的 Codex 配置根（宿主 ~/.codex）；
	// 为空时回退 <HostHomeDir>/.codex。投影 HOME 不保存用户偏好。
	CodexHomeDir string
	// AccountSettings 是账号级 Provider 设置覆盖存储；为空时按 AIHomeDir 自动装配。
	AccountSettings *providersettings.Store
	// ClaudePreflight 是 Claude 首屏检查决策；由命令入口按 app-state 解析。
	ClaudePreflight providercli.ClaudePreflight
	// CodexLocalAppServer 把账号启动的 Codex TUI 接到 AIH app-server；nil 保持直接启动。
	CodexLocalAppServer providercli.CodexLocalAppServerStarter
	// LoginAccount 是账号不存在时可选的「现在登录」能力；nil 表示该 Provider 的登录尚未由 Go 承接。
	LoginAccount func(ctx context.Context, providerID string) (accountcore.Account, error)
	// OnRouteResolved reports the resolved relay/native egress route before launching the CLI.
	OnRouteResolved func(fact LaunchRouteFact)
}

// LaunchRouteFact describes the exact traffic path selected for a CLI launch.
type LaunchRouteFact struct {
	Provider    string
	AccountRef  string
	LaunchMode  string // "relay" | "native"
	EgressMode  string // "pool" | "url" | "system" | "tun" | "direct" | "ssh" | "unbound"
	RelayURL    string
	ProxyURL    string
	EgressLabel string
}

// GatewayConfig 只在 Gateway Relay 模式使用；Native Direct 不读取它。
type GatewayConfig struct {
	BaseURL   string
	ClientKey string
}

// String 返回不包含 Server Client Key 的安全摘要。
func (config GatewayConfig) String() string {
	return fmt.Sprintf("aihcli.GatewayConfig{base_url=%s,client_key=<redacted>}", config.BaseURL)
}

// GoString 确保 %#v 不会反射 Client Key。
func (config GatewayConfig) GoString() string {
	return config.String()
}

// Format 覆盖所有 fmt verb，避免格式化绕过密钥脱敏。
func (config GatewayConfig) Format(state fmt.State, _ rune) {
	_, _ = state.Write([]byte(config.String()))
}

// launchPlanner 隔离应用层模式规划，便于 Host 只负责组合和生命周期。
type launchPlanner interface {
	Plan(
		ctx context.Context,
		intent providerlaunch.LaunchIntent,
		endpoint providerlaunch.GatewayEndpoint,
	) (providerlaunch.LaunchPlan, error)
}

// launchRunner 隔离官方进程、Socket 和本地代理运行边界。
type launchRunner interface {
	Run(
		ctx context.Context,
		plan providerlaunch.LaunchPlan,
		arguments []string,
	) error
	RunWithOptions(
		ctx context.Context,
		plan providerlaunch.LaunchPlan,
		arguments []string,
		options providercli.RunOptions,
	) error
}

// App 持有单库、双模式规划器和 Provider Runtime 的一次进程生命周期。
type App struct {
	catalog      *providers.Catalog
	aiHomeDir    string
	accountStore *sqliteaccount.Store
	planner      launchPlanner
	runner       launchRunner
	// gatewayCLIProviders 是本组合根实际注册的 Gateway Strategy Provider 集合。
	gatewayCLIProviders map[string]bool
	permissionOptions   permissionlaunch.Options
	// cliLifecycle 提供官方 CLI 的安装/更新事实；缺失时保留原失败语义。
	cliLifecycle providerCLILifecycle
	// stdin/stdout 只用于缺失 CLI 时的交互式安装确认。
	stdin       io.Reader
	interactive bool
	// loginAccount 是账号不存在时可选的「现在登录」能力。
	loginAccount func(context.Context, string) (accountcore.Account, error)
	// hostHomeDir 与 lookupEnv 定位子进程实际读取的宿主 Codex 配置。
	hostHomeDir string
	// codexHomeDir 是 Gateway 启动共享的 Codex 配置根。
	codexHomeDir string
	// accountSettings 是账号级关键设置覆盖。
	accountSettings *providersettings.Store
	lookupEnv       func(string) (string, bool)
	stderr          io.Writer
	onRouteResolved func(LaunchRouteFact)
	resources       []io.Closer
	closeOnce       sync.Once
	closeErr        error
}

// New 装配 Provider Catalog、aih.db、OAuth 刷新、双模式 Strategy 和官方 CLI Runtime。
func New(ctx context.Context, options Options) (*App, error) {
	if ctx == nil || options.Stdin == nil || options.Stdout == nil || options.Stderr == nil {
		return nil, ErrInvalidOptions
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return nil, fmt.Errorf("创建 Provider Catalog 失败: %w", err)
	}
	var store *sqliteaccount.Store
	if strings.TrimSpace(options.AIHomeDir) != "" {
		store, err = sqliteaccount.Open(ctx, sqliteaccount.OpenOptions{
			AIHomeDir: options.AIHomeDir,
			Catalog:   catalog,
		})
		if err != nil {
			return nil, fmt.Errorf("打开账号数据库失败: %w", err)
		}
		// 投影 Capture / 重新认证换到的新 token 同步到另一个客户端绑定。
		store.SetCredentialMirror(sharedbinding.New(store).Apply)
	}
	fail := func(message string, cause error) (*App, error) {
		if store != nil {
			_ = store.Close()
		}
		return nil, fmt.Errorf("%s: %w", message, cause)
	}

	var extraResources []io.Closer
	var credentials *accountcredentials.Resolver
	var nativePlanner providerlaunch.NativePlanBuilder
	if store != nil {
		oauthClient := options.OAuthHTTPClient
		if oauthClient == nil {
			oauthClient = &http.Client{
				Timeout:       oauthHTTPTimeout,
				CheckRedirect: rejectOAuthRedirect,
			}
		}
		codexOAuth, err := codexoauth.New(oauthClient, time.Now)
		if err != nil {
			return fail("创建 Codex OAuth 刷新策略失败", err)
		}
		claudeOAuth, err := claudeoauth.New(oauthClient, time.Now)
		if err != nil {
			return fail("创建 Claude OAuth 刷新策略失败", err)
		}
		geminiOAuth, err := geminioauth.New(oauthClient, geminioauth.Options{})
		if err != nil {
			return fail("创建 Gemini OAuth 刷新策略失败", err)
		}
		geminiRefresh, err := tokenrefresh.NewStrategy(geminiOAuth)
		if err != nil {
			return fail("创建 Gemini 刷新适配策略失败", err)
		}
		var agyOAuth *agyoauth.Provider
		var agyOAuthClients *agyOAuthClientCache
		if options.OAuthHTTPClient == nil && strings.TrimSpace(options.AIHomeDir) != "" {
			agyEgress := runtimeegress.NewAccountResolver(options.AIHomeDir)
			agyOAuthClients = newAgyOAuthClientCache(oauthHTTPTimeout)
			agyOAuth, err = agyoauth.NewWithEgress(
				oauthClient,
				func(proxyURL string) agyoauth.HTTPClient {
					return agyOAuthClients.Client(proxyURL)
				},
				func(ctx context.Context, accountRef accountcore.AccountRef) (agyoauth.Egress, error) {
					decision, resolveErr := agyEgress.Resolve(ctx, accountRef)
					if resolveErr != nil {
						return agyoauth.Egress{}, resolveErr
					}
					if !decision.Bound {
						return agyoauth.Egress{Mode: "default"}, nil
					}
					if decision.Target.Direct {
						return agyoauth.Egress{Mode: "direct"}, nil
					}
					proxyURL := strings.TrimSpace(decision.Target.ProxyURL)
					if proxyURL == "" {
						return agyoauth.Egress{}, errors.New("账号出口缺少代理地址")
					}
					return agyoauth.Egress{Mode: "proxy", ProxyURL: proxyURL}, nil
				},
			)
		} else {
			agyOAuth, err = agyoauth.New(oauthClient)
		}
		if err != nil {
			if agyOAuthClients != nil {
				_ = agyOAuthClients.Close()
			}
			return fail("创建 Antigravity OAuth 刷新策略失败", err)
		}
		if agyOAuthClients != nil {
			extraResources = append(extraResources, agyOAuthClients)
		}
		grokOAuth, err := grokoauth.New(oauthClient, grokoauth.Options{})
		if err != nil {
			return fail("创建 Grok OAuth 刷新策略失败", err)
		}
		grokRefresh, err := tokenrefresh.NewStrategy(grokOAuth)
		if err != nil {
			return fail("创建 Grok 刷新适配策略失败", err)
		}
		clineOAuth, err := clineoauth.New(oauthClient, clineoauth.Options{})
		if err != nil {
			return fail("创建 Cline OAuth 刷新策略失败", err)
		}
		clineRefresh, err := tokenrefresh.NewStrategy(clineOAuth)
		if err != nil {
			return fail("创建 Cline 刷新适配策略失败", err)
		}
		kimiOAuth, err := kimioauth.New(oauthClient, kimioauth.Options{})
		if err != nil {
			return fail("创建 Kimi OAuth 刷新策略失败", err)
		}
		// ZCode 的 token 刷新仍由 Node 宿主完成（go-account-sync 推送）；Go 侧
		// 声明静态凭据，避免解析器因「没有刷新策略」直接 500。
		zcodeRefresh, err := staticcredential.New("zcode")
		if err != nil {
			return fail("创建 ZCode 静态凭据策略失败", err)
		}
		opencodeRefresh, err := staticcredential.New("opencode")
		if err != nil {
			return fail("创建 OpenCode 静态凭据策略失败", err)
		}
		kiroRefresh, err := staticcredential.New("kiro")
		if err != nil {
			return fail("创建 Kiro 静态凭据策略失败", err)
		}
		qoderRefresh, err := staticcredential.New("qoder")
		if err != nil {
			return fail("创建 Qoder 静态凭据策略失败", err)
		}
		qodercnRefresh, err := staticcredential.New("qodercn")
		if err != nil {
			return fail("创建 Qoder CN 静态凭据策略失败", err)
		}
		refreshStrategies := []accountcredentials.RefreshStrategy{
			codexOAuth,
			claudeOAuth,
			geminiRefresh,
			agyOAuth,
			grokRefresh,
			clineRefresh,
			kimiOAuth,
			zcodeRefresh,
			opencodeRefresh,
			kiroRefresh,
			qoderRefresh,
			qodercnRefresh,
		}
		launchStrategies, err := newNativeLaunchStrategies()
		if err != nil {
			return fail("创建 Native Direct 策略失败", err)
		}
		// CodeBuddy 家族 Go 侧只消费 Node 已写入的凭据；Token 刷新仍由 Node 宿主完成。
		for _, providerID := range codebuddyfamilystorage.ProviderIDs() {
			refresh, err := staticcredential.New(providerID)
			if err != nil {
				return fail("创建 CodeBuddy 家族静态凭据策略失败", err)
			}
			refreshStrategies = append(refreshStrategies, refresh)
			strategy, err := codebuddyfamilycli.NewStrategy(
				providerID,
				codebuddyfamilystorage.SiteInternal(providerID),
			)
			if err != nil {
				return fail("创建 CodeBuddy 家族 CLI 策略失败", err)
			}
			launchStrategies = append(launchStrategies, strategy)
		}
		credentials, err = accountcredentials.NewResolver(accountcredentials.Dependencies{
			Store:      store,
			Strategies: refreshStrategies,
			Clock:      time.Now,
			OnCredentialRefreshed: func(accountRef accountcore.AccountRef, credential accountapp.Credential) {
				if strings.TrimSpace(options.AIHomeDir) == "" {
					return
				}
				auth, ok := credential.(*agy.OAuthAuth)
				if !ok || auth == nil {
					return
				}
				_ = agyprojection.Write(options.AIHomeDir, accountRef.String(), auth)
			},
		})
		if err != nil {
			return fail("创建账号凭据解析器失败", err)
		}
		selector, err := accountapp.NewLaunchAccountSelector(catalog, store)
		if err != nil {
			return fail("创建 CLI 账号选择器失败", err)
		}
		nativePlanner, err = providerlaunch.NewPlanner(providerlaunch.Dependencies{
			Accounts:    selector,
			Credentials: credentials,
			Strategies:  launchStrategies,
		})
		if err != nil {
			return fail("创建 Native Direct 规划器失败", err)
		}
	}
	gatewayAccounts := options.GatewayAccounts
	if gatewayAccounts == nil {
		gatewayAccounts = store
	}
	hostHomeDir := strings.TrimSpace(options.HostHomeDir)
	if hostHomeDir == "" {
		hostHomeDir = resolveHostHomeDir()
	}
	codexHomeDir := strings.TrimSpace(options.CodexHomeDir)
	if codexHomeDir == "" {
		codexHomeDir = filepath.Join(hostHomeDir, providerroot.ConfigDir("codex"))
	}
	accountSettings := options.AccountSettings
	if accountSettings == nil && strings.TrimSpace(options.AIHomeDir) != "" {
		if databasePath, dbErr := appstate.DatabasePath(options.AIHomeDir); dbErr == nil {
			accountSettings = providersettings.NewStore(databasePath)
		}
	}
	// CodeBuddy 家族没有 OpenAI 兼容的 base URL 入口，网关档靠独立的 models.json
	// 投影：文件只放在 run/codebuddy-gateway，绝不写宿主共享的 ~/.codebuddy/models.json，
	// 否则家族账号投影会把网关模型链进每个账号沙箱，绕开 `aih codebuddy <id>` 的钉选。
	codebuddyRoot := ""
	if strings.TrimSpace(options.AIHomeDir) != "" {
		codebuddyRoot = filepath.Join(options.AIHomeDir, "run", "codebuddy-gateway")
	}
	codebuddyProjection := codebuddymodels.New(codebuddymodels.Options{
		RootDir: codebuddyRoot,
		Logf: func(format string, args ...any) {
			if options.Stderr != nil {
				_, _ = fmt.Fprintf(options.Stderr, "[aih:codebuddy-models] "+format+"\n", args...)
			}
		},
	})
	gatewayStrategies := []providerlaunch.GatewayStrategy{
		codexcli.NewGatewayStrategy(codexManagedProviderAuth{
			codexHomeDir: codexHomeDir,
			lookupEnv:    os.LookupEnv,
		}),
		claudecli.NewGatewayStrategy(),
		geminicli.NewGatewayStrategy(),
		zcodecli.NewGatewayStrategy(),
	}
	if options.AIHomeDir != "" {
		for _, providerID := range codebuddyfamilystorage.ProviderIDs() {
			strategy, strategyErr := codebuddyfamilycli.NewGatewayStrategy(
				providerID,
				codebuddyfamilystorage.SiteInternal(providerID),
				codebuddyProjection.RootDir(),
				codebuddyProjection,
			)
			if strategyErr != nil {
				return fail("创建 CodeBuddy 家族网关策略失败", strategyErr)
			}
			gatewayStrategies = append(gatewayStrategies, strategy)
		}
	}
	gatewayCLIProviders := make(map[string]bool, len(gatewayStrategies))
	for _, strategy := range gatewayStrategies {
		gatewayCLIProviders[strings.ToLower(strings.TrimSpace(strategy.ProviderID()))] = true
	}
	gatewayPlanner, err := providerlaunch.NewGatewayPlanner(providerlaunch.GatewayDependencies{
		Accounts:   gatewayAccounts,
		Strategies: gatewayStrategies,
	})
	if err != nil {
		return fail("创建 Gateway Relay 规划器失败", err)
	}
	planner, err := providerlaunch.NewService(providerlaunch.ServiceDependencies{
		Native:  nativePlanner,
		Gateway: gatewayPlanner,
	})
	if err != nil {
		return fail("创建双模式启动服务失败", err)
	}
	var provisioner appprojection.Provisioner
	if store != nil {
		provisioner, err = newProjectionProvisioner(options.AIHomeDir, store, catalog)
		if err != nil {
			return fail("创建账号投影执行器失败", err)
		}
	}
	// 官方 CLI 的安装位置、安装计划与版本源统一由工具箱回答；Runner 用同一
	// 份事实解析可执行文件，安装成功即能被下一次启动发现（例如 ~/.local/bin）。
	// 自动代理同理：缺 CLI 的自动安装与 aih <provider> install 走同一套出口轮换。
	cliLifecycle := newAppsCLILifecycle(options.AIHomeDir, hostHomeDir, localEgressProvider(ctx, options.AIHomeDir))
	runner, err := providercli.NewRunner(providercli.Options{
		Credentials:  credentials,
		Stdin:        options.Stdin,
		Stdout:       options.Stdout,
		Stderr:       options.Stderr,
		HTTPClient:   options.ProviderHTTPClient,
		Interactive:  isInteractiveTTY(options.Stdin, options.Stdout),
		PTYStarter:   pty.NewStarter(),
		Projection:   provisioner,
		HostHomeDir:  hostHomeDir,
		AIHomeDir:    options.AIHomeDir,
		CodexHomeDir: codexHomeDir,
		PrepareNative: func(ctx context.Context, providerID, command string, args, env []string) ([]string, func(), error) {
			if strings.EqualFold(strings.TrimSpace(providerID), "codex") {
				codexstatepage.AlignDirectResumeProvider(ctx, hostHomeDir, args, env)
			}
			prepared, lease, err := codexexecintent.Prepare(ctx, providerID, command, args, env)
			if err != nil {
				return nil, nil, err
			}
			release := func() {
				if lease != nil {
					lease.Release()
				}
			}
			if !strings.EqualFold(strings.TrimSpace(providerID), "claude") {
				return prepared, release, nil
			}
			launchArguments, settingsErr := providercli.PrepareClaudeLaunchSettings(
				options.AIHomeDir,
				prepared,
				env,
			)
			if settingsErr != nil {
				release()
				return nil, nil, settingsErr
			}
			return launchArguments, release, nil
		},
		DiscoverBinary:      cliLifecycle.Resolve,
		ClaudePreflight:     options.ClaudePreflight,
		CodexLocalAppServer: options.CodexLocalAppServer,
		// CodeBuddy 家族 429 自动换号只读本地账号库；store 为空时启动路径
		// 也不会进入该分支（AIHomeDir 为空）。
		AutoSwitchStore: store,
	})
	if err != nil {
		return fail("创建 Provider CLI Runtime 失败", err)
	}
	interactive := isInteractiveTTY(options.Stdin, options.Stdout)
	if store == nil {
		app, err := newApp(catalog, planner, runner, extraResources...)
		if err != nil {
			return nil, err
		}
		app.aiHomeDir = options.AIHomeDir
		app.gatewayCLIProviders = gatewayCLIProviders
		app.hostHomeDir = hostHomeDir
		app.codexHomeDir = codexHomeDir
		app.accountSettings = accountSettings
		app.lookupEnv = os.LookupEnv
		app.stderr = options.Stderr
		app.cliLifecycle = cliLifecycle
		app.stdin = options.Stdin
		app.interactive = interactive
		app.loginAccount = options.LoginAccount
		app.onRouteResolved = options.OnRouteResolved
		app.permissionOptions = permissionlaunch.Options{Catalog: catalog, AIHomeDir: options.AIHomeDir, HostHomeDir: hostHomeDir, GOOS: runtime.GOOS}
		return app, nil
	}
	resources := append(append([]io.Closer(nil), extraResources...), store)
	app, err := newApp(catalog, planner, runner, resources...)
	if err != nil {
		return nil, err
	}
	app.aiHomeDir = options.AIHomeDir
	app.gatewayCLIProviders = gatewayCLIProviders
	app.accountStore = store
	app.hostHomeDir = hostHomeDir
	app.codexHomeDir = codexHomeDir
	app.accountSettings = accountSettings
	app.lookupEnv = os.LookupEnv
	app.stderr = options.Stderr
	app.cliLifecycle = cliLifecycle
	app.stdin = options.Stdin
	app.interactive = interactive
	app.loginAccount = options.LoginAccount
	app.onRouteResolved = options.OnRouteResolved
	app.permissionOptions = permissionlaunch.Options{Catalog: catalog, AIHomeDir: options.AIHomeDir, HostHomeDir: hostHomeDir, GOOS: runtime.GOOS}
	return app, nil
}

// newProjectionProvisioner 装配已迁移 Provider 的投影策略、materializer、
// 平台链接与凭据回写存储。未注册的 Provider 会在启动时失败关闭。
func newProjectionProvisioner(
	aiHomeDir string,
	store accountapp.CredentialVersionStore,
	catalog *providers.Catalog,
) (appprojection.Provisioner, error) {
	registry := providerstorage.New()
	return runtimeprojection.New(runtimeprojection.Options{
		AIHomeDir:     aiHomeDir,
		Policies:      registry,
		Materializers: registry.Materializers(),
		Linker:        runtimeprojection.NewLinker(),
		Credentials:   store,
		HomeRoots:     providerstorage.HomeRoots(),
		// New fake-HOME projections get the managed session hooks the host
		// already enabled, so a freshly added account reports its sessions
		// without asking the user to install hooks again.
		OnPrepared: apps.ProjectionHookSeeder(apps.Options{Catalog: catalog}),
	})
}

// resolveHostHomeDir 按 AIH_HOST_HOME / 平台家目录变量 / os 家目录解析宿主家。
func resolveHostHomeDir() string {
	environment := make(map[string]string)
	for _, entry := range os.Environ() {
		name, value, found := strings.Cut(entry, "=")
		if found && name != "" {
			environment[name] = value
		}
	}
	return providerruntime.ResolveHostHomeDir("", environment, runtime.GOOS)
}

func isInteractiveTTY(input io.Reader, output io.Writer) bool {
	stdin, inputOK := input.(interface{ Fd() uintptr })
	stdout, outputOK := output.(interface{ Fd() uintptr })
	return inputOK && outputOK &&
		isStandardFile(input, os.Stdin) && isStandardFile(output, os.Stdout) &&
		term.IsTerminal(int(stdin.Fd())) && term.IsTerminal(int(stdout.Fd()))
}

// isStandardFile accepts the process's standard stream either directly or
// through a transparent writer wrapper (for example termtext's ASCII fallback).
func isStandardFile(stream any, standard *os.File) bool {
	if stream == standard {
		return true
	}
	file, ok := stream.(interface{ Fd() uintptr })
	return ok && file.Fd() == standard.Fd()
}

// resolveDefaultAccountIntent 把"不带账号编号"的启动解析成默认账号的原生直连。
// 默认账号记录在 app_kv 的 account:default:<provider>，值是账号 ref 的 JSON。
func (app *App) resolveDefaultAccountIntent(
	ctx context.Context,
	providerID string,
	arguments []string,
) (providerlaunch.LaunchIntent, bool) {
	if app == nil || app.accountStore == nil || strings.TrimSpace(app.aiHomeDir) == "" {
		return providerlaunch.LaunchIntent{}, false
	}
	databasePath, err := appstate.DatabasePath(app.aiHomeDir)
	if err != nil {
		return providerlaunch.LaunchIntent{}, false
	}
	raw, found, err := appstate.ReadKV(ctx, databasePath, "account:default:"+providerID)
	var accountRefText string
	if err == nil && found {
		var compatibilityRef string
		if json.Unmarshal([]byte(raw), &compatibilityRef) == nil {
			accountRefText = strings.TrimSpace(compatibilityRef)
		}
	}
	if accountRefText == "" {
		// account_defaults 是 Go 的默认关系真值；app_kv 的 account:default:<provider>
		// 只在 Node 兼容期写入。opencode 这类 Go 独有默认如果只查 app_kv，会把
		// “有默认账号”误报成“没有可用账号”。
		if providerDefault, defaultErr := app.accountStore.GetProviderDefault(ctx, providerID); defaultErr == nil &&
			providerDefault.IsValid() {
			accountRefText = strings.TrimSpace(providerDefault.AccountRef().String())
		}
	}
	if accountRefText == "" {
		return providerlaunch.LaunchIntent{}, false
	}
	account, err := app.accountStore.GetByRef(ctx, accountcore.AccountRef(accountRefText))
	if err != nil || !account.Enabled() {
		return providerlaunch.LaunchIntent{}, false
	}
	cliAccountID := account.CLIAccountID()
	if !cliAccountID.IsValid() {
		return providerlaunch.LaunchIntent{}, false
	}
	nativeArguments := append([]string{cliAccountID.String()}, arguments...)
	nativeIntent, err := providerlaunch.ParseLaunchIntent(app.catalog, providerID, nativeArguments)
	if err != nil || nativeIntent.Mode() != providerlaunch.LaunchModeNativeDirect {
		return providerlaunch.LaunchIntent{}, false
	}
	return nativeIntent, true
}

// newApp 统一生产和包内测试的不变量校验。
func newApp(
	catalog *providers.Catalog,
	planner launchPlanner,
	runner launchRunner,
	resources ...io.Closer,
) (*App, error) {
	if catalog == nil || planner == nil || runner == nil {
		return nil, ErrInvalidOptions
	}
	for _, resource := range resources {
		if resource == nil {
			return nil, ErrInvalidOptions
		}
	}
	return &App{
		catalog:   catalog,
		planner:   planner,
		runner:    runner,
		resources: append([]io.Closer(nil), resources...),
	}, nil
}

// Run 解析一次命令意图，按模式规划并执行；失败时绝不切换到另一认证路径。
func (app *App) Run(
	ctx context.Context,
	providerID string,
	arguments []string,
	gateway GatewayConfig,
) error {
	return app.run(ctx, providerID, arguments, gateway, true)
}

func (app *App) run(
	ctx context.Context,
	providerID string,
	arguments []string,
	gateway GatewayConfig,
	allowAccountRecovery bool,
) error {
	if app == nil || app.catalog == nil || app.planner == nil || app.runner == nil || ctx == nil {
		return ErrInvalidRunRequest
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !supportedNativeCLIProvider(providerID) {
		return fmt.Errorf("%w: 当前只支持 codex / claude / gemini / CodeBuddy 家族", ErrInvalidRunRequest)
	}
	// 启动 Codex 前先确认宿主受管 Provider 的认证命令仍然可执行。升级或仓库
	// 搬家会删掉配置里的绝对路径，裸 codex 只会报内部模糊错误；这里在唯一的
	// 启动组合入口完成自愈（幂等、宿主锁内原子写，无密钥）。
	if providerID == "codex" {
		if err := app.ensureHostAuthCommand(); err != nil {
			return err
		}
	}
	intent, err := providerlaunch.ParseLaunchIntent(app.catalog, providerID, arguments)
	if err != nil {
		return fmt.Errorf("解析 Provider CLI 命令失败: %w", err)
	}
	// 显式 pool/relay 在安装与规划之前先做能力校验：不支持的 Provider 要明确
	// 说不支持 pool/BYOK 并短路阻断，再询问是否切换到账号模式。
	if intent.ExplicitGateway() && !app.supportsGatewayPool(intent.ClientProviderID()) {
		return app.rejectUnsupportedPool(ctx, providerID, arguments, gateway, allowAccountRecovery)
	}
	if err := app.ensureProviderCLIInstalled(ctx, providerID); err != nil {
		return err
	}
	// 裸启动（没有数字账号，也没有 pool/relay token）是账号模式：先用默认账号，
	// 否则列出现有账号/进入登录流程；任何情况下都不再静默回落到 pool。
	if intent.Mode() == providerlaunch.LaunchModeGatewayRelay && !intent.ExplicitGateway() {
		if nativeIntent, ok := app.resolveDefaultAccountIntent(ctx, providerID, arguments); ok {
			intent = nativeIntent
		} else if allowAccountRecovery {
			if next, handled, recoverErr := app.recoverMissingBareLaunchAccount(ctx, providerID, arguments); handled {
				if recoverErr != nil || next == nil {
					return recoverErr
				}
				return app.run(ctx, providerID, next, gateway, false)
			}
		}
		if intent.Mode() == providerlaunch.LaunchModeGatewayRelay {
			return fmt.Errorf("%w: %s 没有可用账号（裸启动不回落 pool）；请先 aih %s login，或显式使用 aih %s pool（需 Provider 支持 BYOK）", ErrInvalidRunRequest, providerID, providerID, providerID)
		}
	}
	var endpoint providerlaunch.GatewayEndpoint
	if intent.Mode() == providerlaunch.LaunchModeGatewayRelay {
		if !app.supportsGatewayPool(intent.ClientProviderID()) {
			return fmt.Errorf("%w: %s 不支持 pool / BYOK 网关模式", ErrInvalidRunRequest, providerID)
		}
		if !supportedGatewayCLIProvider(intent.RelayProviderID()) {
			return fmt.Errorf("%w: %s 没有可用的上游承接能力", ErrInvalidRunRequest, providerID)
		}
		endpoint, err = providerlaunch.NewGatewayEndpoint(gateway.BaseURL, gateway.ClientKey)
		if err != nil {
			return fmt.Errorf("Gateway 配置无效: %w", err)
		}
	}
	plan, err := app.planner.Plan(ctx, intent, endpoint)
	if err != nil {
		if allowAccountRecovery {
			if next, handled, recoverErr := app.recoverMissingLaunchAccount(ctx, providerID, intent, arguments, err); handled {
				if recoverErr != nil || next == nil {
					return recoverErr
				}
				return app.run(ctx, providerID, next, gateway, false)
			}
		}
		return fmt.Errorf("规划 Provider CLI 启动失败: %w", err)
	}
	accountOverrides, overrideWarning := app.resolveAccountLaunchOverrides(ctx, plan)
	if native, ok := plan.Native(); ok && !native.CredentialFree() && app.accountStore != nil {
		lease, admitErr := accountadmission.Launch(app.aiHomeDir, native.ProviderID(), native.AccountRef().String())
		if admitErr != nil {
			return admitErr
		}
		defer lease.Close()
		current, lookupErr := app.accountStore.GetByRef(ctx, native.AccountRef())
		if lookupErr != nil || !current.Enabled() {
			return errors.New("native_account_unavailable")
		}
	}
	permission := permissionlaunch.Apply(ctx, app.permissionOptions, providerID, intent.Arguments(), false)
	launchArguments := intent.Arguments()
	if permission.Applied {
		launchArguments = permission.Args
	}
	var zcodeGatewayModel string
	if strings.EqualFold(strings.TrimSpace(providerID), "zcode") && intent.Mode() == providerlaunch.LaunchModeGatewayRelay {
		cleaned, model, splitErr := zcodecli.SplitGatewayModel(launchArguments)
		if splitErr != nil {
			return fmt.Errorf("ZCode Gateway 参数无效: %w", splitErr)
		}
		launchArguments = cleaned
		zcodeGatewayModel, err = app.resolveZCodeGatewayModel(ctx, endpoint, model)
		if err != nil {
			return err
		}
	}
	// OpenCode 交互式 TUI 不接受 --model：把模型改写成 OPENCODE_CONFIG_CONTENT。
	// 一次性 `opencode run` 仍保留 --model（见 opencodecli.SplitInteractiveModel）。
	var interactiveModelEnv map[string]string
	if strings.EqualFold(strings.TrimSpace(providerID), "opencode") {
		cleaned, model, ok := opencodecli.SplitInteractiveModel(launchArguments)
		if ok {
			merged, mergeErr := opencodecli.MergeConfigModel(os.Getenv("OPENCODE_CONFIG_CONTENT"), model)
			if mergeErr != nil {
				return fmt.Errorf("OpenCode 模型配置无效: %w", mergeErr)
			}
			launchArguments = cleaned
			interactiveModelEnv = map[string]string{"OPENCODE_CONFIG_CONTENT": merged}
		}
		// 显式 --server 时由远端决定凭据与网络；否则会话必须用私有 server，
		// 不能连 XDG_STATE_HOME 里按宿主共享的 service.json（跨账号复用凭据/出口）。
		if !containsLaunchArgument(launchArguments, "--server") {
			launchArguments = opencodecli.EnsureStandalone(launchArguments)
		}
	}
	// Native Direct 必须应用账号出口；Gateway 模式交给本机网关解析。
	// 显式 --server 时网络由远端决定，不解析本地出口，避免本机池未就绪误伤。
	explicitServer := containsLaunchArgument(launchArguments, "--server")
	// opencode ≥2 的凭据库是共享 opencode.db；会话启动把本次账号切成 active，
	// 否则会跑在 db 里上一次激活的账号上（auth.json 只对 v1 生效）。
	if !explicitServer && strings.EqualFold(strings.TrimSpace(providerID), "opencode") &&
		opencodecli.IsSession(launchArguments) {
		if err := app.ensureOpenCodeActiveCredential(ctx, plan); err != nil {
			return err
		}
	}
	// 免费额度是账号级事实且不经过本机网关：从会话输出识别 429 后落一条宿主记录，
	// 让裸启动选号跳过它，并把恢复时间直接告诉用户。
	var outputTap func(string)
	var limitFired atomic.Bool
	var tapAccountRef string
	outputTapRequiresInput := false
	if !explicitServer && strings.EqualFold(strings.TrimSpace(providerID), "opencode") && opencodecli.IsSession(launchArguments) {
		if native, ok := plan.Native(); ok {
			accountRef := native.AccountRef().String()
			accountID := native.CLIAccountID().Int64()
			tapAccountRef = accountRef
			// 交互式 TUI 启动时会回放 resume 历史的旧限流文案；必须等用户提交
			// 真实模型消息后才开始识别，避免把旧记录误记到本次切换的账号上。
			outputTapRequiresInput = opencodecli.IsInteractive(launchArguments)
			outputTap = func(string) {
				limitFired.Store(true)
				until := time.Now().Add(freelimit.DefaultCooldown)
				_ = freelimit.Record(app.aiHomeDir, providerID, accountRef, until, "free_usage_limit")
				if app.stderr != nil {
					_, _ = fmt.Fprintf(
						app.stderr,
						"\n[aih] opencode #%d 免费额度已用尽，约 %s 恢复；本次会话无法继续。\n[aih] 换账号继续：aih opencode <其它账号编号>（裸启动会自动跳过已限账号）\n",
						accountID,
						until.Format("15:04"),
					)
				}
			}
		}
	}
	var egressOptions providercli.RunOptions
	var launchEgress runtimeegress.LaunchEgress
	if !explicitServer {
		egressOptions, launchEgress, err = app.resolveLaunchEgress(ctx, plan)
		if err != nil {
			return err
		}
	}
	if app.onRouteResolved != nil {
		app.onRouteResolved(buildLaunchRouteFact(providerID, plan, launchEgress, gateway.BaseURL, explicitServer))
	}
	if explicitServer {
		// 用户显式接远端 server 时，账号覆盖无法保证生效；直接跳过并提示。
		if len(accountOverrides.Args) > 0 || len(accountOverrides.Env) > 0 {
			accountOverrides = launchsettings.Overrides{}
			overrideWarning = "[aih] 显式 --server 启动不注入账号级 Provider 设置，也不应用本地账号出口；本次使用远端 server 配置。"
		}
	} else if containsLaunchArgument(launchArguments, "--standalone") {
		accountOverrides.Args = removeLaunchArgument(accountOverrides.Args, "--standalone")
	}
	if !explicitServer && strings.EqualFold(strings.TrimSpace(providerID), "codex") {
		agentArgs := app.resolveCodexAgentsOverrides(ctx, plan, launchArguments, accountOverrides.Args)
		if len(agentArgs) > 0 {
			accountOverrides.Args = append(accountOverrides.Args, agentArgs...)
		}
	}
	for _, warning := range accountOverrides.Warnings {
		if app.stderr != nil && strings.TrimSpace(warning) != "" {
			_, _ = fmt.Fprintln(app.stderr, "[aih] "+warning)
		}
	}
	if overrideWarning != "" && app.stderr != nil {
		_, _ = fmt.Fprintln(app.stderr, overrideWarning)
	}
	planCLITarget, hasCLITarget := providerCLIPlanTargetFromPlan(plan)
	// 版本提示只读本地缓存（零延迟），并在 TUI 运行期间后台刷新缓存；
	// 不阻断启动，也绝不把版本检查变成启动前置条件。
	if hasCLITarget && app.providerCLIRemediationEligible(planCLITarget.ProviderID) {
		if notice := app.providerCLIUpdateNotice(ctx, planCLITarget.ProviderID); notice != "" {
			_, _ = fmt.Fprintln(app.stderr, notice)
		}
		app.refreshProviderCLIVersion(planCLITarget.ProviderID)
	}
	extraEnv := make(map[string]string, len(permission.Env)+len(egressOptions.ExtraEnv)+len(accountOverrides.Env))
	for name, value := range permission.Env {
		extraEnv[name] = value
	}
	// 账号出口在权限环境之后：direct/system/url/pool 的语义不能被权限合同的
	// 沙箱变量覆盖。
	for name, value := range egressOptions.ExtraEnv {
		extraEnv[name] = value
	}
	for name, value := range accountOverrides.Env {
		extraEnv[name] = value
	}
	for name, value := range interactiveModelEnv {
		extraEnv[name] = value
		// 出口清理在 extraEnv 之后执行；同键必须从 unset 里移除，否则模型配置会被删掉。
		egressOptions.UnsetEnv = removeEnvName(egressOptions.UnsetEnv, name)
	}
	if zcodeGatewayModel != "" {
		extraEnv[providercli.ZCodeGatewayModelEnv] = zcodeGatewayModel
	}
	if len(extraEnv) == 0 {
		extraEnv = nil
	}
	runProvider := func() error {
		return app.runner.RunWithOptions(ctx, plan, launchArguments, providercli.RunOptions{
			ExtraEnv:               extraEnv,
			UnsetEnv:               egressOptions.UnsetEnv,
			ExtraArguments:         accountOverrides.Args,
			OutputTap:              outputTap,
			OutputTapRequiresInput: outputTapRequiresInput,
		})
	}
	runErr := runProvider()
	// 会话正常结束且没有出现过限流信号：额度已恢复，清掉旧记录，
	// 否则账号页/选号会按过期的恢复时间继续显示 blocked。
	if runErr == nil && outputTap != nil && !limitFired.Load() && tapAccountRef != "" {
		_ = freelimit.Clear(app.aiHomeDir, providerID, tapAccountRef)
	}
	// 官方 CLI 缺失时不要只把 exec 错误抛给用户：说明原因、给出安装器，
	// 交互式终端直接询问 [Y/n]，安装成功后用同一份计划重试一次。
	if runErr != nil && hasCLITarget && errors.Is(runErr, providercli.ErrProviderBinaryNotFound) {
		installed, remediationErr := app.remediateProviderCLI(ctx, planCLITarget)
		if remediationErr != nil {
			return remediationErr
		}
		if installed {
			runErr = runProvider()
		}
	}
	if runErr != nil {
		if hasCLITarget {
			if diag := providercli.DiagnoseKilledLaunch(ctx, planCLITarget.ProviderID, planCLITarget.Binary, app.hostHomeDir, runErr); diag != "" {
				_, _ = fmt.Fprintln(app.stderr, diag)
			}
		}
		return fmt.Errorf("执行 Provider CLI 失败: %w", runErr)
	}
	return nil
}

// resolveZCodeGatewayModel resolves the explicit relay model against the
// current AIH model catalogue. The CLI runtime writes it into a private
// personal config, never into the user's ZCode configuration.
func (app *App) resolveZCodeGatewayModel(ctx context.Context, endpoint providerlaunch.GatewayEndpoint, requested string) (string, error) {
	models, err := app.readZCodeGatewayModels(ctx, endpoint)
	if err != nil {
		return "", fmt.Errorf("读取 ZCode Gateway 模型目录失败: %w", err)
	}
	model := strings.TrimSpace(requested)
	if model == "" {
		model = opencodecontent.DefaultModel(models)
		if model == "" {
			return "", fmt.Errorf("ZCode Gateway 模型目录为空")
		}
		return model, nil
	}
	for _, candidate := range models {
		if strings.EqualFold(strings.TrimSpace(candidate), model) {
			return strings.TrimSpace(candidate), nil
		}
	}
	return "", fmt.Errorf("ZCode Gateway 模型 %q 不在 AIH Server 当前模型目录中", requested)
}

func (app *App) readZCodeGatewayModels(ctx context.Context, endpoint providerlaunch.GatewayEndpoint) ([]string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint.BaseURL(), "/")+"/v1/models", nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+endpoint.RevealClientKey())
	client := &http.Client{Timeout: 15 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("模型目录返回 %s", response.Status)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	models := make([]string, 0, len(payload.Data))
	for _, entry := range payload.Data {
		if id := strings.TrimSpace(entry.ID); id != "" {
			models = append(models, id)
		}
	}
	return models, nil
}

// resolveAccountLaunchOverrides 读取绑定账号的覆盖并翻译成 CLI 原生注入。
func (app *App) resolveAccountLaunchOverrides(
	ctx context.Context,
	plan providerlaunch.LaunchPlan,
) (launchsettings.Overrides, string) {
	if app == nil || app.accountSettings == nil {
		return launchsettings.Overrides{}, ""
	}
	provider, accountRef, ok := launchAccountIdentity(plan)
	if !ok {
		return launchsettings.Overrides{}, ""
	}
	document, err := app.accountSettings.Read(ctx, accountRef)
	if err != nil {
		return launchsettings.Overrides{}, fmt.Sprintf("[aih] 读取账号级 Provider 设置失败，本次使用公共配置: %v", err)
	}
	if document.Provider != provider || len(document.Values) == 0 {
		return launchsettings.Overrides{}, ""
	}
	overrides, err := launchsettings.Build(provider, accountRef, document.Values, app.aiHomeDir)
	if err != nil {
		return launchsettings.Overrides{}, fmt.Sprintf("[aih] 账号级 Provider 设置无法注入，本次使用公共配置: %v", err)
	}
	if overrides.Unsupported {
		return overrides, fmt.Sprintf("[aih] %s 的账号级设置已保存，但该 CLI 暂未接入启动注入；本次使用公共配置。", provider)
	}
	return overrides, ""
}

func (app *App) resolveCodexAgentsOverrides(
	ctx context.Context,
	plan providerlaunch.LaunchPlan,
	launchArguments []string,
	existingOverrides []string,
) []string {
	if app == nil || strings.TrimSpace(app.aiHomeDir) == "" {
		return nil
	}
	accountRef := ""
	driveMode := codexagents.DriveModeAIHServer
	if gateway, ok := plan.Gateway(); ok {
		if !strings.EqualFold(gateway.ClientProviderID(), "codex") {
			return nil
		}
		if ref, pinned := gateway.PinnedAccount(); pinned {
			accountRef = ref.String()
		}
		driveMode = codexagents.DriveModeAIHServer
	} else if native, ok := plan.Native(); ok {
		if !strings.EqualFold(native.ProviderID(), "codex") {
			return nil
		}
		accountRef = native.AccountRef().String()
		driveMode = codexagents.DriveModeOAuth
		if apiKey, isAPI := native.RevealCredential().(*codex.APIKeyAuth); isAPI && apiKey != nil {
			driveMode = codexagents.DriveModeForBaseURL(apiKey.BaseURL())
		}
	} else {
		return nil
	}
	existing := make([]string, 0, len(launchArguments)+len(existingOverrides))
	existing = append(existing, launchArguments...)
	existing = append(existing, existingOverrides...)
	args, err := codexagents.ResolveCLIArgs(ctx, app.aiHomeDir, accountRef, driveMode, existing)
	if err != nil {
		if app.stderr != nil {
			_, _ = fmt.Fprintf(app.stderr, "[aih] 读取 Codex Agents 配置失败，本次使用 Harness 默认调度: %v\n", err)
		}
		return nil
	}
	return args
}

// resolveLaunchEgress 解析本次 Native Direct 启动的账号出口并翻译成环境变更。
//
// Gateway 模式连接本机网关，外部网络由网关按账号出口处理；Native 模式必须显式
// 应用，否则终端里的 aih grok/claude/... 会绕过 Toolkit 里设置的出口。
// 绑定损坏或池车道未就绪时失败关闭，不静默回落到宿主网络。
func (app *App) resolveLaunchEgress(
	ctx context.Context,
	plan providerlaunch.LaunchPlan,
) (providercli.RunOptions, runtimeegress.LaunchEgress, error) {
	native, ok := plan.Native()
	if !ok || app == nil || strings.TrimSpace(app.aiHomeDir) == "" {
		return providercli.RunOptions{}, runtimeegress.LaunchEgress{}, nil
	}
	providerID := strings.ToLower(strings.TrimSpace(native.ProviderID()))
	accountRef := strings.TrimSpace(native.AccountRef().String())
	if accountRef == "" {
		return providercli.RunOptions{}, runtimeegress.LaunchEgress{}, nil
	}
	egress, err := runtimeegress.ResolveAccountLaunchEgress(ctx, app.aiHomeDir, providerID, accountRef)
	if err != nil {
		return providercli.RunOptions{}, runtimeegress.LaunchEgress{}, fmt.Errorf(
			"账号出口不可用（%s / %s）: %w；请在 Toolkit 的网络设置里检查该账号出口，或恢复默认网络",
			providerID, accountRef, err,
		)
	}
	set, unset := egress.Env()
	return providercli.RunOptions{ExtraEnv: set, UnsetEnv: unset}, egress, nil
}

func buildLaunchRouteFact(providerID string, plan providerlaunch.LaunchPlan, launchEgress runtimeegress.LaunchEgress, gatewayBaseURL string, explicitServer bool) LaunchRouteFact {
	if gw, ok := plan.Gateway(); ok {
		ref := ""
		if pinned, hasPin := gw.PinnedAccount(); hasPin {
			ref = pinned.String()
		}
		base := strings.TrimSpace(gatewayBaseURL)
		label := "中转 " + base
		if explicitServer {
			label = "远端中转 " + base
		} else if ref == "" {
			label += "（动态选号）"
		}
		return LaunchRouteFact{
			Provider:    providerID,
			AccountRef:  ref,
			LaunchMode:  "relay",
			EgressMode:  "relay",
			RelayURL:    base,
			EgressLabel: label,
		}
	}
	if native, ok := plan.Native(); ok {
		if launchEgress.Bound {
			return LaunchRouteFact{
				Provider:    providerID,
				AccountRef:  native.AccountRef().String(),
				LaunchMode:  "native",
				EgressMode:  launchEgress.Mode,
				ProxyURL:    launchEgress.ProxyURL,
				EgressLabel: formatNativeEgressLabel(launchEgress.Mode, launchEgress.ProxyURL),
			}
		}
		return LaunchRouteFact{
			Provider:    providerID,
			AccountRef:  native.AccountRef().String(),
			LaunchMode:  "native",
			EgressMode:  "unbound",
			EgressLabel: "原生（默认网络）",
		}
	}
	return LaunchRouteFact{
		Provider:    providerID,
		LaunchMode:  "native",
		EgressMode:  "unbound",
		EgressLabel: "默认网络",
	}
}

func formatNativeEgressLabel(mode, proxyURL string) string {
	switch mode {
	case "pool":
		return "原生 → 出口池 " + proxyURL
	case "url":
		return "原生 → 外部代理 " + proxyURL
	case "system":
		return "原生 → 系统代理 " + proxyURL
	case "tun":
		return "原生 → 外部 TUN"
	case "direct":
		return "原生直连"
	case "ssh":
		return "原生 → SSH 出口"
	default:
		return "原生（默认网络）"
	}
}

// containsLaunchArgument 判断 argv 是否包含精确参数。
func containsLaunchArgument(arguments []string, target string) bool {
	for _, argument := range arguments {
		if argument == target {
			return true
		}
	}
	return false
}

// removeEnvName 从环境名列表里移除精确匹配项。
func removeEnvName(names []string, target string) []string {
	if len(names) == 0 {
		return names
	}
	filtered := make([]string, 0, len(names))
	for _, name := range names {
		if name != target {
			filtered = append(filtered, name)
		}
	}
	return filtered
}

// removeLaunchArgument 删除所有精确匹配的参数。
func removeLaunchArgument(arguments []string, target string) []string {
	if len(arguments) == 0 {
		return arguments
	}
	filtered := make([]string, 0, len(arguments))
	for _, argument := range arguments {
		if argument != target {
			filtered = append(filtered, argument)
		}
	}
	return filtered
}

// launchAccountIdentity 返回本次启动绑定的 Provider 与账号；账号池模式返回 false。
func launchAccountIdentity(plan providerlaunch.LaunchPlan) (string, string, bool) {
	if gateway, ok := plan.Gateway(); ok {
		if accountRef, pinned := gateway.PinnedAccount(); pinned {
			return strings.ToLower(strings.TrimSpace(gateway.ClientProviderID())), accountRef.String(), true
		}
		return "", "", false
	}
	if native, ok := plan.Native(); ok {
		accountRef := strings.TrimSpace(native.AccountRef().String())
		if accountRef == "" {
			// 匿名免费层没有账号身份，不能拿空 ref 去读账号级设置。
			return "", "", false
		}
		return strings.ToLower(strings.TrimSpace(native.ProviderID())), accountRef, true
	}
	return "", "", false
}

// ensureHostAuthCommand 是受管 Codex 认证命令自愈的唯一启动入口。
//
// 事实来源是子进程实际读取的 config.toml；失效时把 command 重指向当前 CLI，
// args 与其它内容保持不变。无法安全自愈时返回可操作的错误，避免 codex 的模糊报错。
func (app *App) ensureHostAuthCommand() error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("codex_host_auth_cli_unavailable: 无法解析当前 aih 可执行文件: %w", err)
	}
	result, err := codexhostauth.Ensure(codexConfigPath(app.codexHomeDir, app.lookupEnv), executable)
	if err != nil {
		return fmt.Errorf("受管 Codex Provider 配置不可用: %w", err)
	}
	if result.Changed && app.stderr != nil {
		_, _ = fmt.Fprintf(app.stderr, "[aih] 受管 Codex 认证命令已失效（%s），已更新为 %s。\n", result.PreviousCommand, result.Command)
	}
	return nil
}

// SupportsNativeCLI 报告一个 Provider 是否已由本组合根承接原生启动。
//
// 命令层（cmd/aih）用它决定统一动词（resume/fork）要不要按官方旗标改写；
// 与 supportedNativeCLIProvider 使用同一份名单，避免两处漂移。
func SupportsNativeCLI(providerID string) bool {
	return supportedNativeCLIProvider(providerID)
}

// supportsGatewayClient 报告该客户端 Provider 是否存在可执行的 Gateway Strategy。
func (app *App) supportsGatewayClient(providerID string) bool {
	if app == nil {
		return false
	}
	return app.gatewayCLIProviders[strings.ToLower(strings.TrimSpace(providerID))]
}

// supportsGatewayPool 报告 Provider 是否同时满足合同声明与组合根已注册的网关
// 启动策略；统一用它判定 pool/relay 是否可用。
func (app *App) supportsGatewayPool(providerID string) bool {
	if app == nil || app.catalog == nil || !app.supportsGatewayClient(providerID) {
		return false
	}
	return app.catalog.Supports(strings.ToLower(strings.TrimSpace(providerID)), providers.CapabilityGatewayProfile)
}

// rejectUnsupportedPool 处理显式 pool/relay 请求：先明确告知不支持并短路阻断，
// 交互式终端再询问是否切换到账号模式；非交互直接返回明确错误。
func (app *App) rejectUnsupportedPool(
	ctx context.Context,
	providerID string,
	arguments []string,
	gateway GatewayConfig,
	allowAccountRecovery bool,
) error {
	label := app.providerCLILabel(providerID)
	stderr := app.stderr
	if stderr == nil {
		stderr = io.Discard
	}
	if !app.interactive {
		return fmt.Errorf(
			"%w: %s 不支持 pool / BYOK 网关模式（没有可用的网关启动策略），已阻断启动；请改用账号模式：aih %s [<账号编号>]（首次使用先 aih %s login）",
			ErrInvalidRunRequest, label, providerID, providerID,
		)
	}
	_, _ = fmt.Fprintf(stderr, "[aih] %s 不支持 pool / BYOK 网关模式（没有可用的网关启动策略），已阻断本次启动。\n", label)
	_, _ = fmt.Fprint(stderr, "[aih] 是否切换到账号模式？[Y/n] ")
	answer, readErr := readConfirmation(app.stdin)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return fmt.Errorf("读取选择失败: %w", readErr)
	}
	if !confirmedSwitchToAccountMode(answer) {
		_, _ = fmt.Fprintln(stderr)
		_, _ = fmt.Fprintln(stderr, "[aih] 已取消启动。")
		return nil
	}
	rest := append([]string(nil), arguments[1:]...)
	return app.run(ctx, providerID, rest, gateway, allowAccountRecovery)
}

// confirmedSwitchToAccountMode 把空回车与常见肯定回答视为切换到账号模式。
func confirmedSwitchToAccountMode(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "", "y", "yes", "是", "好", "切换", "账号", "账号模式":
		return true
	default:
		return false
	}
}

// supportedGatewayCLIProvider 报告 Provider 合同的 go relay 承接能力（账号池/
// 跨 Provider 固定账号作为目标是否合法）；客户端 CLI 能否走 Gateway Relay
// 由组合根实际注册的 Strategy 决定（见 supportsGatewayClient）。
func supportedGatewayCLIProvider(providerID string) bool {
	// 以 Provider 合同的 go relay 承接能力为准：canonical（有完整上游适配器）或
	// relay（同协议透传）都算可用。硬编码 codex/claude/gemini + CodeBuddy 家族
	// 会漏掉 agy 这类 canonical 适配器，使 `aih gemini relay agy 1` 之类跨
	// Provider 固定账号被误判为「没有可用账号」。
	normalized := strings.ToLower(strings.TrimSpace(providerID))
	if normalized == "" {
		return false
	}
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return false
	}
	definition, found := catalog.Get(normalized)
	if !found {
		return false
	}
	host, ok := definition.RelayHosts[providers.RelayHostGo]
	if !ok || !host.Supported {
		return false
	}
	return host.Channel == providers.RelayChannelCanonical || host.Channel == providers.RelayChannelRelay
}

// Close 逆序释放单库等组合资源；重复调用保持幂等。
func (app *App) Close() error {
	if app == nil {
		return nil
	}
	app.closeOnce.Do(func() {
		for index := len(app.resources) - 1; index >= 0; index-- {
			app.closeErr = errors.Join(app.closeErr, app.resources[index].Close())
		}
	})
	return app.closeErr
}

// rejectOAuthRedirect 防止 OAuth Token 请求把敏感 Header 重定向到未审计主机。
func rejectOAuthRedirect(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

type agyOAuthClientCache struct {
	timeout    time.Duration
	mu         sync.Mutex
	clients    map[string]*http.Client
	transports []*http.Transport
}

func newAgyOAuthClientCache(timeout time.Duration) *agyOAuthClientCache {
	return &agyOAuthClientCache{
		timeout: timeout,
		clients: make(map[string]*http.Client),
	}
}

func (c *agyOAuthClientCache) Client(proxyURL string) *http.Client {
	key := strings.TrimSpace(proxyURL)
	c.mu.Lock()
	defer c.mu.Unlock()
	if client, ok := c.clients[key]; ok {
		return client
	}
	client, transport := newAgyOAuthEgressClient(key, c.timeout)
	c.clients[key] = client
	if transport != nil {
		c.transports = append(c.transports, transport)
	}
	return client
}

func (c *agyOAuthClientCache) Close() error {
	c.mu.Lock()
	transports := c.transports
	c.transports = nil
	c.clients = make(map[string]*http.Client)
	c.mu.Unlock()
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
	return nil
}

func newAgyOAuthEgressClient(proxyURL string, timeout time.Duration) (*http.Client, *http.Transport) {
	proxy := http.ProxyFromEnvironment
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" {
		proxy = nil
	} else if parsed, err := url.Parse(trimmed); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		if strings.EqualFold(parsed.Scheme, "socks5h") {
			cp := *parsed
			cp.Scheme = "socks5"
			parsed = &cp
		}
		proxy = http.ProxyURL(parsed)
	} else {
		proxy = func(*http.Request) (*url.URL, error) {
			return nil, errors.New("账号出口代理地址无效")
		}
	}
	transport := &http.Transport{
		Proxy:                 proxy,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     transport,
		CheckRedirect: rejectOAuthRedirect,
	}, transport
}

package aihserver

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/madou1217/ai_home/application/modelmetadata"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/accountrouting"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accountrefmap"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/modelcatalogsettings"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/transport/http/inprocesshttp"
	"github.com/madou1217/ai_home/internal/transport/http/webuichatapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisshapi"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// WebUIChatRuntimeBuildOptions 配置宿主层 Canonical Chat Runtime 服务的装配参数。
type WebUIChatRuntimeBuildOptions struct {
	// SettingsReader belongs to the host's AIHomeDir, never the optional chat DBPath.
	SettingsReader       *sql.DB
	WorkspaceSSH         *webuiremoteworkspace.Transports
	AIHomeDir            string
	HostHomeDir          string
	DBPath               string
	Catalog              *providers.Catalog
	ModelModalities      modelmetadata.Catalog
	AccountStore         chatruntime.AccountPoolReader
	NativeLaunchPreparer chatruntime.NativeLaunchPreparer
	// CodexGatewayAppServer supplies the app-server argv/env for gateway Work.
	CodexGatewayAppServer func() (args []string, env []string, err error)
	// Both dependencies remain nil until a paired owner transfer is authorized.
	LegacyNativeOwner       chatruntime.LegacyNativeRunOwner
	LegacyNativeMultiplexer chatruntime.LegacyNativeMultiplexer
	GatewayModels           chatruntime.GatewayModelReader
	ChatStreamer            chatruntime.ChatTurnStreamer
	ArtifactReader          chatruntime.ArtifactReader
	ApprovalCallbackURL     string
	OnSessionState          func(ctx context.Context, session *chatruntime.Session)
	Extensions              *chatruntime.ExtensionPipeline
}

// BuildWebUIChatRuntimeService 构造并初始化供 WebUI 管理入口复用的 Canonical Chat Runtime Service。
func BuildWebUIChatRuntimeService(
	ctx context.Context,
	opts WebUIChatRuntimeBuildOptions,
) (*chatruntime.Service, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hostHome := strings.TrimSpace(opts.HostHomeDir)
	if hostHome == "" {
		if home, err := os.UserHomeDir(); err == nil {
			hostHome = home
		}
	}
	var checkpoints chatruntime.WorkspaceCheckpointsOpener
	if strings.TrimSpace(opts.AIHomeDir) != "" {
		checkpoints = chatruntime.DefaultWorkspaceCheckpointsOpener(opts.AIHomeDir, hostHome, opts.WorkspaceSSH)
	}
	gatewayAccounts, _ := opts.AccountStore.(accountrouting.CandidateSource)
	// 模型启停设置与宿主快照的存储位置只由 AIHomeDir 决定（业务库 aih.db）；
	// opts.DBPath 是 Chat Runtime 自己的会话存储，绝不能拿来读模型目录。
	aiHomeDir := strings.TrimSpace(opts.AIHomeDir)
	dbPath := ""
	if aiHomeDir != "" {
		if resolved, pathErr := appstate.DatabasePath(aiHomeDir); pathErr == nil {
			dbPath = resolved
		}
	}
	var modelSettings chatruntime.ModelSettingsSource
	if dbPath != "" {
		modelSettings = modelcatalogsettings.Reader{DatabasePath: dbPath}
	}
	// 不注入 ModelSnapshotSource：那读的是 app_kv 的
	// cache:webui-models-snapshot.json，Node 时代遗留、Go 侧没有 writer，
	// 实测停更在 11-19。它在 ModelCatalogResolver 里只作「fallback / supplement」，
	// 而 account_models 已经覆盖了同一批数据（且更新到 11-21）；注入过期快照
	// 只会把已下线模型重新补回目录。端口保持空值即「无补充」，行为上是关闭。
	var accountRefs chatruntime.AccountRefTableSource
	if aiHomeDir != "" {
		accountRefs = accountrefmap.Dir{AIHomeDir: aiHomeDir}.WithReader(opts.SettingsReader)
	}
	legacyNative := chatruntime.NewLegacyNativeAdoptionManager(ctx, chatruntime.LegacyNativeAdoptionOptions{
		AIHomeDir:   strings.TrimSpace(opts.AIHomeDir),
		Owner:       opts.LegacyNativeOwner,
		Multiplexer: opts.LegacyNativeMultiplexer,
	})
	svc, err := chatruntime.NewService(ctx, chatruntime.ServiceOptions{
		DBPath:                 strings.TrimSpace(opts.DBPath),
		AIHomeDir:              strings.TrimSpace(opts.AIHomeDir),
		HostHomeDir:            hostHome,
		AccountStore:           opts.AccountStore,
		NativeLaunchPreparer:   opts.NativeLaunchPreparer,
		ClaudeWorkspaceTools:   webuisshapi.NewClaudeWorkspaceTools(aiHomeDir, hostHome, opts.WorkspaceSSH),
		RemoteTools:            webuisshapi.NewCodexWorkspaceTools(aiHomeDir, hostHome, opts.WorkspaceSSH),
		CodexGatewayAppServer:  opts.CodexGatewayAppServer,
		GatewayModels:          opts.GatewayModels,
		GatewayAccounts:        gatewayAccounts,
		ProviderCatalog:        opts.Catalog,
		MetadataIndex:          opts.ModelModalities,
		ModelSettings:          modelSettings,
		AccountRefs:            accountRefs,
		ChatStreamer:           opts.ChatStreamer,
		WorkspaceCheckpoints:   checkpoints,
		ArtifactReader:         opts.ArtifactReader,
		ApprovalCallbackURL:    strings.TrimSpace(opts.ApprovalCallbackURL),
		OnSessionState:         opts.OnSessionState,
		Extensions:             opts.Extensions,
		GetAdoptedNativeRun:    legacyNative.GetOrAdopt,
		CloseAdoptedNativeRuns: legacyNative.Close,
	})
	if err != nil {
		_ = legacyNative.Close()
		return nil, fmt.Errorf("初始化 Canonical Chat Runtime 失败: %w", err)
	}
	return svc, nil
}

// AttachWebUIChatRuntime 基于现有 webuichatapi.Handler 创建共享 Chat Runtime 服务并绑定双向端口。
func AttachWebUIChatRuntime(
	ctx context.Context,
	handler *webuichatapi.Handler,
	dependencies webuiRouteDependencies,
) (*chatruntime.Service, error) {
	if handler == nil {
		return nil, nil
	}
	var accountPool chatruntime.AccountPoolReader
	// 跳过 nil 指针，避免传入类型化 nil 接口。
	if dependencies.Store != nil {
		accountPool = dependencies.Store
	}
	// 审批桥优先指回本进程：Go 自己就有这条回环 ingress（窄入口，只放行 POST + 回环对端），
	// 绕道 Node 只会多一跳，还会让审批链在 Node 缺席时不可用。
	approvalCallbackURL := ""
	if trimmedSelfURL := strings.TrimRight(strings.TrimSpace(dependencies.SelfBaseURL), "/"); trimmedSelfURL != "" {
		approvalCallbackURL = trimmedSelfURL + "/v0/webui/internal/approval-request"
	} else if trimmedNodeURL := strings.TrimRight(strings.TrimSpace(dependencies.NodeBaseURL), "/"); trimmedNodeURL != "" {
		approvalCallbackURL = trimmedNodeURL + "/v0/webui/internal/approval-request"
	}
	stateStore := sessionevents.NewStateStore(sessionevents.StateStoreOptions{AIHomeDir: dependencies.AIHomeDir})
	onSessionState := func(ctx context.Context, session *chatruntime.Session) {
		if session == nil {
			return
		}
		// 项目 watch 只认 working/waiting；idle/closed 必须落 turn-completed 清掉活跃态。
		eventType := ""
		switch session.State {
		case "running", "waiting_input":
			eventType = "session:turn-started"
		case "idle", "closed":
			eventType = "session:turn-completed"
		default:
			return
		}
		now := time.Now()
		stateStore.Apply(sessionevents.StateEvent{
			EventID: fmt.Sprintf("chat:%s:%d:%s", session.SessionID, now.UnixNano(), eventType),
			Session: sessionevents.StateSession{
				Provider:    session.Provider,
				SessionID:   session.SessionID,
				ProjectPath: session.ProjectPath,
			},
			Source: "chat-runtime",
			Type:   eventType,
			At:     now.UnixMilli(),
		})
	}
	extensions, err := mailExtensions(dependencies.Mail)
	if err != nil {
		return nil, err
	}
	svc, err := BuildWebUIChatRuntimeService(ctx, WebUIChatRuntimeBuildOptions{
		SettingsReader:       dependencies.SettingsReader,
		WorkspaceSSH:         dependencies.WorkspaceSSH,
		AIHomeDir:            dependencies.AIHomeDir,
		HostHomeDir:          dependencies.HostHomeDir,
		Catalog:              dependencies.Catalog,
		ModelModalities:      dependencies.ModelModalities,
		AccountStore:         accountPool,
		NativeLaunchPreparer: dependencies.NativeWorkPreparer,
		CodexGatewayAppServer: func() ([]string, []string, error) {
			if provider, ok := dependencies.NativeWorkPreparer.(interface {
				CodexGatewayAppServer() ([]string, []string, error)
			}); ok {
				return provider.CodexGatewayAppServer()
			}
			return nil, nil, nil
		},
		GatewayModels: dependencies.ChatModels,
		ChatStreamer: &webuichatapi.GatewayChatTurnStreamer{
			Client:    &http.Client{Transport: inprocesshttp.NewTransport(dependencies.ChatGateway)},
			ClientKey: dependencies.ClientKey,
			BaseURL:   "http://aih-gateway.internal",
		},
		ApprovalCallbackURL: approvalCallbackURL,
		OnSessionState:      onSessionState,
		Extensions:          extensions,
	})
	if err != nil {
		return nil, err
	}
	handler.AttachRuntime(svc, nil)
	svc.StartRecovery(ctx)
	return svc, nil
}

// BuildWebUIChatRuntimeCollectionRoutes 返回不会与 mountWebUIChat("/v1/management/webui/chat/sessions/") 冲突的集合与产物路由。
func BuildWebUIChatRuntimeCollectionRoutes(handler *webuichatapi.Handler) ([]webuiRoute, error) {
	if handler == nil {
		return nil, nil
	}
	sessionsCollectionPath := strings.TrimSuffix(webuichatapi.ManagementCollectionPath, "/")
	return []webuiRoute{
		{
			Pattern: "GET " + sessionsCollectionPath,
			Handler: http.HandlerFunc(handler.ServeSessionsCollection),
		},
		{
			Pattern: "POST " + sessionsCollectionPath,
			Handler: http.HandlerFunc(handler.ServeSessionsCollection),
		},
		{
			Pattern: "GET " + webuichatapi.ArtifactCollectionPath + "{artifactId}",
			Handler: http.HandlerFunc(handler.ServeArtifact),
		},
		{
			// 浏览器产物下载入口：处理器已识别 /v0 前缀，直接挂载即可。
			Pattern: "GET /v0/webui/chat/artifacts/{artifactId}",
			Handler: http.HandlerFunc(handler.ServeArtifact),
		},
	}, nil
}

// buildWebUIChatRuntimeRoutes 遵循 webui_*_routes 统一装配签名；集合路由复用共享 *webuichatapi.Handler。
func buildWebUIChatRuntimeRoutes(dependencies webuiRouteDependencies) ([]webuiRoute, error) {
	return buildWebUIChatRuntimeRoutesWithHandler(dependencies, nil)
}

func buildWebUIChatRuntimeRoutesWithHandler(
	dependencies webuiRouteDependencies,
	handler *webuichatapi.Handler,
) ([]webuiRoute, error) {
	if dependencies.Authorizer == nil || handler == nil {
		return nil, nil
	}
	return BuildWebUIChatRuntimeCollectionRoutes(handler)
}

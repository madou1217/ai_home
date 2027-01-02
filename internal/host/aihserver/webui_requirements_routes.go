package aihserver

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/adapters/requirementstore"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/requirementruntime"
	"github.com/madou1217/ai_home/internal/transport/http/inprocesshttp"
	"github.com/madou1217/ai_home/internal/transport/http/webuirequirementsapi"
)

// requirementsRuntime 持有需求存储、调度循环与执行器。
type requirementsRuntime struct {
	store      *requirementstore.Store
	scheduler  *requirementruntime.Scheduler
	dispatcher *requirementruntime.WorkDispatcher
	handler    *webuirequirementsapi.Handler
}

// Close 先停调度循环，再关闭独立 SQLite 连接。
func (runtime *requirementsRuntime) Close() error {
	if runtime == nil {
		return nil
	}
	if runtime.scheduler != nil {
		runtime.scheduler.Stop()
	}
	if runtime.handler != nil {
		runtime.handler.Close()
	}
	if runtime.dispatcher != nil {
		runtime.dispatcher.StopStageRenewals()
	}
	if runtime.store != nil {
		return runtime.store.Close()
	}
	return nil
}

// newRequirementsRuntime 装配需求管理与调度器。
//
// 模型与执行目标由调度器设置决定；设置只保存用户从真实目录选中的值，
// 不再注入任何 Provider/Model 默认值。需求直接引用 Work 工作区路径，
// 执行会话与手工 Work 会话同一套 runtime。
func newRequirementsRuntime(ctx context.Context, dependencies webuiRouteDependencies, chat *chatruntime.Service) (*requirementsRuntime, []webuiRoute, error) {
	store, err := requirementstore.Open(ctx, dependencies.AIHomeDir)
	if err != nil {
		return nil, nil, err
	}
	modelClient := &requirementruntime.GatewayModelClient{
		Client: &http.Client{
			Transport: inprocesshttp.NewTransport(dependencies.TranslationGateway),
			Timeout:   180 * time.Second,
		},
		BaseURL:   "http://aih-gateway.internal",
		ClientKey: dependencies.ClientKey,
	}
	service := requirements.NewService(store, modelClient, time.Now)
	service.SetSubmitter(requirementruntime.NewCheckpointSubmitter(dependencies.AIHomeDir, dependencies.HostHomeDir))
	readOrchestrationCatalog := func(callCtx context.Context) requirements.OrchestrationCatalog {
		return buildRequirementsOrchestrationCatalog(
			callCtx,
			dependencies.AIHomeDir,
			dependencies.ModelModalities,
			dependencies.ModelAliasDisplay,
			dependencies.ChatModels,
		)
	}
	service.SetEmbeddedEffortResolver(func(callCtx context.Context) map[string]string {
		return readOrchestrationCatalog(callCtx).EmbeddedEffortMap()
	})
	dispatcher := requirementruntime.NewWorkDispatcher(
		chat,
		dependencies.Store,
		dependencies.AIHomeDir,
		dependencies.HostHomeDir,
		func() string { return dependencies.SelfBaseURL },
		dependencies.ManagementKey,
		func(requirementID string, update requirements.ProgressUpdate) {
			progressCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			service.ApplyProgress(progressCtx, requirementID, update)
		},
	)
	service.SetStageRuntime(dispatcher)
	dispatcher.OnLoopTurnCompleted = func(requirementID, sessionID, turnID, final string, hadWork, recovery bool) (bool, func()) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		handled, revision := service.SettleLoopTurn(ctx, requirementID, sessionID, turnID, final, hadWork, recovery)
		cancel()
		if revision == 0 {
			return handled, nil
		}
		return handled, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
			defer cancel()
			service.ResumeSettledLoop(ctx, dispatcher, requirementID, sessionID, turnID, revision)
		}
	}
	dispatcher.MirrorClient = &requirementruntime.MirrorClient{
		BaseURL:       func() string { return dependencies.SelfBaseURL },
		ManagementKey: dependencies.ManagementKey,
		HTTPClient:    &http.Client{Timeout: 10 * time.Minute},
	}
	serverProfiles := requirementServerProfiles{home: dependencies.AIHomeDir}
	dispatcher.RemoteChats = &requirementruntime.RemoteChatFactory{
		Profiles:   serverProfiles,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
	}
	scheduler := requirementruntime.NewScheduler(service, dispatcher, time.Now)
	scheduler.AIHomeDir = dependencies.AIHomeDir
	scheduler.Inspector = chat
	scheduler.RemoteInspector = func(ctx context.Context, profileID string) (requirementruntime.SessionInspector, error) {
		return dispatcher.RemoteChats.For(ctx, profileID)
	}
	handler, handlerErr := webuirequirementsapi.NewHandler(dependencies.Authorizer, service, scheduler, dispatcher)
	if handlerErr != nil {
		_ = store.Close()
		return nil, nil, handlerErr
	}
	handler.Servers = serverProfiles.List
	handler.OrchestrationCatalog = readOrchestrationCatalog
	dispatcher.SetStageCredentials(ctx, dependencies.StageCredentials, service.Notify)
	runtime := &requirementsRuntime{store: store, scheduler: scheduler, dispatcher: dispatcher, handler: handler}
	scheduler.Start(ctx)
	return runtime, []webuiRoute{
		{Pattern: webuirequirementsapi.Path, Handler: handler},
		{Pattern: webuirequirementsapi.Path + "/", Handler: handler},
	}, nil
}

var _ io.Closer = (*requirementsRuntime)(nil)

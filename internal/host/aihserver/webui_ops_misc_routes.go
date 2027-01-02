package aihserver

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/accountoutcomes"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accountactivity"
	"github.com/madou1217/ai_home/internal/host/sessioninventory"
	"github.com/madou1217/ai_home/internal/runtime/codexresetcredit"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
	"github.com/madou1217/ai_home/internal/runtime/scheduledtasks"
	"github.com/madou1217/ai_home/internal/runtime/taskhub"
	"github.com/madou1217/ai_home/internal/runtime/todolist"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
	"github.com/madou1217/ai_home/internal/transport/http/failureprovenanceapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountoutcomesapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicodexresetcreditapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuinativeapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuischeduledtasksapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiserverrestartapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuitasksapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuitodolistapi"
)

// webuiOpsMiscPorts 允许组合根或测试注入共享作业池与外部端口。
type webuiOpsMiscPorts struct {
	Hub                *taskhub.Hub
	EnvironmentJobs    *environment.JobManager
	ActivityService    *accountactivity.Service
	ActivityAccounts   accountactivity.AccountLister
	ScheduledTasks     *scheduledtasks.Service
	SkipSchedulerStart bool
	CodexTransport     codexresetcredit.Transport
	ServerRestarter    webuiserverrestartapi.Restarter
	OnResetConfirmed   func(ctx context.Context, accountRef string)
}

func activityCatalogFor(dependencies webuiRouteDependencies) *accountactivity.Catalog {
	catalog := accountactivity.BuiltinCatalog()
	if dependencies.PluginHostService != nil {
		return catalog.WithPlugins(dependencies.PluginHostService.ListAccountActivities)
	}
	return catalog
}

// pluginActivityExecutor 把 account.activity 的单账号与批量协议接到插件宿主。
type pluginActivityExecutor struct {
	host   *pluginhost.Service
	broker accountactivity.AccountRequester
}

func (executor pluginActivityExecutor) Execute(ctx context.Context, req accountactivity.ExecutionRequest) (map[string]any, error) {
	return executor.host.RunAccountActivity(ctx, req, executor.broker)
}

func (executor pluginActivityExecutor) ExecuteBatch(ctx context.Context, req accountactivity.BatchExecutionRequest) ([]map[string]any, error) {
	return executor.host.RunAccountActivityBatch(ctx, req, executor.broker)
}

func newNativeActivityExecutor(dependencies webuiRouteDependencies) accountactivity.Executor {
	broker := accountactivity.NewAccountRequestBroker(dependencies.AIHomeDir, dependencies.HostHomeDir, runtimeegress.NewAccountResolver(dependencies.AIHomeDir))
	var pluginExecutor accountactivity.Executor
	if host := dependencies.PluginHostService; host != nil {
		pluginExecutor = pluginActivityExecutor{host: host, broker: broker}
	}
	return accountactivity.NewNativeExecutor(accountactivity.NativeExecutorOptions{
		AIHomeDir:      dependencies.AIHomeDir,
		HostHomeDir:    dependencies.HostHomeDir,
		Catalog:        activityCatalogFor(dependencies),
		PluginExecutor: pluginExecutor,
		EgressResolver: runtimeegress.NewAccountResolver(dependencies.AIHomeDir),
		OnClaimed: func(_ context.Context, _ string, accountRef string, result map[string]any) {
			usageSvc := dependencies.UsageService
			if usageSvc == nil || result == nil {
				return
			}
			status, _ := result["status"].(string)
			normalizedStatus := strings.ToLower(strings.TrimSpace(status))
			if normalizedStatus != "claimed" && normalizedStatus != "already_claimed" {
				return
			}
			ref, parseErr := accountcore.ParseAccountRef(strings.TrimSpace(accountRef))
			if parseErr != nil {
				return
			}
			go func() {
				refreshCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_, _ = usageSvc.RefreshUsage(refreshCtx, ref)
			}()
		},
	})
}

// buildWebUIOpsMiscRoutes 装配运维与杂项 WebUI 管理路由：
//   - 账号请求结果汇总视图（/v1/management/webui/account-outcomes）
//   - 统一活跃任务队列与 watch（/v1/management/webui/tasks*）
//   - 计划任务调度与运行记录（/v1/management/webui/scheduled-tasks*）
//   - Codex 额度重置卡与幂等消费（/v1/management/webui/accounts/codex/*）
//   - server 配置重启触发（/v1/management/webui/server/restart）
func buildWebUIOpsMiscRoutes(dependencies webuiRouteDependencies) ([]webuiRoute, error) {
	return buildWebUIOpsMiscRoutesWithPorts(dependencies, webuiOpsMiscPorts{})
}

func buildWebUIOpsMiscRoutesWithPorts(
	dependencies webuiRouteDependencies,
	ports webuiOpsMiscPorts,
) ([]webuiRoute, error) {
	aiHome := strings.TrimSpace(dependencies.AIHomeDir)
	hostHome := strings.TrimSpace(dependencies.HostHomeDir)
	if aiHome == "" && hostHome != "" {
		aiHome = filepath.Join(hostHome, ".ai_home")
	}

	// 跳过 nil *sqliteaccount.Store 指针，避免传入类型化 nil accountoutcomes.Reader。
	var goOutcomes accountoutcomes.Reader
	if dependencies.Store != nil {
		goOutcomes = dependencies.Store
	}
	outcomesHandler, err := webuiaccountoutcomesapi.NewHandler(webuiaccountoutcomesapi.Dependencies{
		Authorizer: dependencies.Authorizer,
		GoOutcomes: goOutcomes,
		AIHomeDir:  aiHome,
	})
	if err != nil {
		return nil, fmt.Errorf("创建账号结果汇总接口失败: %w", err)
	}

	// Resolve the same host as `aih ss`, including AIH_HOST_HOME inside a projection.
	sessionHome := strings.TrimSpace(webUIAppHostHome(dependencies))
	nativeSessionsHandler, err := webuinativeapi.NewHandler(webuinativeapi.Dependencies{
		Authorizer: dependencies.Authorizer,
		AIHomeDir:  aiHome,
		ReadSessions: func(ctx context.Context) ([]byte, error) {
			return sessioninventory.ReadWindowsJSONWithProtocol(ctx, aiHome, sessionHome, dependencies.TerminalHandler.NativeRows, dependencies.SessionProtocol)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建原生会话清单接口失败: %w", err)
	}

	hub := ports.Hub
	if hub == nil {
		hub = taskhub.NewHub()
	}
	if ports.EnvironmentJobs != nil {
		taskhub.AttachEnvironmentJobs(context.Background(), hub, ports.EnvironmentJobs)
	}

	activityAccounts := ports.ActivityAccounts
	if activityAccounts == nil && aiHome != "" {
		lister, listerErr := accountactivity.NewCredentialAccountLister(aiHome)
		if listerErr != nil {
			return nil, fmt.Errorf("创建计划任务账号来源失败: %w", listerErr)
		}
		activityAccounts = lister
	}

	activitySvc := ports.ActivityService
	if activitySvc != nil {
		taskhub.AttachAccountActivityJobs(hub, activitySvc.Jobs())
	} else if activityAccounts != nil {
		activityJobs := accountactivity.NewJobManager(time.Now, taskhub.AccountActivityChangedHandler(hub))
		createdActivitySvc, svcErr := accountactivity.NewService(accountactivity.ServiceDependencies{
			Catalog:  activityCatalogFor(dependencies),
			Accounts: activityAccounts,
			Executor: newNativeActivityExecutor(dependencies),
			Jobs:     activityJobs,
			Now:      time.Now,
		})
		if svcErr != nil {
			return nil, fmt.Errorf("创建计划任务账号活动服务失败: %w", svcErr)
		}
		activitySvc = createdActivitySvc
		taskhub.AttachAccountActivityJobs(hub, activitySvc.Jobs())
	}

	tasksHandler, err := webuitasksapi.NewHandler(webuitasksapi.Dependencies{
		Authorizer: dependencies.Authorizer,
		Hub:        hub,
	})
	if err != nil {
		return nil, fmt.Errorf("创建任务队列接口失败: %w", err)
	}

	// nil 接口保护：未显式传入 Restarter 且 AIHomeDir 为空时保持 nil，让 Handler 明确回 503。
	restarter := ports.ServerRestarter
	if restarter == nil {
		if nativeRestarter := webuiserverrestartapi.NewNativeRestarter(webuiserverrestartapi.NativeRestarterOptions{
			AIHomeDir:       aiHome,
			RequestShutdown: dependencies.RequestShutdown,
		}); nativeRestarter != nil {
			restarter = nativeRestarter
		}
	}
	serverRestartHandler, err := webuiserverrestartapi.NewHandler(webuiserverrestartapi.Dependencies{
		Authorizer: dependencies.Authorizer,
		Restarter:  restarter,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 server 重启接口失败: %w", err)
	}
	failureProvenanceHandler, err := failureprovenanceapi.NewHandler(dependencies.Authorizer)
	if err != nil {
		return nil, fmt.Errorf("创建失败命中接口失败: %w", err)
	}

	routes := []webuiRoute{
		{Pattern: "GET " + webuiaccountoutcomesapi.Path, Handler: outcomesHandler},
		{Pattern: "GET " + webuinativeapi.GlobalSessionsPath, Handler: nativeSessionsHandler},
		// 浏览器数据面直接由 Go 应答。
		{Pattern: "GET " + webuiaccountoutcomesapi.PublicPath, Handler: webuiaccountoutcomesapi.NewPublicAlias(outcomesHandler)},
		{Pattern: "GET " + webuitasksapi.Path, Handler: tasksHandler},
		{Pattern: "GET " + webuitasksapi.WatchPath, Handler: tasksHandler},
		{Pattern: "POST " + webuiserverrestartapi.Path, Handler: serverRestartHandler},
		{Pattern: "GET " + failureprovenanceapi.HitsPath, Handler: http.HandlerFunc(failureProvenanceHandler.ServeHits)},
		{Pattern: "GET " + failureprovenanceapi.WebUIHitsPath, Handler: http.HandlerFunc(failureProvenanceHandler.ServeHits)},
		{Pattern: "GET " + failureprovenanceapi.SemanticsPath, Handler: http.HandlerFunc(failureProvenanceHandler.ServeSemantics)},
		{Pattern: "GET " + failureprovenanceapi.WebUISemanticsPath, Handler: http.HandlerFunc(failureProvenanceHandler.ServeSemantics)},
	}

	scheduledSvc := ports.ScheduledTasks
	if scheduledSvc == nil && aiHome != "" {
		activityCatalog := activityCatalogFor(dependencies)
		if activitySvc != nil {
			activityCatalog = activitySvc.Catalog()
		}
		createdScheduledSvc, schedErr := scheduledtasks.NewService(scheduledtasks.ServiceDependencies{
			AIHomeDir:        aiHome,
			Catalog:          activityCatalog,
			ActivityService:  activitySvc,
			ActivityAccounts: activityAccounts,
			PluginTasks:      dependencies.PluginHostService,
			Now:              time.Now,
		})
		if schedErr != nil {
			return nil, fmt.Errorf("创建计划任务服务失败: %w", schedErr)
		}
		if !ports.SkipSchedulerStart {
			createdScheduledSvc.Start()
		}
		scheduledSvc = createdScheduledSvc
	}
	if dependencies.uninstall != nil {
		dependencies.uninstall.hub = hub
		dependencies.uninstall.scheduled = scheduledSvc
	}
	if scheduledSvc != nil {
		scheduledHandler, schedHandlerErr := webuischeduledtasksapi.NewHandler(webuischeduledtasksapi.Dependencies{
			Authorizer: dependencies.Authorizer,
			Service:    scheduledSvc,
		})
		if schedHandlerErr != nil {
			return nil, fmt.Errorf("创建计划任务接口失败: %w", schedHandlerErr)
		}
		routes = append(routes,
			webuiRoute{Pattern: "GET " + webuischeduledtasksapi.TasksPath, Handler: scheduledHandler},
			webuiRoute{Pattern: "POST " + webuischeduledtasksapi.TasksPath, Handler: scheduledHandler},
			webuiRoute{Pattern: "GET " + webuischeduledtasksapi.RecordsPath, Handler: scheduledHandler},
			webuiRoute{Pattern: "POST " + webuischeduledtasksapi.PreviewPath, Handler: scheduledHandler},
			webuiRoute{Pattern: "POST " + webuischeduledtasksapi.ActionPrefix + "{taskId}/run", Handler: scheduledHandler},
			webuiRoute{Pattern: "POST " + webuischeduledtasksapi.ActionPrefix + "{taskId}/toggle", Handler: scheduledHandler},
			webuiRoute{Pattern: "POST " + webuischeduledtasksapi.ActionPrefix + "{taskId}/delete", Handler: scheduledHandler},
		)
	}

	if aiHome != "" {
		transport := ports.CodexTransport
		if transport == nil {
			var creds codexresetcredit.CredentialReader
			if dependencies.Store != nil {
				creds = dependencies.Store
			}
			transport = &codexresetcredit.StdioTransport{
				AIHomeDir:   aiHome,
				HostHomeDir: hostHome,
				Credentials: creds,
			}
		}
		onResetConfirmed := ports.OnResetConfirmed
		if onResetConfirmed == nil && dependencies.UsageService != nil {
			usageSvc := dependencies.UsageService
			onResetConfirmed = func(ctx context.Context, accountRef string) {
				ref, parseErr := accountcore.ParseAccountRef(accountRef)
				if parseErr != nil {
					return
				}
				// 已确认的重置成功后只触发一次可信用量刷新；刷新失败不能把消费改写为失败。
				_, _ = usageSvc.RefreshUsage(ctx, ref)
			}
		}
		codexResetSvc, resetErr := codexresetcredit.NewService(codexresetcredit.ServiceDependencies{
			AIHomeDir:        aiHome,
			Transport:        transport,
			OnResetConfirmed: onResetConfirmed,
		})
		if resetErr != nil {
			return nil, fmt.Errorf("创建 Codex 重置卡服务失败: %w", resetErr)
		}
		codexResetHandler, resetHandlerErr := webuicodexresetcreditapi.NewHandler(webuicodexresetcreditapi.Dependencies{
			Authorizer: dependencies.Authorizer,
			Service:    codexResetSvc,
			Inventory:  dependencies.CodexInventory,
		})
		if resetHandlerErr != nil {
			return nil, fmt.Errorf("创建 Codex 重置卡接口失败: %w", resetHandlerErr)
		}
		// 重置卡「到期前自动使用」调度器：只处理账号显式启用的自动重置。
		// 与计划任务同源：未停用时随服务启动，进程退出即结束。
		if !ports.SkipSchedulerStart {
			autoScheduler := codexresetcredit.NewAutoScheduler(codexResetSvc, 0, func(line string) {
				log.Printf("%s", line)
			})
			autoScheduler.Start()
		}
		routes = append(routes,
			webuiRoute{Pattern: "GET " + webuicodexresetcreditapi.ListPatternPrefix + "{accountRef}/reset-credits", Handler: codexResetHandler},
			webuiRoute{Pattern: "POST " + webuicodexresetcreditapi.ListPatternPrefix + "{accountRef}/reset-credits/consume", Handler: codexResetHandler},
			webuiRoute{Pattern: "GET " + webuicodexresetcreditapi.ListPatternPrefix + "{accountRef}/reset-operations/{operationId}", Handler: codexResetHandler},
			webuiRoute{Pattern: "GET " + webuicodexresetcreditapi.ListPatternPrefix + "{accountRef}/reset-operations/{operationId}/watch", Handler: codexResetHandler},
			webuiRoute{Pattern: "POST " + webuicodexresetcreditapi.ListPatternPrefix + "{accountRef}/reset-operations/{operationId}/reconcile", Handler: codexResetHandler},
			webuiRoute{Pattern: "GET " + webuicodexresetcreditapi.ListPatternPrefix + "{accountRef}/reset-auto", Handler: codexResetHandler},
			webuiRoute{Pattern: "PUT " + webuicodexresetcreditapi.ListPatternPrefix + "{accountRef}/reset-auto", Handler: codexResetHandler},
			webuiRoute{Pattern: "POST " + webuicodexresetcreditapi.ListPatternPrefix + "{accountRef}/reset-auto/run", Handler: codexResetHandler},
		)
	}

	if aiHome != "" {
		if todoStore, todoErr := todolist.New(aiHome); todoErr == nil {
			if todoHandler, todoHandlerErr := webuitodolistapi.NewHandler(webuitodolistapi.Dependencies{
				Authorizer: dependencies.Authorizer,
				Store:      todoStore,
			}); todoHandlerErr == nil {
				routes = append(routes,
					webuiRoute{Pattern: "GET " + webuitodolistapi.BasePath, Handler: todoHandler},
					webuiRoute{Pattern: "POST " + webuitodolistapi.SyncPath, Handler: todoHandler},
					webuiRoute{Pattern: "POST " + webuitodolistapi.TasksPath, Handler: todoHandler},
					webuiRoute{Pattern: "PATCH " + webuitodolistapi.TaskPrefix + "{id}", Handler: todoHandler},
					webuiRoute{Pattern: "PUT " + webuitodolistapi.TaskPrefix + "{id}", Handler: todoHandler},
					webuiRoute{Pattern: "DELETE " + webuitodolistapi.TaskPrefix + "{id}", Handler: todoHandler},
					webuiRoute{Pattern: "POST " + webuitodolistapi.GroupsPath, Handler: todoHandler},
					webuiRoute{Pattern: "DELETE " + webuitodolistapi.GroupPrefix + "{id}", Handler: todoHandler},
					webuiRoute{Pattern: "GET " + webuitodolistapi.WatchPath, Handler: todoHandler},
				)
			}
		}
	}

	return routes, nil
}

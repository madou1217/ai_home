package aihserver

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/accountrefmap"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/modelcatalogsettings"
	"github.com/madou1217/ai_home/internal/transport/http/webuifsaccessapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifsmediaapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifsreadapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifstreeapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifstrustapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuigitapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiprojectsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiprojectswriteapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuipublicalias"
	"github.com/madou1217/ai_home/internal/transport/http/webuiworkspacefsapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiworkspacegitapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiworkspacemodelsapi"
	"github.com/madou1217/ai_home/internal/webuifile"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// buildWebUIProjectsFSRoutes 装配项目写操作/浏览、工作区统一文件系统、工作区 Git
// 以及工作区模型目录管理路由。
//
// 写操作（browse/open/remove/pick）持久化在 app-state.db 并在变更后通知本机
// /projects/watch 订阅者；workspace/{fs,git} 在 Go 内统一承接本机项目（含手动打开
// 且位于宿主 HOME 之外的目录）与远程工作区影子目录。只按请求的根查询实时登记。
func buildWebUIProjectsFSRoutes(dependencies webuiRouteDependencies) ([]webuiRoute, error) {
	aiHome := strings.TrimSpace(dependencies.AIHomeDir)
	hostHome := strings.TrimSpace(dependencies.HostHomeDir)
	if aiHome == "" && hostHome != "" {
		aiHome = filepath.Join(hostHome, ".ai_home")
	}

	projectsWrite, err := webuiprojectswriteapi.NewHandler(webuiprojectswriteapi.Dependencies{
		Authorizer:  dependencies.Authorizer,
		HostHomeDir: hostHome,
		AiHomeDir:   aiHome,
		OnChanged: func(ctx context.Context) {
			webuiprojectsapi.NotifyWatchers(ctx, aiHome)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建项目写接口失败: %w", err)
	}

	trustSource, err := webuifstrustapi.OpenSource(aiHome)
	if err != nil {
		return nil, fmt.Errorf("创建工作区可信目录数据源失败: %w", err)
	}
	var dial webuiremoteworkspace.DialFunc
	if dependencies.WorkspaceSSH != nil {
		dial = dependencies.WorkspaceSSH.Dial
	}
	remoteSvc := webuiremoteworkspace.NewService(aiHome, hostHome, dial)

	workspaceFS, err := webuiworkspacefsapi.NewHandler(webuiworkspacefsapi.Dependencies{
		Operations:  dependencies.WorkspaceOperations,
		Authorizer:  dependencies.Authorizer,
		HostHomeDir: hostHome,
		AiHomeDir:   aiHome,
		FS:          webuifile.OSFS{},
		TrustSource: trustSource,
		Remote:      remoteSvc,
	})
	if err != nil {
		return nil, fmt.Errorf("创建工作区文件接口失败: %w", err)
	}

	workspaceGit, err := webuiworkspacegitapi.NewHandler(webuiworkspacegitapi.Dependencies{
		Operations:  dependencies.WorkspaceOperations,
		Authorizer:  dependencies.Authorizer,
		HostHomeDir: hostHome,
		AiHomeDir:   aiHome,
		Remote:      remoteSvc,
	})
	if err != nil {
		return nil, fmt.Errorf("创建工作区 Git 接口失败: %w", err)
	}

	routes := []webuiRoute{
		{Pattern: "POST " + webuiprojectswriteapi.BrowsePath, Handler: projectsWrite},
		{Pattern: "POST " + webuiprojectswriteapi.OpenPath, Handler: projectsWrite},
		{Pattern: "POST " + webuiprojectswriteapi.RemovePath, Handler: projectsWrite},
		{Pattern: "POST " + webuiprojectswriteapi.PickPath, Handler: projectsWrite},
		// 浏览器数据面：/v0/webui/fs/* 映射到 workspace/fs/*（模块名不同，语义同一份）。
		{Pattern: "GET /v0/webui/fs/access", Handler: webuipublicalias.Rewrite("/v0/webui/fs", "/v1/management/webui/workspace/fs", workspaceFS)},
		{Pattern: "GET /v0/webui/fs/read", Handler: webuipublicalias.Rewrite("/v0/webui/fs", "/v1/management/webui/workspace/fs", workspaceFS)},
		{Pattern: "GET /v0/webui/fs/media", Handler: webuipublicalias.Rewrite("/v0/webui/fs", "/v1/management/webui/workspace/fs", workspaceFS)},
		{Pattern: "POST /v0/webui/fs/trust", Handler: webuipublicalias.Rewrite("/v0/webui/fs", "/v1/management/webui/workspace/fs", workspaceFS)},
		{Pattern: "GET " + webuiworkspacefsapi.AccessPath, Handler: workspaceFS},
		{Pattern: "GET " + webuiworkspacefsapi.ReadPath, Handler: workspaceFS},
		{Pattern: "GET " + webuiworkspacefsapi.TreePath, Handler: workspaceFS},
		{Pattern: "GET " + webuiworkspacefsapi.MediaPath, Handler: workspaceFS},
		{Pattern: "POST " + webuiworkspacefsapi.TrustPath, Handler: workspaceFS},
		{Pattern: "GET " + webuiworkspacegitapi.SummaryPath, Handler: workspaceGit},
		{Pattern: "GET " + webuiworkspacegitapi.DiffPath, Handler: workspaceGit},
		{Pattern: "GET " + webuiworkspacegitapi.WorktreesPath, Handler: workspaceGit},
	}

	// 模型目录读取依赖 SQLite 账号库；跳过 nil 指针，避免传入类型化 nil 接口。
	if dependencies.Store != nil {
		// 设置与引用映射的适配器只在组合层构造：handler 只持有只读端口。
		// 两者都在每次请求时按 aih.db 读取，运行期新增的账号链接因此立即可见。
		var settingsReader webuiworkspacemodelsapi.SettingsReader
		if dbPath, pathErr := appstate.DatabasePath(aiHome); pathErr == nil {
			settingsReader = modelcatalogsettings.Reader{DatabasePath: dbPath}
		}
		workspaceModels, err := webuiworkspacemodelsapi.NewHandler(webuiworkspacemodelsapi.Dependencies{
			Authorizer:     dependencies.Authorizer,
			Store:          dependencies.Store,
			ModelRefresher: dependencies.ModelRefresher,
			MetadataIndex:  dependencies.ModelModalities,
			Settings:       settingsReader,
			Refs:           accountrefmap.Dir{AIHomeDir: aiHome},
		})
		if err != nil {
			return nil, fmt.Errorf("创建工作区模型目录接口失败: %w", err)
		}
		routes = append(routes,
			webuiRoute{
				Pattern: "GET " + webuiworkspacemodelsapi.Path,
				Handler: workspaceModels,
			},
			// 浏览器数据面：/v0/webui/models 映射到 workspace/models。
			webuiRoute{
				Pattern: "GET /v0/webui/models",
				Handler: webuipublicalias.Rewrite("/v0/webui/models", "/v1/management/webui/workspace/models", workspaceModels),
			},
		)
	}

	return routes, nil
}

// Preserve the host handlers' local authorization and error contracts. A
// shadow is only an identity, never a local file tree or Git checkout. The
// public /v0 aliases are derived later from these same management routes.
func routeRemoteWorkspaceReads(routes, workspace []webuiRoute, deps webuiRouteDependencies) {
	aiHome := strings.TrimSpace(deps.AIHomeDir)
	if aiHome == "" && deps.HostHomeDir != "" {
		aiHome = filepath.Join(deps.HostHomeDir, ".ai_home")
	}
	targets := map[string]string{
		"GET " + webuifsmediaapi.Path:                         webuiworkspacefsapi.MediaPath,
		"GET " + webuifsreadapi.Path:                          webuiworkspacefsapi.ReadPath,
		"GET " + webuifsaccessapi.Path:                        webuiworkspacefsapi.AccessPath,
		"GET " + webuifstreeapi.Path:                          webuiworkspacefsapi.TreePath,
		"GET " + webuigitapi.Path + webuigitapi.SummarySuffix: webuiworkspacegitapi.SummaryPath,
		"GET " + webuigitapi.Path + webuigitapi.DiffSuffix:    webuiworkspacegitapi.DiffPath,
	}
	for i, route := range routes {
		path, ok := targets[route.Pattern]
		if !ok {
			continue
		}
		for _, target := range workspace {
			if target.Pattern != "GET "+path {
				continue
			}
			// Local Git has its own authorization policy and receipt scope.
			// Local file handlers do not yet accept receipts; never let them
			// misinterpret a poll for a remote file as a fresh local read.
			localGit := path == webuiworkspacegitapi.SummaryPath || path == webuiworkspacegitapi.DiffPath
			remote := webuipublicalias.RewritePath(path, target.Handler)
			routes[i].Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if _, reserved := webuiremoteworkspace.ParseShadowProject(aiHome, q.Get("projectPath")); reserved || (!localGit && q.Has("operationId")) {
					remote.ServeHTTP(w, r)
					return
				}
				route.Handler.ServeHTTP(w, r)
			})
			break
		}
	}
}

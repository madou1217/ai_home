package aihserver

import (
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/sshremote"
	"github.com/madou1217/ai_home/internal/transport/http/webuisshapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisshconfigapi"
)

// buildWebUISSHPConfigRoutes 装配 WebUI ~/.ssh/config 可视化读取、保存与链路探测。
//
// 探测复用 sshremote.Prober 与共享 host-key 信任；读取/写入使用主机真实 HOME
// 下的 ~/.ssh/config，不触碰沙箱账号投影目录。
func buildWebUISSHPConfigRoutes(dependencies webuiRouteDependencies) ([]webuiRoute, error) {
	hostHome := strings.TrimSpace(dependencies.HostHomeDir)
	var prober webuisshconfigapi.Prober
	if hostHome != "" {
		prober = sshremote.Prober{
			HomeDir:         hostHome,
			HostKeyCallback: webuisshapi.AppStateHostKeyCallback(dependencies.AIHomeDir, hostHome),
		}
	}
	handler, err := webuisshconfigapi.NewHandler(webuisshconfigapi.Dependencies{
		Authorizer:  dependencies.Authorizer,
		HostHomeDir: hostHome,
		Prober:      prober,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 SSH 配置管理接口失败: %w", err)
	}
	sourceRoutes := handler.Routes()
	routes := make([]webuiRoute, 0, len(sourceRoutes))
	for _, route := range sourceRoutes {
		routes = append(routes, webuiRoute{Pattern: route.Pattern, Handler: route.Handler})
	}
	return routes, nil
}

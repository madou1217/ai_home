package aihserver

import (
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountfingerprintapi"
)

// buildWebUIAccountFingerprintRoutes 下发各 OAuth Provider 的出站客户端指纹策略。
//
// 只声明管理前缀，浏览器前缀由 mountPublicManagementAliases 统一生成。
func buildWebUIAccountFingerprintRoutes(dependencies webuiRouteDependencies) ([]webuiRoute, error) {
	handler, err := webuiaccountfingerprintapi.NewHandler(webuiaccountfingerprintapi.Dependencies{
		Authorizer:    dependencies.Authorizer,
		CodexVersion:  dependencies.CodexVersion,
		ClaudeVersion: dependencies.ClaudeVersion,
	})
	if err != nil {
		return nil, nil
	}
	return []webuiRoute{{
		Pattern: "GET " + webuiaccountfingerprintapi.Path,
		Handler: handler,
	}}, nil
}

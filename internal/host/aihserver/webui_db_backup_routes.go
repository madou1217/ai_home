package aihserver

import (
	"github.com/madou1217/ai_home/internal/runtime/dbbackup"
	"github.com/madou1217/ai_home/internal/transport/http/webuidbbackupapi"
)

// buildWebUIDBBackupRoutes 装配受管数据库备份管理接口；router 会自动派生 /v0 公开别名。
func buildWebUIDBBackupRoutes(dependencies webuiRouteDependencies) ([]webuiRoute, error) {
	if dependencies.AIHomeDir == "" {
		return nil, nil
	}
	handler, err := webuidbbackupapi.NewHandler(webuidbbackupapi.Dependencies{
		Authorizer: dependencies.Authorizer,
		Service:    dbbackup.NewService(dependencies.AIHomeDir),
	})
	if err != nil {
		return nil, err
	}
	return []webuiRoute{
		{Pattern: "GET " + webuidbbackupapi.Path, Handler: handler},
		{Pattern: "GET " + webuidbbackupapi.WatchPath, Handler: handler},
		{Pattern: "POST " + webuidbbackupapi.Path + "/{action}", Handler: handler},
	}, nil
}

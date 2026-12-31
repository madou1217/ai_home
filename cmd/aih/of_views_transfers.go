package main

import (
	"fmt"
	"io"

	"github.com/madou1217/ai_home/internal/host/backupaccounts"
)

func renderExportReportHUD(runtime commandRuntime, result backupaccounts.PublicExportResult) bool {
	notes := []string{"文件包含明文凭据，请妥善保管。"}
	for _, skipped := range result.Skipped {
		notes = append(notes, fmt.Sprintf("跳过 %s %s：没有凭据", skipped.Provider, skipped.AccountRef))
	}
	return renderOperationHUD(runtime, "账号导出", "", []cliKV{{"已导出", fmt.Sprint(result.Exported)}, {"文件", result.Path}}, notes)
}

func renderAccountImportReportHUD(output io.Writer, result accountImportResult) bool {
	state := "已导入"
	if !result.created {
		state = "已更新 · 未新建账号"
	}
	pairs := []cliKV{{"结果", state}, {"Provider", result.providerID}, {"账号别名", fmt.Sprint(result.cliAccountID)}, {"AccountRef", result.accountRef}}
	if result.email != "" {
		pairs = append(pairs, cliKV{"登录邮箱", result.email})
	}
	notes := append([]string{}, result.sources...)
	notes = append(notes, "模型目录由 Server 后台异步刷新，不阻塞账号导入。", fmt.Sprintf("aih account models list %s:%d", result.providerID, result.cliAccountID))
	return renderOperationHUD(commandRuntime{stdout: output}, "官方账号导入", result.providerID, pairs, notes)
}

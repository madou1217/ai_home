package apps

import (
	"context"
	"strings"

	"github.com/madou1217/ai_home/core/providers"
)

// FindRegisteredWindowsDesktopClient 按 Provider 合同读取 Windows 卸载注册表，
// 定位已安装的桌面客户端（安装目录名与产品名不一致时尤其重要）。
//
// 只走 native registry 读取，不启动子 PowerShell：桌面助手在计划任务上下文里
// 拉起 powershell.exe 会挂起（2026-12-25 Windows 实测）。Store/MSIX 安装的
// Codex 由调用方的 PATH 执行别名覆盖，不在这里做 5 秒 PowerShell 查询。
// 非 Windows 或未声明 Windows 桌面平台时返回 nil。
func FindRegisteredWindowsDesktopClient(
	ctx context.Context,
	provider string,
	cfg *providers.DesktopPlatform,
	opts Options,
) *DesktopRecord {
	if cfg == nil || resolvePlatform(opts) != platformWindows {
		return nil
	}
	normalized := strings.ToLower(strings.TrimSpace(provider))
	if normalized == "" {
		return nil
	}
	return findWindowsRegisteredDesktopClientNative(ctx, normalized, cfg, opts)
}

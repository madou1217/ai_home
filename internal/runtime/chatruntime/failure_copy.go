package chatruntime

import (
	"fmt"
	"strings"
)

const genericRuntimeFailureCopy = "会话运行环境启动失败，本轮未开始"

// RuntimeFailureCopy maps internal harness startup/transport codes to user-facing copy.
var RuntimeFailureCopy = map[string]string{
	"codex_app_server_rpc_error":     "会话运行环境（Codex harness）通信失败，本轮未开始",
	"codex_app_server_closed":        "会话运行环境（Codex harness）进程已退出，本轮未开始",
	"codex_app_server_spawn_failed":  "无法启动会话运行环境（Codex harness）",
	"codex_app_server_ready_timeout": "会话运行环境（Codex harness）启动超时",
	"runtime_prewarm_failed":         genericRuntimeFailureCopy,
	// 账号侧失败：文案必须指向账号，不能挂到「harness 与账号无关」的说明上。
	"native_account_reauth_required":     "会话绑定的账号需要重新登录：凭据已过期且无法自动刷新",
	"native_account_refresh_unavailable": "账号凭据刷新暂时失败，请稍后重试",
	"native_account_identity_changed":    "账号凭据已被并发刷新或迁移，请重新打开会话",
	"native_credential_invalid":          "账号凭据无效，请重新导入或登录该账号",
}

// DescribeRuntimeFailure 把运行期内部错误码翻译为用户可读文案，并标明会话所属 provider。
func DescribeRuntimeFailure(code, provider string) string {
	normalized := strings.TrimSpace(code)
	prov := strings.TrimSpace(provider)
	base := RuntimeFailureCopy[normalized]
	if base == "" {
		base = genericRuntimeFailureCopy
	}
	// 账号类失败与 harness 无关，追加「运行时与账号无关」只会误导。
	if strings.HasPrefix(normalized, "native_account_") || strings.HasPrefix(normalized, "native_credential_") {
		return base
	}
	if prov != "" {
		return fmt.Sprintf("%s（%s 会话，运行环境与账号无关）", base, prov)
	}
	return base
}

package accountauth

import "strings"

// FailureMessage 把稳定的失败码翻译成面向用户的中文原因。
//
// 未登记的码返回空串，由展示层决定通用兜底文案；绝不透出上游原始错误文本。
func FailureMessage(code string) string {
	switch strings.TrimSpace(code) {
	case "account_conflict":
		return "该账号身份已被占用或仍带有删除标记，无法写入账号库。"
	case "account_write_failed":
		return "写入账号失败，请查看服务端日志。"
	case "cli_account_id_exhausted":
		return "该 Provider 的 CLI 账号序号已用尽，无法再创建新账号。"
	case "reauthentication_identity_mismatch":
		return "重新认证的凭据与目标账号身份不一致。"
	case "reauthentication_conflict":
		return "账号凭据刚被其他操作更新，请稍后重试。"
	case "reauthentication_unsupported":
		return "当前账号不支持重新认证，请重新添加账号。"
	case "reauthentication_target_not_found":
		return "要重新认证的账号不存在或已被删除。"
	case "invalid_reauthentication":
		return "重新认证请求无效，请重新发起登录。"
	case "invalid_artifacts":
		return "上游返回的授权凭据不完整，请重新授权。"
	case "provider_rejected":
		return "上游拒绝了本次授权，请重新打开授权链接重试。"
	case "provider_unavailable":
		return "授权服务暂时不可用，请稍后重试。"
	case "invalid_callback":
		return "回调地址无效或已过期，请重新授权。"
	case "state_mismatch":
		return "回调与当前授权流程不匹配，请重新发起授权。"
	case "expired":
		return "授权已过期，请重新发起。"
	case "cancelled":
		return "授权流程已取消。"
	case "job_not_found":
		return "授权作业已结束或不存在。"
	case "account_deleted_by_user":
		return "该账号已被用户删除；自动导入不会恢复它，如需恢复请手动重新登录。"
	default:
		return ""
	}
}

// FailureLogLine 返回终态授权作业在日志区展示的一行可读说明。
//
// 运行态的等待文案由传输层按 authMode 生成；终态必须有解释，避免界面退回到
// 「等待供应商返回授权输出...」这类占位文本。
func FailureLogLine(status Status, failureCode string) string {
	switch status {
	case StatusCompleted:
		return "授权完成，账号已写入。"
	case StatusFailed:
		if message := FailureMessage(failureCode); message != "" {
			return "授权失败：" + message
		}
		return "授权失败，请查看服务端日志。"
	case StatusExpired:
		return "授权已过期，请重新发起。"
	case StatusCancelled:
		return "授权流程已取消。"
	default:
		return ""
	}
}

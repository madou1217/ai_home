package aihloginjob

import "strings"

// UsesCLILoginJob 判断 Provider 的浏览器登录是否应交给原生 CLI 登录作业引擎。
//
// 名单是产品允许列表：grok/qoder/kimi/cline/CodeBuddy 家族的浏览器登录本来就由
// 官方 CLI 流程完成；agy 只有显式选择 native-cli 才走 CLI，codex 的 oauth-device
// 是设备码特例。注册（account-add）与原地重新认证（reauth）必须共用这份判定，
// 否则同一 Provider 的新增能成功而重新认证会落到不存在的 OAuth 流程。
func UsesCLILoginJob(provider, authMode, strategy string, supports func(string) bool) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if strings.EqualFold(strings.TrimSpace(strategy), "native-cli") {
		return true
	}
	if provider == "codex" && strings.EqualFold(strings.TrimSpace(authMode), "oauth-device") {
		return true
	}
	switch provider {
	case "grok", "qoder", "qodercn", "kimi", "cline", "doubao",
		"codebuddy", "codebuddycn", "workbuddy", "workbuddycn":
		if supports != nil {
			return supports(provider)
		}
		return true
	default:
		return false
	}
}

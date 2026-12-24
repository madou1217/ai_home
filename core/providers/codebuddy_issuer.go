package providers

import (
	"net/url"
	"strings"
)

// CodeBuddy 家族的身份域事实。
//
// 同一个 issuer 可能服务多个发行版：国内站 CodeBuddy CN / WorkBuddy CN 共用腾讯
// Copilot realm。这里是身份归属的唯一来源；会话侧（sessionread）的凭据归属校验
// 也查这张表，避免出现「单值映射把 copilot.tencent.com 记成国际站」这类漂移。
var codeBuddyFamilyIssuers = []struct {
	url       string
	providers []string
}{
	{url: "https://www.codebuddy.ai/auth/realms/copilot", providers: []string{"codebuddy"}},
	{url: "https://www.workbuddy.ai/auth/realms/copilot", providers: []string{"workbuddy"}},
	{url: "https://www.workbuddy.cn/auth/realms/copilot", providers: []string{"codebuddycn", "workbuddycn"}},
	{url: "https://www.codebuddy.cn/auth/realms/copilot", providers: []string{"codebuddycn", "workbuddycn"}},
	{url: "https://copilot.tencent.com/auth/realms/copilot", providers: []string{"codebuddycn", "workbuddycn"}},
}

// ProvidersForCodeBuddyIssuer 返回 issuer 认可的发行版（副本）；未知 issuer 返回 nil。
func ProvidersForCodeBuddyIssuer(issuer string) []string {
	trimmed := strings.TrimSpace(issuer)
	for _, entry := range codeBuddyFamilyIssuers {
		if entry.url == trimmed {
			return append([]string(nil), entry.providers...)
		}
	}
	return nil
}

// IsCodeBuddyIssuerForProvider 判断 issuer 是否认可该 Provider。
func IsCodeBuddyIssuerForProvider(issuer, providerID string) bool {
	trimmed := strings.TrimSpace(providerID)
	if trimmed == "" {
		return false
	}
	for _, provider := range ProvidersForCodeBuddyIssuer(issuer) {
		if provider == trimmed {
			return true
		}
	}
	return false
}

// CodeBuddySharedAccountScope 返回国内站同一真实账号的跨 Provider 共享身份。
//
// 国内站两支（codebuddycn / workbuddycn）共用腾讯 Copilot realm：同一 uid 在
// www.codebuddy.cn / www.workbuddy.cn / copilot.tencent.com 下都可登录，签到与
// 成长中心接口对彼此的 access token 也同等接受。自动导入据此把「同一个账号」
// 识别为同一条身份，而不是每个客户端各建一行。国际站两支的 uid 互不相同
// （见 builtinWorkbuddy 的说明），因此不产生共享 scope。
func CodeBuddySharedAccountScope(issuer, subject string) string {
	trimmedSubject := strings.TrimSpace(subject)
	if trimmedSubject == "" {
		return ""
	}
	hasCodebuddyCN := false
	hasWorkbuddyCN := false
	for _, provider := range ProvidersForCodeBuddyIssuer(issuer) {
		switch provider {
		case "codebuddycn":
			hasCodebuddyCN = true
		case "workbuddycn":
			hasWorkbuddyCN = true
		}
	}
	if !hasCodebuddyCN || !hasWorkbuddyCN {
		return ""
	}
	return "codebuddy-cn:" + trimmedSubject
}

// CodeBuddyAccountOrigins 返回家族账号允许发起已声明账号请求的官方 origin。
//
// 账号的身份域（issuer）就是它的 Web 产品域：国内站两支共用
// www.codebuddy.cn / www.workbuddy.cn / copilot.tencent.com。插件只能在这些
// 已授权的官方 origin 上调用固定路径，不能自选主机。
func CodeBuddyAccountOrigins(providerID string) []string {
	trimmed := strings.ToLower(strings.TrimSpace(providerID))
	if trimmed == "" {
		return nil
	}
	seen := map[string]struct{}{}
	origins := make([]string, 0, 4)
	for _, entry := range codeBuddyFamilyIssuers {
		matched := false
		for _, provider := range entry.providers {
			if provider == trimmed {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		parsed, err := url.Parse(entry.url)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			continue
		}
		origin := parsed.Scheme + "://" + parsed.Host
		if _, exists := seen[origin]; exists {
			continue
		}
		seen[origin] = struct{}{}
		origins = append(origins, origin)
	}
	return origins
}

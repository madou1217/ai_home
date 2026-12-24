// Package accountscope 从 CodeBuddy 家族凭据里解析「同一真实账号」的跨 Provider 身份。
//
// 国内站两支（codebuddycn / workbuddycn）共用腾讯 Copilot realm：同一个 uid 在
// www.codebuddy.cn 与 www.workbuddy.cn 下都能登录，签到、成长中心与余额接口对
// 彼此的 access token 也同等接受。账号库只应保留一行这样的账号，否则账号页会为
// 同一个真实账号出现多张卡片。
//
// 这里不重新解 JWT：Provider decoder 已经校验过 auth.domain 等于 issuer 的 host，
// 且 issuer 属于该 Provider 的官方 realm；因此 (provider, domain, uid) 足以判定
// 它属于哪一个真实账号。
package accountscope

import (
	"encoding/json"
	"strings"
)

// cnSharedDomains 是国内站共享账号体系的官方站点域（与 core/providers 的
// codeBuddyFamilyIssuers 同一组事实）。
var cnSharedDomains = map[string]bool{
	"www.codebuddy.cn":    true,
	"www.workbuddy.cn":    true,
	"copilot.tencent.com": true,
}

// Shared 返回凭据所属真实账号的跨 Provider scope；非国内站家族或无法识别时返回空串。
func Shared(providerID string, payload []byte) string {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "codebuddycn", "workbuddycn":
	default:
		return ""
	}
	var envelope map[string]any
	if json.Unmarshal(payload, &envelope) != nil || envelope == nil {
		return ""
	}
	// 账号库的 credential_json 外层是 {"native_auth_json": <原生文档>}；
	// NativeCredential.Payload() 直接就是 <原生文档>。两种形态都接受。
	if wrapped, exists := envelope["native_auth_json"]; exists {
		switch value := wrapped.(type) {
		case map[string]any:
			if value != nil {
				envelope = value
			}
		case string:
			var parsed map[string]any
			if json.Unmarshal([]byte(value), &parsed) == nil && parsed != nil {
				envelope = parsed
			}
		}
	}
	value, _ := envelope["credentials"].(map[string]any)
	if value == nil {
		value = envelope
	}
	auth, _ := value["auth"].(map[string]any)
	account, _ := value["account"].(map[string]any)
	if auth == nil || account == nil {
		return ""
	}
	uid, _ := account["uid"].(string)
	domain, _ := auth["domain"].(string)
	uid = strings.TrimSpace(uid)
	domain = strings.ToLower(strings.TrimSpace(domain))
	if uid == "" || !cnSharedDomains[domain] {
		return ""
	}
	return "codebuddy-cn:" + uid
}

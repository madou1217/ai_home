package accounts

import (
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// IsStaticSecretCredential 判断凭据是否为不可刷新的静态密钥。
//
// 静态密钥（API Key、Auth Token、PAT）没有 Refresh Token：上游拒收后只能靠更新密钥
// 或账号探测成功恢复，运行态按凭据硬阻塞处理，不按时间自动重试。
// OAuth 凭据由刷新或重登推进凭据代次解除阻塞。
func IsStaticSecretCredential(credential Credential) bool {
	if isRotatableStaticCredential(credential) {
		return true
	}
	if staticKey, ok := credential.(*accountcore.StaticAPIKeyAuth); ok && staticKey != nil {
		return true
	}
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil {
		return false
	}
	switch native.AuthKind() {
	case "api-key", "pat":
		return true
	default:
		return false
	}
}

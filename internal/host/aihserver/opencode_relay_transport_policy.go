package aihserver

import (
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/internal/transport/http/opencoderelay"
)

// opencodeRelayTransportPolicy 接受原生 API Key 与 OpenCode Console OAuth
// 登录态；OAuth 免费账号通过 v2 inference 端点与官方指纹透传。
type opencodeRelayTransportPolicy struct{}

func (opencodeRelayTransportPolicy) SupportsCredential(credential accountapp.Credential) bool {
	return opencoderelay.SupportsRelayCredential(credential)
}

package aihserver

import (
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/internal/transport/http/doubaorelay"
)

// doubaoRelayTransportPolicy 判断豆包领域凭据是否具备官方 doubao-cli 会话证据以承接网关转发。
type doubaoRelayTransportPolicy struct {
	aiHomeDir string
}

// SupportsCredential 返回豆包透传通道能否安全承载该凭据（纯桌面占位账号自动跳过）。
func (policy doubaoRelayTransportPolicy) SupportsCredential(credential accountapp.Credential) bool {
	return doubaorelay.SupportsCredential(credential, policy.aiHomeDir)
}

package aihserver

import (
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/internal/transport/http/opencoderelay"
)

// opencodeRelayTransportPolicy 只接受能通过 HTTP 安全发送的原生 API Key。
type opencodeRelayTransportPolicy struct{}

func (opencodeRelayTransportPolicy) SupportsCredential(credential accountapp.Credential) bool {
	return opencoderelay.SupportsCredential(credential)
}

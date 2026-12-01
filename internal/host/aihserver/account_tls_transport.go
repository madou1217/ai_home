package aihserver

import (
	"net/http"
	"sync"

	"github.com/madou1217/ai_home/internal/adapters/codex/accountscope"
	"github.com/madou1217/ai_home/internal/adapters/codex/accounttls"
)

// accountTLSRoundTripper 让 WebSocket 拨号也按账号选择 TLS 档位。
//
// base 保留原先的 Proxy 语义（明文 ws:// 直连、wss:// 走环境代理）；每个档位
// 克隆一份连接池，避免不同 ClientHello 复用同一条 keep-alive 连接。
type accountTLSRoundTripper struct {
	base *http.Transport
	mu   sync.Mutex
	byID map[int]*http.Transport
}

func newAccountTLSRoundTripper(base *http.Transport) http.RoundTripper {
	if base == nil {
		return http.DefaultTransport
	}
	return &accountTLSRoundTripper{base: base, byID: map[int]*http.Transport{}}
}

func (transport *accountTLSRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	index := accounttls.Index(accountscope.From(request.Context()))
	return transport.transportFor(index).RoundTrip(request)
}

func (transport *accountTLSRoundTripper) transportFor(index int) *http.Transport {
	if index < 0 {
		return transport.base
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	if existing := transport.byID[index]; existing != nil {
		return existing
	}
	cloned := transport.base.Clone()
	cloned.TLSClientConfig = accounttls.Config(index)
	transport.byID[index] = cloned
	return cloned
}

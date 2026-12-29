package aihserver

import (
	"fmt"
	"net/http"
	"net/url"
	"sync"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/internal/adapters/codex/accountscope"
	"github.com/madou1217/ai_home/internal/adapters/codex/accounttls"
)

const maxAccountTLSTransports = 64

// accountTLSRoundTripper 让 WebSocket 拨号也按账号选择 TLS 档位与出口代理。
//
// base 保留原先的 Proxy 语义（明文 ws:// 直连、wss:// 走环境代理）；每个
// (TLS 档位, 出口代理) 组合克隆一份连接池，避免不同 ClientHello 或出口复用
// 同一条 keep-alive 连接。显式绑定了代理且地址非法时失败关闭，绝不回落直连。
type accountTLSRoundTripper struct {
	base  *http.Transport
	mu    sync.Mutex
	byKey map[string]http.RoundTripper
}

func newAccountTLSRoundTripper(base *http.Transport) http.RoundTripper {
	if base == nil {
		return http.DefaultTransport
	}
	return &accountTLSRoundTripper{base: base, byKey: map[string]http.RoundTripper{}}
}

func (transport *accountTLSRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	index := accounttls.Index(accountscope.From(request.Context()))
	proxyURL := inferencegateway.AccountProxyURL(request.Context())
	return transport.transportFor(index, proxyURL).RoundTrip(request)
}

func (transport *accountTLSRoundTripper) transportFor(index int, proxyURL string) http.RoundTripper {
	if index < 0 && proxyURL == "" {
		return transport.base
	}
	key := fmt.Sprintf("%d|%s", index, proxyURL)
	transport.mu.Lock()
	defer transport.mu.Unlock()
	if existing := transport.byKey[key]; existing != nil {
		return existing
	}
	if len(transport.byKey) >= maxAccountTLSTransports {
		for existingKey, existing := range transport.byKey {
			if pooled, ok := existing.(*http.Transport); ok {
				pooled.CloseIdleConnections()
			}
			delete(transport.byKey, existingKey)
		}
	}
	cloned := transport.base.Clone()
	if index >= 0 {
		cloned.TLSClientConfig = accounttls.Config(index)
	}
	if proxyURL != "" {
		parsed, err := url.Parse(proxyURL)
		if err != nil {
			failClosed := failingRoundTripper{err: err}
			transport.byKey[key] = failClosed
			return failClosed
		}
		cloned.Proxy = func(req *http.Request) (*url.URL, error) {
			if req != nil && req.URL != nil && req.URL.Scheme == "http" {
				return nil, nil
			}
			return parsed, nil
		}
		if cloned.TLSHandshakeTimeout == 0 || cloned.TLSHandshakeTimeout > proxyTLSHandshakeTimeout {
			cloned.TLSHandshakeTimeout = proxyTLSHandshakeTimeout
		}
	}
	transport.byKey[key] = cloned
	return cloned
}

type failingRoundTripper struct{ err error }

func (rt failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) { return nil, rt.err }

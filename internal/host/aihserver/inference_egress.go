package aihserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/requestid"
	"github.com/madou1217/ai_home/internal/adapters/codex/accountscope"
	"github.com/madou1217/ai_home/internal/adapters/codex/accounttls"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/serverlog"
)

const proxyTLSHandshakeTimeout = 6 * time.Second

// inferenceEgressResolver 把账号出口绑定投影到 Canonical 上游调用。
type inferenceEgressResolver struct {
	// manager 延迟取值：推理组合在出口管理器创建之前装配，直接持有值会把
	// nil Manager 固化进解析器，所有账号绑定都会被当成未绑定。
	manager func() *runtimeegress.Manager
}

func (resolver inferenceEgressResolver) ResolveAccountProxy(
	ctx context.Context,
	provider inference.ProviderID,
	accountRef string,
) (string, bool, error) {
	if resolver.manager == nil || strings.TrimSpace(accountRef) == "" {
		return "", false, nil
	}
	manager := resolver.manager()
	if manager == nil {
		return "", false, nil
	}
	result, err := manager.ResolveAccountEgress(ctx, runtimeegress.ResolveAccountEgressOptions{
		Provider:   strings.ToLower(string(provider)),
		AccountRef: strings.TrimSpace(accountRef),
		SkipProbe:  true,
	})
	if err != nil {
		return "", true, err
	}
	if !result.Bound || result.Direct {
		return "", false, nil
	}
	if !result.OK {
		detail := strings.TrimSpace(result.Reason)
		if detail == "" {
			detail = strings.TrimSpace(result.Error)
		}
		if detail == "" {
			detail = "account_egress_unavailable"
		}
		return "", true, fmt.Errorf("%s: %s", result.Error, detail)
	}
	proxyURL := strings.TrimSpace(result.ProxyServer)
	if proxyURL == "" {
		return "", true, errors.New("account_egress_proxy_missing")
	}
	return proxyURL, true, nil
}

func (resolver inferenceEgressResolver) FailoverAccountProxy(
	ctx context.Context,
	provider inference.ProviderID,
	accountRef string,
	model string,
	proxyURL string,
	reason string,
	startedAt time.Time,
) (bool, string, string, string) {
	if resolver.manager == nil || strings.TrimSpace(accountRef) == "" {
		return false, "", "", ""
	}
	manager := resolver.manager()
	if manager == nil {
		return false, "", "", ""
	}
	fromNode, toNode, rotated := manager.FailoverAccountLaneOnTransportError(
		ctx,
		accountRef,
		model,
		proxyURL,
		reason,
		startedAt,
	)
	if !rotated {
		return false, fromNode, toNode, ""
	}
	nextProxyURL, _, err := resolver.ResolveAccountProxy(ctx, provider, accountRef)
	if err != nil || strings.TrimSpace(nextProxyURL) == "" {
		nextProxyURL = strings.TrimSpace(proxyURL)
	}
	serverlog.Emit("egress_inference_failover", map[string]any{
		"requestId":  requestid.FromContext(ctx),
		"provider":   string(provider),
		"accountRef": strings.TrimSpace(accountRef),
		"model":      strings.TrimSpace(model),
		"fromNode":   fromNode,
		"toNode":     toNode,
		"reason":     reason,
	})
	return true, fromNode, toNode, nextProxyURL
}

func (resolver inferenceEgressResolver) NoteAccountProxySuccess(accountRef string) {
	if resolver.manager == nil || strings.TrimSpace(accountRef) == "" {
		return
	}
	manager := resolver.manager()
	if manager == nil {
		return
	}
	manager.NoteAccountLaneSuccess(accountRef)
}

// egressAwareInferenceClient 按请求 Context 中的账号出口 URL 选择上游代理。
// 没有出口约束时完全复用原客户端，保持测试注入与连接池语义。
type egressAwareInferenceClient struct {
	base                  InferenceHTTPClient
	egress                inferencegateway.AccountEgressResolver
	responseHeaderTimeout time.Duration
	// profiles 只在组合根使用真实推理客户端时开启；测试注入的客户端保持原样。
	profiles      bool
	mu            sync.Mutex
	transports    map[string]InferenceHTTPClient
	rawTransports map[string]*http.Transport
}

func newEgressAwareInferenceClient(
	base InferenceHTTPClient,
	profiles bool,
	egress inferencegateway.AccountEgressResolver,
) InferenceHTTPClient {
	return newEgressAwareInferenceClientWithHeaderTimeout(base, profiles, egress, 0)
}

func newEgressAwareInferenceClientWithHeaderTimeout(
	base InferenceHTTPClient,
	profiles bool,
	egress inferencegateway.AccountEgressResolver,
	headerTimeout time.Duration,
) InferenceHTTPClient {
	if base == nil {
		return nil
	}
	return &egressAwareInferenceClient{
		base:                  base,
		egress:                egress,
		responseHeaderTimeout: headerTimeout,
		profiles:              profiles,
		transports:            map[string]InferenceHTTPClient{},
		rawTransports:         map[string]*http.Transport{},
	}
}

func (client *egressAwareInferenceClient) Do(request *http.Request) (*http.Response, error) {
	proxyURL := inferencegateway.AccountProxyURL(request.Context())
	profile := -1
	if client.profiles {
		if ref := accountscope.From(request.Context()); ref != "" {
			profile = accounttls.Index(ref)
		}
	}
	if profile < 0 && proxyURL == "" {
		return client.base.Do(request)
	}
	return client.clientFor(proxyURL, profile).Do(request)
}

func (client *egressAwareInferenceClient) transportFor(proxyURL string, profile int) *http.Transport {
	_ = client.clientFor(proxyURL, profile)
	key := fmt.Sprintf("%d|%s", profile, proxyURL)
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.rawTransports[key]
}

func (client *egressAwareInferenceClient) clientFor(proxyURL string, profile int) InferenceHTTPClient {
	key := fmt.Sprintf("%d|%s", profile, proxyURL)
	client.mu.Lock()
	defer client.mu.Unlock()
	if existing := client.transports[key]; existing != nil {
		return existing
	}
	transport := newUpstreamTransport()
	if client.responseHeaderTimeout > 0 {
		transport.ResponseHeaderTimeout = client.responseHeaderTimeout
	}
	if tlsConfig := accounttls.Config(profile); tlsConfig != nil {
		transport.TLSClientConfig = tlsConfig
		log.Printf("inference tls profile=%s proxy=%t", accounttls.Names[profile], proxyURL != "")
	}
	var roundTripper http.RoundTripper = transport
	if proxyURL != "" {
		parsed, err := url.Parse(proxyURL)
		if err != nil {
			// 非法出口 URL 交给 base 处理会绕过代理；这里显式失败关闭。
			client.transports[key] = failingHTTPClient{err: err}
			return client.transports[key]
		}
		transport.Proxy = http.ProxyURL(parsed)
		if transport.TLSHandshakeTimeout == 0 || transport.TLSHandshakeTimeout > proxyTLSHandshakeTimeout {
			transport.TLSHandshakeTimeout = proxyTLSHandshakeTimeout
		}
		client.rawTransports[key] = transport
		roundTripper = accountHandshakeTransport{
			base:     transport,
			proxyURL: proxyURL,
			profile:  profile,
			owner:    client,
			egress:   client.egress,
		}
		// 账号出口是显式选择：代理不可达必须失败关闭，不能沿用环境代理的
		// 「连不上就直连」回退，否则请求会静默换出口 IP。与 newOAuthEgressClient 一致。
	} else {
		// 未绑定出口时保留环境代理不可达回落直连的语义。
		roundTripper = wrapOutboundTransport(transport)
	}
	wrapped := &http.Client{
		Transport:     roundTripper,
		Timeout:       inferenceHTTPTimeout,
		CheckRedirect: rejectOAuthRedirect,
	}
	client.transports[key] = wrapped
	return wrapped
}

type failingHTTPClient struct{ err error }

func (client failingHTTPClient) Do(*http.Request) (*http.Response, error) { return nil, client.err }

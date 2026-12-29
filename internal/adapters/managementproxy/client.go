// Package managementproxy 访问 AIH Server 的受管代理管理面。
//
// 分层边界：
//   - 本包只做管理面 HTTP/Upgrade 与租约生命周期（I/O 适配器）。
//   - 「哪个出口更合适」由 Server 的候选顺序决定，本包不重新打分。
//   - 「失败后换下一个」的状态机在 updateproxy.EgressRotation，本包不内置重试策略。
//   - 管理密钥只留在本进程；交给安装器的只有 loopback 认证入口 URL。
package managementproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/proxyingress"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
	"github.com/madou1217/ai_home/internal/runtime/updateproxy"
)

const (
	candidatesPath = "/v1/management/proxy-candidates"
	leasesPath     = "/v1/management/proxy-leases"
	upgradeToken   = "aih-proxy"
	callTimeout    = 10 * time.Second
	// leaseWorkingBudget 是候选筛选+探测的内部总预算上限（调用方 ctx 更短时仍从短）。
	// 旧值 24s 再按 8 个候选均摊只剩 3s/候选，实测健康出口单 CONNECT 就需 1.2–2.4s。
	leaseWorkingBudget = 30 * time.Second
	// leaseCandidateBudget 是单个候选（租约申请+HTTPS 探测）的时间上限。
	leaseCandidateBudget = 8 * time.Second
	// probeLeaseBudget 是单候选整体 HTTPS 探测窗口上限。
	probeLeaseBudget = 8 * time.Second
	// probeTargetMaxDuration 是单个探测 URL 的时间上限；不再把剩余时间除以目标数。
	probeTargetMaxDuration = 6 * time.Second
	maxBodyBytes           = 256 * 1024
	maxCatalogBytes        = 8 << 20 // snapshots may describe thousands of nodes
	// ProviderProxyUnavailableHint 用于把传输错误翻译成可操作的一句提示。
	ProviderProxyUnavailableHint = "受管代理需要可达的 Server 地址与管理密钥"
)

// ErrNoCandidates 表示服务端没有任何可用出口（不是传输失败）。
var ErrNoCandidates = errors.New("没有可用的受管代理出口")

// ErrLeaseLost 表示服务端明确不认识这个租约（404/410）。它与网络传输失败
// 区分开：只有前者值得立即换出口，后者可能是 Server 正在重启。
var ErrLeaseLost = errors.New("proxy_lease_lost")

// Config 描述管理面连接。凭据来源由调用方决定，本包不读环境变量。
type Config struct {
	BaseURL       string
	ManagementKey string
	// HTTPClient 为空时使用带超时的默认客户端；测试可替换。
	HTTPClient interface {
		Do(*http.Request) (*http.Response, error)
	}
}

// Candidate 是代理候选快照项。
type Candidate struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	Available bool   `json:"available"`
	Error     string `json:"error,omitempty"`
	Country   string `json:"country,omitempty"`
	City      string `json:"city,omitempty"`
	CityCode  string `json:"cityCode,omitempty"`
	Region    string `json:"region,omitempty"`
	GeoSource string `json:"geoSource,omitempty"`
}

// Lease 是原始租约：ProxyURL 内含只对 Server 入口有效的凭据。
type Lease struct {
	ID       string
	Name     string
	ProxyURL string
}

// Client 访问一个 Server 的管理面代理接口。
type Client struct {
	baseURL string
	key     string
	api     interface {
		Do(*http.Request) (*http.Response, error)
	}
	streams *http.Client
}

// New 校验管理面地址与密钥；密钥缺失时失败，绝不静默改走直连。
func New(config Config) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	key := strings.TrimSpace(config.ManagementKey)
	parsed, err := url.Parse(base)
	if err != nil || parsed == nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("受管代理需要有效的管理面地址；%s", ProviderProxyUnavailableHint)
	}
	if key == "" {
		return nil, fmt.Errorf("受管代理需要管理密钥；%s", ProviderProxyUnavailableHint)
	}
	api := config.HTTPClient
	if api == nil {
		api = &http.Client{Timeout: callTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	var transport *http.Transport
	if baseTransport, ok := http.DefaultTransport.(*http.Transport); ok && baseTransport != nil {
		transport = baseTransport.Clone()
	} else {
		transport = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}
	if host := strings.TrimSpace(parsed.Hostname()); host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost") {
		transport.Proxy = nil
	}
	// Upgrade 是 HTTP/1.1；不改变 TLS 校验或信任链。
	transport.ForceAttemptHTTP2 = false
	transport.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	} else {
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	}
	transport.TLSClientConfig.NextProtos = []string{"http/1.1"}
	transport.ResponseHeaderTimeout = callTimeout
	return &Client{
		baseURL: base,
		key:     key,
		api:     api,
		streams: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// Candidates 返回服务端排序后的候选快照。
func (client *Client) Candidates(ctx context.Context) ([]Candidate, error) {
	var snapshot struct {
		OK         bool        `json:"ok"`
		Candidates []Candidate `json:"candidates"`
	}
	if err := client.call(ctx, http.MethodGet, candidatesPath, nil, &snapshot); err != nil {
		return nil, err
	}
	if !snapshot.OK {
		return nil, errors.New("代理候选快照不可用")
	}
	return snapshot.Candidates, nil
}

// AvailableIDs 按服务端顺序返回可用候选的稳定 ID。轮换只走这条顺序。
func (client *Client) AvailableIDs(ctx context.Context) ([]string, error) {
	candidates, err := client.Candidates(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Available && candidate.ID != "" {
			ids = append(ids, proxyregion.IDSelector(candidate.ID))
		}
	}
	if len(ids) == 0 {
		return nil, ErrNoCandidates
	}
	return ids, nil
}

// CandidatesMatching 返回服务端顺序中落在地区范围内的可用候选。
// filter 为空时等价于全部可用候选。
func (client *Client) CandidatesMatching(ctx context.Context, filter proxyregion.Filter) ([]Candidate, error) {
	candidates, err := client.Candidates(ctx)
	if err != nil {
		return nil, err
	}
	matched := make([]Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		if !candidate.Available || candidate.ID == "" {
			continue
		}
		if !filter.Match(candidate.Country, candidate.CityCode) {
			continue
		}
		matched = append(matched, candidate)
	}
	if len(matched) == 0 {
		if filter.Empty() {
			return nil, ErrNoCandidates
		}
		return nil, fmt.Errorf("没有符合地区范围（%s）的可用出口", filter.Describe())
	}
	return matched, nil
}

// AvailableIDsMatching 按服务端顺序返回地区范围内可用候选的稳定 ID。
func (client *Client) AvailableIDsMatching(ctx context.Context, filter proxyregion.Filter) ([]string, error) {
	candidates, err := client.CandidatesMatching(ctx, filter)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, proxyregion.IDSelector(candidate.ID))
	}
	if len(ids) == 0 {
		return nil, ErrNoCandidates
	}
	return ids, nil
}

// RotationWithFilter 把地区范围内的候选装成轮换状态机。
func (client *Client) RotationWithFilter(filter proxyregion.Filter, notify updateproxy.EgressNotifier) *updateproxy.EgressRotation {
	return updateproxy.NewEgressRotation(
		func(ctx context.Context) ([]string, error) {
			return client.AvailableIDsMatching(ctx, filter)
		},
		client.Acquire,
		notify,
	)
}

// LeaseWorking 申请一个经过实际出网探测的租约。
//
// 候选池里的节点可能“租约可建、数据面 403/502”；只按顺序拿第一个会让
// 临时入口看起来健康但浏览器完全不通。这里最多试 maxCandidates 个候选，
// 用有时限的 HTTPS 请求验证出口，失败立即释放并换下一个。
func (client *Client) LeaseWorking(ctx context.Context, selector string, maxCandidates int) (Lease, error) {
	selector = strings.TrimSpace(selector)
	if maxCandidates <= 0 {
		maxCandidates = 6
	}
	// Leave headroom for the 30s child ready deadline. Divide the remaining
	// budget across candidates, returning unused time to subsequent attempts.
	ctx, cancel := context.WithTimeout(ctx, leaseWorkingBudget)
	defer cancel()
	filter, scoped, parseErr := proxyregion.Parse(selector)
	if parseErr != nil {
		return Lease{}, parseErr
	}
	var ids []string
	switch {
	case scoped:
		candidates, err := client.CandidatesMatching(ctx, filter)
		if err != nil {
			return Lease{}, err
		}
		// Try one candidate from every requested country before a second node
		// from the same country. `us,jp` must not burn the whole probe budget
		// on unavailable JP nodes before it ever reaches US.
		seenCountry := make(map[string]bool)
		seenID := make(map[string]bool, len(candidates))
		for _, candidate := range candidates {
			key := strings.ToUpper(strings.TrimSpace(candidate.Country))
			if key != "" && !seenCountry[key] && !seenID[candidate.ID] {
				seenCountry[key], seenID[candidate.ID] = true, true
				ids = append(ids, candidate.ID)
			}
		}
		for _, candidate := range candidates {
			if !seenID[candidate.ID] {
				seenID[candidate.ID] = true
				ids = append(ids, candidate.ID)
			}
		}
	case selector == "" || strings.EqualFold(selector, "auto"):
		candidates, err := client.Candidates(ctx)
		if err != nil {
			return Lease{}, err
		}
		for _, candidate := range candidates {
			if candidate.Available && candidate.ID != "" {
				ids = append(ids, candidate.ID)
			}
		}
	default:
		resolved, err := client.Resolve(ctx, selector)
		if err != nil {
			return Lease{}, err
		}
		ids = []string{resolved}
	}
	if len(ids) == 0 {
		return Lease{}, ErrNoCandidates
	}
	ids = ids[:min(len(ids), maxCandidates)]
	deadline, _ := ctx.Deadline()
	var lastErr error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return Lease{}, err
		}
		left := leaseCandidateTimeout(time.Until(deadline))
		if left <= 0 {
			break
		}
		attempt, finish := context.WithTimeout(ctx, left)
		lease, err := client.leaseResolved(attempt, id)
		if err == nil {
			err = client.probeLeaseEgress(attempt, lease)
		}
		finish()
		if err == nil && ctx.Err() == nil {
			client.RecordOutcome(id, true, "")
			return lease, nil
		}
		if lease.ID != "" {
			client.release(lease.ID, time.Second)
		}
		if ctx.Err() == nil {
			reason := "代理出口不可用"
			if err != nil {
				reason = err.Error()
			}
			client.RecordOutcome(id, false, reason)
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的代理出口")
	}
	return Lease{}, fmt.Errorf("没有通过出网探测的代理出口: %w", lastErr)
}

// RecordOutcome 把一次候选节点的启动探测结果回写服务端健康账本，供候选列表
// 冷却过滤与自动选择跳过坏节点；失败不影响当前请求。
func (client *Client) RecordOutcome(selector string, ok bool, reason string) {
	selector = strings.TrimSpace(selector)
	if client == nil || selector == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	payload := map[string]any{"selector": selector, "ok": ok}
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		payload["reason"] = trimmed
	}
	_ = client.call(ctx, http.MethodPost, leasesPath+"/outcome", payload, nil)
}

// leaseCandidateTimeout 给单个候选（租约申请+HTTPS 探测）分配预算上限，避免按候选数均摊压到 2–3s。
func leaseCandidateTimeout(remaining time.Duration) time.Duration {
	if remaining <= 0 {
		return 0
	}
	return min(remaining, leaseCandidateBudget)
}

// probeAttemptTimeout 给单个探测目标分配时间上限：剩余充足时给满 probeTargetMaxDuration，
// 不再除以剩余目标数（避免备用目标把首个健康目标的探测预算砍半到 1s 级）。
func probeAttemptTimeout(remaining time.Duration) time.Duration {
	if remaining <= 0 {
		return 0
	}
	return min(remaining, probeTargetMaxDuration)
}

// Check actual HTTPS egress through the authenticated Upgrade stream. Do not
// require plaintext port 80, follow redirects or expose lease URLs in errors.
func (client *Client) probeLeaseEgress(ctx context.Context, lease Lease) error {
	if _, err := lease.credentials(); err != nil {
		return err
	}
	endpoint, _ := url.Parse(lease.ProxyURL)
	probeCtx, cancel := context.WithTimeout(ctx, probeLeaseBudget)
	defer cancel()
	transport := &http.Transport{
		Proxy: http.ProxyURL(endpoint), DisableKeepAlives: true,
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			stream, err := client.Connect(probeCtx, lease.ID)
			if err != nil {
				return nil, err
			}
			return newUpgradeStreamConn(probeCtx, stream, endpoint.Host), nil
		},
	}
	defer transport.CloseIdleConnections()
	probe := &http.Client{Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var lastErr error
	targets := []string{"https://www.gstatic.com/generate_204", "https://example.com/"}
	deadline, _ := probeCtx.Deadline()
	for _, target := range targets {
		if err := probeCtx.Err(); err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, target, nil)
		if err != nil {
			return err
		}
		probe.Timeout = probeAttemptTimeout(time.Until(deadline))
		if probe.Timeout <= 0 {
			return probeCtx.Err()
		}
		response, err := probe.Do(request)
		if err != nil {
			lastErr = errors.New("代理出口 HTTPS 连接失败或超时")
			continue
		}
		_ = response.Body.Close()
		if response.StatusCode >= 200 && response.StatusCode < 300 {
			return nil
		}
		lastErr = fmt.Errorf("出口探测返回 HTTP %d", response.StatusCode)
	}
	return lastErr
}

type upgradeStreamAddr string

func (a upgradeStreamAddr) Network() string { return "aih-proxy-upgrade" }
func (a upgradeStreamAddr) String() string  { return string(a) }

// upgradeStreamConn adapts the HTTP/1.1 Upgrade io.ReadWriteCloser returned by
// client.Connect into a net.Conn with context/deadline cancellation for http.Transport.
type upgradeStreamConn struct {
	io.ReadWriteCloser
	remote string
	stop   func() bool

	mu                    sync.Mutex
	closed                bool
	readTimer, writeTimer *time.Timer
	readGen, writeGen     uint64
}

func newUpgradeStreamConn(ctx context.Context, stream io.ReadWriteCloser, remote string) *upgradeStreamConn {
	c := &upgradeStreamConn{ReadWriteCloser: stream, remote: remote}
	if ctx != nil {
		c.mu.Lock()
		c.stop = context.AfterFunc(ctx, func() { _ = c.Close() })
		c.mu.Unlock()
	}
	return c
}

func (c *upgradeStreamConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.readTimer != nil {
		c.readTimer.Stop()
	}
	if c.writeTimer != nil {
		c.writeTimer.Stop()
	}
	stop := c.stop
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
	return c.ReadWriteCloser.Close()
}

func (c *upgradeStreamConn) LocalAddr() net.Addr  { return upgradeStreamAddr("local") }
func (c *upgradeStreamConn) RemoteAddr() net.Addr { return upgradeStreamAddr(c.remote) }

func (c *upgradeStreamConn) setDeadline(t time.Time, read, write bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	apply := func(timer **time.Timer, gen *uint64) {
		*gen++
		current := *gen
		if *timer != nil {
			(*timer).Stop()
			*timer = nil
		}
		if t.IsZero() {
			return
		}
		*timer = time.AfterFunc(time.Until(t), func() {
			c.mu.Lock()
			if c.closed || *gen != current {
				c.mu.Unlock()
				return
			}
			c.closed = true
			if c.readTimer != nil {
				c.readTimer.Stop()
			}
			if c.writeTimer != nil {
				c.writeTimer.Stop()
			}
			c.mu.Unlock()
			_ = c.ReadWriteCloser.Close()
		})
	}
	if read {
		apply(&c.readTimer, &c.readGen)
	}
	if write {
		apply(&c.writeTimer, &c.writeGen)
	}
	return nil
}

func (c *upgradeStreamConn) SetDeadline(t time.Time) error      { return c.setDeadline(t, true, true) }
func (c *upgradeStreamConn) SetReadDeadline(t time.Time) error  { return c.setDeadline(t, true, false) }
func (c *upgradeStreamConn) SetWriteDeadline(t time.Time) error { return c.setDeadline(t, false, true) }

// Resolve 把一个选择器（auto/pool/稳定 ID/唯一名称/地区范围）归一成稳定 ID。
// 名称歧义、地区范围内没有候选或不可用时明确失败，绝不静默换成另一个出口。
func (client *Client) Resolve(ctx context.Context, selector string) (string, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" || strings.EqualFold(selector, "auto") || strings.EqualFold(selector, "pool") {
		return strings.ToLower(selector), nil
	}
	if id, pinned, err := proxyregion.PinnedID(selector); pinned {
		return id, err
	}
	if filter, isFilter, parseErr := proxyregion.Parse(selector); parseErr != nil {
		return "", parseErr
	} else if isFilter {
		candidates, err := client.CandidatesMatching(ctx, filter)
		if err != nil {
			return "", err
		}
		return candidates[0].ID, nil
	}
	candidates, err := client.Candidates(ctx)
	if err != nil {
		return "", err
	}
	var named []Candidate
	for _, candidate := range candidates {
		if candidate.ID == selector {
			if !candidate.Available {
				return "", errors.New("所选代理不可用；不会回落直连")
			}
			return candidate.ID, nil
		}
		if candidate.Name == selector {
			named = append(named, candidate)
		}
	}
	if len(named) != 1 {
		return "", errors.New("代理名称不存在或不唯一；请使用补全给出的稳定 ID")
	}
	if !named[0].Available {
		return "", errors.New("所选代理不可用；不会回落直连")
	}
	return named[0].ID, nil
}

// Lease 申请一个原始租约；调用方负责 Connect/Release。
func (client *Client) Lease(ctx context.Context, selector string) (Lease, error) {
	resolved, err := client.Resolve(ctx, selector)
	if err != nil {
		return Lease{}, err
	}
	return client.leaseResolved(ctx, resolved)
}

// The server authoritatively revalidates this ID. Never re-resolve an ID from a
// previous snapshot as the name of a different node.
func (client *Client) leaseResolved(ctx context.Context, resolved string) (Lease, error) {
	var response struct {
		OK       bool   `json:"ok"`
		ID       string `json:"id"`
		Name     string `json:"name"`
		ProxyURL string `json:"proxyUrl"`
	}
	if err := client.call(ctx, http.MethodPost, leasesPath, map[string]string{"selector": resolved}, &response); err != nil {
		return Lease{}, err
	}
	if !response.OK || response.ID == "" || len(response.ID) > 256 || strings.ContainsAny(response.ID, "/\\\r\n\x00") {
		return Lease{}, errors.New("代理 lease 响应无效")
	}
	return Lease{ID: response.ID, Name: response.Name, ProxyURL: response.ProxyURL}, nil
}

// Acquire 申请租约并在本机建立只监听 loopback 的认证 HTTP 入口。
//
// 入口凭据沿用租约令牌；管理密钥不会进入安装器环境或代理数据。
func (client *Client) Acquire(ctx context.Context, selector string) (updateproxy.EgressLease, error) {
	resolved, err := client.Resolve(ctx, selector)
	if err != nil {
		return updateproxy.EgressLease{}, err
	}
	lease, err := client.leaseResolved(ctx, resolved)
	if err != nil {
		return updateproxy.EgressLease{}, err
	}
	credentials, err := lease.credentials()
	if err != nil {
		client.Release(lease.ID)
		return updateproxy.EgressLease{}, err
	}
	dial := func(dialCtx context.Context) (io.ReadWriteCloser, error) { return client.Connect(dialCtx, lease.ID) }
	ingress, err := proxyingress.Start(ctx, proxyingress.Config{
		Credentials: credentials,
		HTTP:        true,
		Dial:        dial,
	})
	if err != nil {
		client.Release(lease.ID)
		return updateproxy.EgressLease{}, errors.New("无法建立本机代理入口")
	}
	// 第二个入口：loopback、匿名。给那些把代理 URL 里的 userinfo 丢掉、
	// 又不支持显式凭据的客户端（winget 已实测）。上游仍用租约令牌认证。
	anonymous, err := proxyingress.Start(ctx, proxyingress.Config{
		Credentials:    credentials,
		HTTP:           true,
		AllowAnonymous: true,
		Dial:           dial,
	})
	if err != nil {
		_ = ingress.Close()
		client.Release(lease.ID)
		return updateproxy.EgressLease{}, errors.New("无法建立本机匿名代理入口")
	}
	release := sync.OnceFunc(func() {
		_ = ingress.Close()
		_ = anonymous.Close()
		client.Release(lease.ID)
	})
	return updateproxy.EgressLease{
		URL: ingress.HTTPURL(),
		// 匿名入口必须给**不带 userinfo** 的地址：winget 的 --proxy 会把
		// userinfo 原样塞进请求，代理侧看到 Basic 头后按凭据校验，而它给的是
		// 我们自己的租约令牌——匿名入口不校验凭据，但带着 userinfo 的 URL 会
		// 让客户端误以为需要认证。用裸 host:port 最干净。
		AnonymousURL: "http://" + anonymous.HTTPAddress(),
		Name:         lease.Name,
		ID:           proxyregion.IDSelector(resolved),
		Release:      release,
	}, nil
}

// Rotation 把本客户端装成 updateproxy 的轮换状态机。
func (client *Client) Rotation(notify updateproxy.EgressNotifier) *updateproxy.EgressRotation {
	return updateproxy.NewEgressRotation(client.AvailableIDs, client.Acquire, notify)
}

func (lease Lease) credentials() (proxyingress.Credentials, error) {
	endpoint, err := url.Parse(lease.ProxyURL)
	if err != nil || endpoint == nil || endpoint.Scheme != "http" || endpoint.User == nil {
		return proxyingress.Credentials{}, errors.New("代理 lease 未返回有效的认证入口")
	}
	password, hasPassword := endpoint.User.Password()
	if endpoint.User.Username() == "" || !hasPassword || password == "" {
		return proxyingress.Credentials{}, errors.New("代理 lease 未返回有效的认证入口")
	}
	return proxyingress.Credentials{Username: endpoint.User.Username(), Password: password}, nil
}

// Release 释放远端租约；任务上下文已取消时也要能完成。
func (client *Client) Release(id string) {
	client.release(id, 5*time.Second)
}

func (client *Client) release(id string, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_ = client.call(ctx, http.MethodDelete, leasesPath+"/"+url.PathEscape(id), nil, nil)
}

// Renew 延长仍然存在的租约。
func (client *Client) Renew(ctx context.Context, id string) error {
	return client.call(ctx, http.MethodPost, leasesPath+"/"+url.PathEscape(id)+"/renew", map[string]any{}, nil)
}

// Connect 建立管理面 Upgrade 原始流；每条流在 Server 上落到租约出口。
func (client *Client) Connect(ctx context.Context, id string) (io.ReadWriteCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, client.baseURL+leasesPath+"/"+url.PathEscape(id)+"/connect", nil)
	if err != nil {
		return nil, errors.New("无法创建代理连接")
	}
	request.Header.Set("Authorization", "Bearer "+client.key)
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", upgradeToken)
	response, err := client.streams.Do(request)
	if err != nil {
		return nil, errors.New("代理管理 Upgrade 连接失败")
	}
	stream, ok := response.Body.(io.ReadWriteCloser)
	if response.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(response.Header.Get("Upgrade"), upgradeToken) || !ok {
		status := response.StatusCode
		response.Body.Close()
		// Server 重启后内存租约全部失效；浏览器此时会看到 502。把它标成
		// ErrLeaseLost，入口层就能立即触发换出口，而不是等下一次续期。
		if status == http.StatusNotFound || status == http.StatusGone {
			return nil, fmt.Errorf("%w: HTTP %d", ErrLeaseLost, status)
		}
		return nil, errors.New("代理管理 Upgrade 被拒绝")
	}
	return stream, nil
}

// call 只返回不含凭据的错误：响应体、URL 与传输错误都可能带入密钥。
func (client *Client) call(ctx context.Context, method, path string, payload, result any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var body []byte
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return errors.New("无法编码代理管理请求")
		}
		body = encoded
	}
	request, err := http.NewRequestWithContext(ctx, method, client.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("无法创建代理管理请求")
	}
	request.Header.Set("Authorization", "Bearer "+client.key)
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.api.Do(request)
	if err != nil {
		return fmt.Errorf("代理管理请求失败；%s", ProviderProxyUnavailableHint)
	}
	if response == nil || response.Body == nil {
		return errors.New("代理管理响应无效")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if strings.HasSuffix(path, "/renew") && (response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone) {
			return fmt.Errorf("%w: HTTP %d", ErrLeaseLost, response.StatusCode)
		}
		return fmt.Errorf("代理管理 API 返回 HTTP %d", response.StatusCode)
	}
	if result == nil {
		return nil
	}
	limit := maxBodyBytes
	if path == candidatesPath || strings.HasPrefix(path, poolPath+"?") {
		limit = maxCatalogBytes
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, result) != nil {
		return errors.New("代理管理响应无效或过大")
	}
	return nil
}

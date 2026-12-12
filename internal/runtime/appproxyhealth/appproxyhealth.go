// Package appproxyhealth checks whether an app instance's proxy endpoint is
// still accepting connections, so the desk can show a clear "代理已断开"
// marker instead of only reporting that the application process is alive.
package appproxyhealth

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
)

const dialTimeout = 300 * time.Millisecond

// Tunnel checks are used by launch preflight, where a listening port is not
// enough: the proxy must also accept a CONNECT for an ordinary HTTPS target.
const (
	tunnelDialTimeout = 800 * time.Millisecond
	tunnelTimeout     = 2500 * time.Millisecond
	tunnelCanary      = "www.gstatic.com:443"
)

// Enrich fills ProxyHealth on proxied instances. Endpoints are probed once per
// unique URL and in parallel; non-proxied instances are left untouched.
func Enrich(ctx context.Context, instances []appsessions.Instance) []appsessions.Instance {
	if len(instances) == 0 {
		return instances
	}
	enriched := make([]appsessions.Instance, len(instances))
	copy(enriched, instances)

	unique := make(map[string]struct{})
	for _, instance := range enriched {
		if instance.Proxied {
			unique[strings.TrimSpace(instance.ProxyURL)] = struct{}{}
		}
	}
	type result struct{ health, detail string }
	results := make(map[string]result, len(unique))
	var mu sync.Mutex
	var wait sync.WaitGroup
	for target := range unique {
		wait.Add(1)
		go func(target string) {
			defer wait.Done()
			health, detail := Check(ctx, target)
			mu.Lock()
			results[target] = result{health: health, detail: detail}
			mu.Unlock()
		}(target)
	}
	wait.Wait()

	for index := range enriched {
		instance := &enriched[index]
		if !instance.Proxied {
			continue
		}
		resolved := results[strings.TrimSpace(instance.ProxyURL)]
		instance.ProxyHealth = resolved.health
		instance.ProxyHealthDetail = resolved.detail
	}
	return enriched
}

// Check returns "ok" when the proxy host:port accepts a TCP connection, or
// "down" with a short reason. It never says "ok" based on configuration alone.
func Check(ctx context.Context, proxyURL string) (health, detail string) {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		return "down", "未配置代理地址"
	}
	endpoint, err := url.Parse(proxyURL)
	if err != nil || endpoint == nil || endpoint.Hostname() == "" {
		return "down", "代理地址无效"
	}
	host := endpoint.Host
	if endpoint.Port() == "" {
		port := "80"
		switch strings.ToLower(endpoint.Scheme) {
		case "https":
			port = "443"
		case "socks", "socks5", "socks5h":
			port = "1080"
		}
		host = net.JoinHostPort(endpoint.Hostname(), port)
	}
	dialer := net.Dialer{Timeout: dialTimeout}
	connection, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		if ctx.Err() != nil {
			return "unknown", "本次未完成探测"
		}
		return "down", describe(err)
	}
	_ = connection.Close()
	return "ok", ""
}

// CheckTunnel dials the proxy and, for HTTP(S) endpoints, asks it to CONNECT to
// a canary target. A listener that cannot tunnel is reported as down so strict
// launches fail in preflight instead of at the app's first request.
func CheckTunnel(ctx context.Context, proxyURL string) (health, detail string) {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		return "down", "未配置代理地址"
	}
	endpoint, err := url.Parse(proxyURL)
	if err != nil || endpoint == nil || endpoint.Hostname() == "" {
		return "down", "代理地址无效"
	}
	host := endpoint.Host
	if endpoint.Port() == "" {
		port := "80"
		switch strings.ToLower(endpoint.Scheme) {
		case "https":
			port = "443"
		case "socks", "socks5", "socks5h":
			port = "1080"
		}
		host = net.JoinHostPort(endpoint.Hostname(), port)
	}
	dialer := net.Dialer{Timeout: tunnelDialTimeout}
	connection, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return "down", describe(err)
	}
	defer connection.Close()
	switch strings.ToLower(endpoint.Scheme) {
	case "socks", "socks5", "socks5h":
		return "ok", ""
	}
	_ = connection.SetDeadline(time.Now().Add(tunnelTimeout))
	if _, err := fmt.Fprintf(connection, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", tunnelCanary, tunnelCanary); err != nil {
		return "down", "代理 CONNECT 写入失败"
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return "down", "代理未响应 CONNECT"
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return "ok", ""
	case response.StatusCode == http.StatusProxyAuthRequired:
		return "down", "代理需要认证"
	default:
		return "down", fmt.Sprintf("代理 CONNECT 返回 %d", response.StatusCode)
	}
}

// EgressIP resolves the public exit address seen through the instance proxy.
// It CONNECTs to a trace endpoint (Cloudflare's trace by default), performs
// TLS inside the tunnel and reads the `ip=` line. Failures leave the value
// empty; callers must not block a launch on this audit.
func EgressIP(ctx context.Context, proxyURL string) (string, error) {
	traceURL := strings.TrimSpace(os.Getenv("AIH_EGRESS_TRACE_URL"))
	if traceURL == "" {
		traceURL = "https://1.1.1.1/cdn-cgi/trace"
	}
	trace, err := url.Parse(traceURL)
	if err != nil || trace.Hostname() == "" {
		return "", errors.New("出口探测地址无效")
	}
	target := trace.Host
	if trace.Port() == "" {
		target = net.JoinHostPort(trace.Hostname(), "443")
	}
	endpoint, err := url.Parse(strings.TrimSpace(proxyURL))
	if err != nil || endpoint == nil || endpoint.Hostname() == "" {
		return "", errors.New("代理地址无效")
	}
	switch strings.ToLower(endpoint.Scheme) {
	case "socks", "socks5", "socks5h":
		return "", errors.New("SOCKS 出口探测暂不支持")
	}
	dialHost := endpoint.Host
	if endpoint.Port() == "" {
		port := "80"
		if strings.EqualFold(endpoint.Scheme, "https") {
			port = "443"
		}
		dialHost = net.JoinHostPort(endpoint.Hostname(), port)
	}
	dialer := net.Dialer{Timeout: tunnelDialTimeout}
	connection, err := dialer.DialContext(ctx, "tcp", dialHost)
	if err != nil {
		return "", errors.New(describe(err))
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(tunnelTimeout + 2*time.Second))
	if _, err := fmt.Fprintf(connection, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target); err != nil {
		return "", errors.New("代理 CONNECT 写入失败")
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return "", errors.New("代理未响应 CONNECT")
	}
	if response.Body != nil {
		_ = response.Body.Close()
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("代理 CONNECT 返回 %d", response.StatusCode)
	}
	tlsConfig := &tls.Config{ServerName: trace.Hostname()}
	if os.Getenv("AIH_EGRESS_TRACE_INSECURE") == "1" {
		tlsConfig.InsecureSkipVerify = true
	}
	secured := tls.Client(connection, tlsConfig)
	if err := secured.HandshakeContext(ctx); err != nil {
		return "", fmt.Errorf("出口探测 TLS 握手失败: %w", err)
	}
	path := trace.RequestURI()
	if path == "" {
		path = "/"
	}
	request := "GET " + path + " HTTP/1.1\r\nHost: " + trace.Host + "\r\nConnection: close\r\n\r\n"
	if _, err := secured.Write([]byte(request)); err != nil {
		return "", errors.New("出口探测请求写入失败")
	}
	body, err := http.ReadResponse(bufio.NewReader(secured), &http.Request{Method: http.MethodGet})
	if err != nil {
		return "", errors.New("出口探测响应解析失败")
	}
	defer body.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(body.Body, 8192))
	if err != nil {
		return "", errors.New("出口探测响应读取失败")
	}
	match := egressPattern.FindSubmatch(payload)
	if len(match) != 2 {
		return "", errors.New("出口探测响应缺少 ip 字段")
	}
	return string(match[1]), nil
}

var egressPattern = regexp.MustCompile(`(?m)^ip=([0-9a-fA-F:.]+)\s*$`)

func describe(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "连接代理端口超时"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "连接代理端口超时"
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "connection refused") || strings.Contains(message, "connect: connection refused") {
		return "代理端口未监听（连接被拒绝）"
	}
	return "无法连接代理端口"
}

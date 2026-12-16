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
	"github.com/madou1217/ai_home/internal/runtime/managedproxy"
)

const dialTimeout = 300 * time.Millisecond

// Tunnel checks are used by launch preflight, where a listening port is not
// enough: the proxy must also accept a CONNECT for an ordinary HTTPS target.
const (
	tunnelTimeout = 2500 * time.Millisecond
	tunnelCanary  = "www.gstatic.com:443"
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

// Use the same authenticated CONNECT / SOCKS handshake as managed traffic.
// A listening socket alone says nothing about the upstream or its DNS.
func dialTunnel(ctx context.Context, endpoint *url.URL, target string) (net.Conn, error) {
	switch endpoint.Scheme {
	case "socks", "socks5", "socks5h":
		return managedproxy.SOCKSDial(ctx, endpoint, target)
	case "http", "https":
		return managedproxy.ProxyDial(ctx, endpoint, target)
	default:
		return nil, errors.New("不支持此代理协议")
	}
}

func CheckTunnel(ctx context.Context, proxyURL string) (health, detail string) {
	endpoint, err := url.Parse(strings.TrimSpace(proxyURL))
	if err != nil || endpoint.Hostname() == "" {
		return "down", "代理地址无效"
	}
	for _, target := range []string{tunnelCanary, "example.com:443"} {
		probe, cancel := context.WithTimeout(ctx, tunnelTimeout)
		conn, dialErr := dialTunnel(probe, endpoint, target)
		if dialErr == nil {
			host, _, _ := net.SplitHostPort(target)
			dialErr = tls.Client(conn, &tls.Config{ServerName: host}).HandshakeContext(probe)
			_ = conn.Close()
		}
		cancel()
		if dialErr == nil {
			return "ok", ""
		}
		if ctx.Err() != nil {
			return "unknown", "本次未完成探测"
		}
		if strings.Contains(dialErr.Error(), "status 407") {
			return "down", "代理需要认证"
		}
	}
	return "down", "未能通过代理建立 HTTPS 连接"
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
	if err != nil || trace.Scheme != "https" || trace.Hostname() == "" {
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
	ctx, cancel := context.WithTimeout(ctx, tunnelTimeout+2*time.Second)
	defer cancel()
	connection, err := dialTunnel(ctx, endpoint, target)
	if err != nil {
		return "", errors.New(describe(err))
	}
	defer connection.Close()
	deadline, _ := ctx.Deadline()
	_ = connection.SetDeadline(deadline)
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
	if body.StatusCode < 200 || body.StatusCode >= 300 {
		return "", errors.New("出口探测响应失败")
	}
	payload, err := io.ReadAll(io.LimitReader(body.Body, 8192))
	if err != nil {
		return "", errors.New("出口探测响应读取失败")
	}
	match := egressPattern.FindSubmatch(payload)
	if len(match) != 2 || net.ParseIP(string(match[1])) == nil {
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

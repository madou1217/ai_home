package opencoderelay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/proxy"

	"github.com/madou1217/ai_home/internal/adapters/opencode/clientidentity"
	"github.com/madou1217/ai_home/internal/transport/http/relaycore"
)

// IsInferenceHost 报告 host 是否属于 OpenCode 官方推理域。
func IsInferenceHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return host == "opencode.ai" || strings.HasSuffix(host, ".opencode.ai")
}

// NewHostRoutingRoundTripper 对 OpenCode 官方域使用与官方 CLI 相同的 TLS
// ClientHello（Bun/BoringSSL 密文列表）与 HTTP/1.1 头顺序，其余 host 原样
// 交给 base。
func NewHostRoutingRoundTripper(base *http.Transport) http.RoundTripper {
	if base == nil {
		return http.DefaultTransport
	}
	return &opencodeHostRoundTripper{
		opencode: &opencodeFingerprintRoundTripper{base: base},
		other:    base,
	}
}

type opencodeHostRoundTripper struct {
	opencode http.RoundTripper
	other    http.RoundTripper
}

func (roundTripper *opencodeHostRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	if request != nil && request.URL != nil && IsInferenceHost(request.URL.Hostname()) {
		return roundTripper.opencode.RoundTrip(request)
	}
	return roundTripper.other.RoundTrip(request)
}

// opencodeFingerprintRoundTripper 自己写 HTTP/1.1 请求，保留官方 CLI 的
// 头部大小写与顺序；TLS 使用官方 Bun/BoringSSL ClientHello 的密文列表。
type opencodeFingerprintRoundTripper struct {
	base *http.Transport
}

func (roundTripper *opencodeFingerprintRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	if request == nil || request.URL == nil {
		return nil, fmt.Errorf("invalid upstream request")
	}
	spec := opencodeClientHelloSpec()
	proxyURL, err := resolveProxy(roundTripper.base, request)
	if err != nil {
		return nil, err
	}
	address := request.URL.Host
	if request.URL.Port() == "" {
		port := "443"
		if strings.EqualFold(request.URL.Scheme, "http") {
			port = "80"
		}
		address = net.JoinHostPort(request.URL.Hostname(), port)
	}
	conn, err := dialOfficialTLS(request.Context(), "tcp", address, proxyURL, roundTripper.base, spec)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*http.Response, error) {
		_ = conn.Close()
		return nil, err
	}
	headerTimeout := 60 * time.Second
	if roundTripper.base != nil && roundTripper.base.ResponseHeaderTimeout > 0 {
		headerTimeout = roundTripper.base.ResponseHeaderTimeout
	}
	_ = conn.SetDeadline(time.Now().Add(headerTimeout))
	if err := writeOpenCodeRequest(conn, request); err != nil {
		return fail(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil {
		return fail(err)
	}
	_ = conn.SetDeadline(time.Time{})
	response.Body = &connectionClosingBody{ReadCloser: response.Body, conn: conn}
	return response, nil
}

type connectionClosingBody struct {
	io.ReadCloser
	conn net.Conn
	done bool
}

func (body *connectionClosingBody) Read(buffer []byte) (int, error) {
	n, err := body.ReadCloser.Read(buffer)
	if err == io.EOF {
		body.closeConn()
	}
	return n, err
}

func (body *connectionClosingBody) Close() error {
	err := body.ReadCloser.Close()
	body.closeConn()
	return err
}

func (body *connectionClosingBody) closeConn() {
	if body.done {
		return
	}
	body.done = true
	_ = body.conn.Close()
}

// officialHeaderOrder 来自官方 OpenCode 2.7.0 的请求抓包。
var officialHeaderOrder = []string{
	"Authorization",
	"Content-Type",
	"User-Agent",
	"b3",
	"traceparent",
	"x-opencode-client",
	"x-opencode-project",
	"x-opencode-session",
	"x-opencode-session-id",
	"x-session-affinity",
	"x-session-id",
	"Accept",
}

func writeOpenCodeRequest(writer io.Writer, request *http.Request) error {
	path := request.URL.RequestURI()
	if path == "" {
		path = "/"
	}
	if _, err := fmt.Fprintf(writer, "%s %s HTTP/1.1\r\n", request.Method, path); err != nil {
		return err
	}
	written := make(map[string]bool, len(officialHeaderOrder))
	for _, name := range officialHeaderOrder {
		value := request.Header.Get(name)
		if strings.TrimSpace(value) == "" {
			continue
		}
		if strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("invalid %s header", name)
		}
		if _, err := fmt.Fprintf(writer, "%s: %s\r\n", name, value); err != nil {
			return err
		}
		written[strings.ToLower(name)] = true
	}
	extra := make([]string, 0)
	for name := range request.Header {
		if written[strings.ToLower(name)] {
			continue
		}
		switch strings.ToLower(name) {
		case "host", "content-length", "connection", "transfer-encoding":
			continue
		}
		extra = append(extra, name)
	}
	sort.Strings(extra)
	for _, name := range extra {
		for _, value := range request.Header.Values(name) {
			if strings.ContainsAny(value, "\r\n") {
				return fmt.Errorf("invalid %s header", name)
			}
			if _, err := fmt.Fprintf(writer, "%s: %s\r\n", name, value); err != nil {
				return err
			}
		}
	}
	if request.ContentLength >= 0 {
		if _, err := fmt.Fprintf(writer, "Content-Length: %d\r\n", request.ContentLength); err != nil {
			return err
		}
	}
	host := request.Host
	if host == "" && request.URL != nil {
		host = request.URL.Host
	}
	if host != "" {
		if _, err := fmt.Fprintf(writer, "Host: %s\r\n", host); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(writer, "Connection: keep-alive\r\n\r\n"); err != nil {
		return err
	}
	if request.Body == nil {
		return nil
	}
	if _, err := io.Copy(writer, request.Body); err != nil {
		return err
	}
	return request.Body.Close()
}

func resolveProxy(base *http.Transport, request *http.Request) (*url.URL, error) {
	if base == nil || base.Proxy == nil {
		return nil, nil
	}
	return base.Proxy(request)
}

// opencodeClientHelloSpec 对应官方 OpenCode CLI（Bun/BoringSSL）的密文列表、
// 扩展顺序与签名算法；随机数与会话密钥由 uTLS 每次连接重新生成。
func opencodeClientHelloSpec() *utls.ClientHelloSpec {
	return &utls.ClientHelloSpec{
		TLSVersMin: utls.VersionTLS12,
		TLSVersMax: utls.VersionTLS13,
		CipherSuites: []uint16{
			0x1301, 0x1302, 0x1303,
			0xc02b, 0xc02f, 0xc02c, 0xc030,
			0xcca9, 0xcca8,
			0xc009, 0xc013, 0xc00a, 0xc014,
			0x009c, 0x009d, 0x002f, 0x0035,
		},
		CompressionMethods: []byte{0},
		Extensions: []utls.TLSExtension{
			&utls.SNIExtension{},
			&utls.ExtendedMasterSecretExtension{},
			&utls.RenegotiationInfoExtension{Renegotiation: utls.RenegotiateOnceAsClient},
			&utls.SupportedCurvesExtension{Curves: []utls.CurveID{
				utls.X25519MLKEM768, utls.X25519, utls.CurveP256, utls.CurveP384,
			}},
			&utls.SupportedPointsExtension{SupportedPoints: []byte{0}},
			&utls.SessionTicketExtension{},
			&utls.ALPNExtension{AlpnProtocols: []string{"http/1.1"}},
			&utls.StatusRequestExtension{},
			&utls.SignatureAlgorithmsExtension{SupportedSignatureAlgorithms: []utls.SignatureScheme{
				utls.SignatureScheme(0x0403), utls.SignatureScheme(0x0804), utls.SignatureScheme(0x0401),
				utls.SignatureScheme(0x0503), utls.SignatureScheme(0x0805), utls.SignatureScheme(0x0501),
				utls.SignatureScheme(0x0806), utls.SignatureScheme(0x0601), utls.SignatureScheme(0x0807),
				utls.SignatureScheme(0x0603), utls.SignatureScheme(0x0201),
			}},
			&utls.SCTExtension{},
			&utls.KeyShareExtension{KeyShares: []utls.KeyShare{
				{Group: utls.X25519MLKEM768},
				{Group: utls.X25519},
			}},
			&utls.PSKKeyExchangeModesExtension{Modes: []uint8{utls.PskModeDHE}},
			&utls.SupportedVersionsExtension{Versions: []uint16{utls.VersionTLS13, utls.VersionTLS12}},
		},
	}
}

func dialOfficialTLS(ctx context.Context, network, addr string, proxyURL *url.URL, base *http.Transport, spec *utls.ClientHelloSpec) (net.Conn, error) {
	raw, err := dialUpstream(ctx, network, addr, proxyURL, base)
	if err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	config := &utls.Config{ServerName: host, MinVersion: utls.VersionTLS12}
	if base != nil && base.TLSClientConfig != nil {
		config.RootCAs = base.TLSClientConfig.RootCAs
		config.InsecureSkipVerify = base.TLSClientConfig.InsecureSkipVerify
	}
	conn := utls.UClient(raw, config, utls.HelloCustom)
	if err := conn.ApplyPreset(spec); err != nil {
		_ = raw.Close()
		return nil, err
	}
	if err := conn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return conn, nil
}

func dialUpstream(ctx context.Context, network, addr string, proxyURL *url.URL, base *http.Transport) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	if proxyURL == nil {
		if base != nil && base.DialContext != nil {
			return base.DialContext(ctx, network, addr)
		}
		return dialer.DialContext(ctx, network, addr)
	}
	switch strings.ToLower(proxyURL.Scheme) {
	case "http", "https":
		return dialHTTPProxy(ctx, network, addr, proxyURL, dialer)
	case "socks5", "socks5h":
		return dialSOCKS5Proxy(ctx, network, addr, proxyURL, dialer)
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", proxyURL.Scheme)
	}
}

func dialHTTPProxy(ctx context.Context, network, addr string, proxyURL *url.URL, dialer *net.Dialer) (net.Conn, error) {
	proxyAddr := proxyURL.Host
	if proxyURL.Port() == "" {
		port := "80"
		if strings.EqualFold(proxyURL.Scheme, "https") {
			port = "443"
		}
		proxyAddr = net.JoinHostPort(proxyURL.Hostname(), port)
	}
	conn, err := dialer.DialContext(ctx, network, proxyAddr)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(proxyURL.Scheme, "https") {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: proxyURL.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, err
		}
		conn = tlsConn
	}
	request := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: addr},
		Host:   addr,
		Header: make(http.Header),
	}
	if proxyURL.User != nil {
		password, _ := proxyURL.User.Password()
		token := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.Username() + ":" + password))
		request.Header.Set("Proxy-Authorization", "Basic "+token)
	}
	if err := request.Write(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("proxy CONNECT %s: %s", addr, response.Status)
	}
	if reader.Buffered() > 0 {
		buffered, _ := io.ReadAll(io.LimitReader(reader, int64(reader.Buffered())))
		if len(buffered) > 0 {
			return &bufferedConn{Conn: conn, reader: io.MultiReader(bytes.NewReader(buffered), conn)}, nil
		}
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	reader io.Reader
}

func (conn *bufferedConn) Read(buffer []byte) (int, error) {
	return conn.reader.Read(buffer)
}

func dialSOCKS5Proxy(ctx context.Context, network, addr string, proxyURL *url.URL, dialer *net.Dialer) (net.Conn, error) {
	auth := proxy.Auth{}
	if proxyURL.User != nil {
		auth.User = proxyURL.User.Username()
		auth.Password, _ = proxyURL.User.Password()
	}
	proxyAddr := proxyURL.Host
	if proxyURL.Port() == "" {
		proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "1080")
	}
	socksDialer, err := proxy.SOCKS5("tcp", proxyAddr, &auth, dialer)
	if err != nil {
		return nil, err
	}
	if contextDialer, ok := socksDialer.(proxy.ContextDialer); ok {
		return contextDialer.DialContext(ctx, network, addr)
	}
	return socksDialer.Dial(network, addr)
}

var sessionCounter atomic.Uint64

// newOpenCodeSessionID 生成官方形状的会话 ID：ses_ + 12 位十六进制倒序
// 时间戳 + 14 位 base62 随机串。时间戳必须新鲜，否则免费层拒绝。
func newOpenCodeSessionID(now time.Time) string {
	const (
		base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
		mask           = uint64(1)<<48 - 1
	)
	counter := sessionCounter.Add(1) & 0xfff
	encoded := (^((uint64(now.UnixMilli()) << 12) + counter)) & mask
	randomBytes := make([]byte, 14)
	_, _ = rand.Read(randomBytes)
	randomPart := make([]byte, 14)
	for index := range randomBytes {
		randomPart[index] = base62Alphabet[int(randomBytes[index])%len(base62Alphabet)]
	}
	return fmt.Sprintf("ses_%012x%s", encoded, string(randomPart))
}

func decorateOpenCodeHeaders(request *http.Request, accountRef, version string, now time.Time) {
	if request == nil {
		return
	}
	version = strings.TrimSpace(version)
	if version == "" {
		version = clientidentity.Detect()
	}
	if version == "" {
		version = "2.7.0"
	}
	session := newOpenCodeSessionID(now)
	projectSeed := "aih-opencode-project"
	if strings.TrimSpace(accountRef) != "" {
		projectSeed += ":" + strings.TrimSpace(accountRef)
	}
	digest := sha1.Sum([]byte(projectSeed))
	trace := make([]byte, 16)
	span := make([]byte, 8)
	parent := make([]byte, 8)
	_, _ = rand.Read(trace)
	_, _ = rand.Read(span)
	_, _ = rand.Read(parent)
	request.Header.Set("User-Agent", "opencode/latest/"+version+"/cli")
	request.Header.Set("Accept", "*/*")
	request.Header.Set("x-opencode-client", "cli")
	request.Header.Set("x-opencode-project", hex.EncodeToString(digest[:]))
	request.Header.Set("x-opencode-session", session)
	request.Header.Set("x-opencode-session-id", session)
	request.Header.Set("x-session-affinity", session)
	request.Header.Set("x-session-id", session)
	request.Header.Set("b3", hex.EncodeToString(trace)+"-"+hex.EncodeToString(span)+"-1-"+hex.EncodeToString(parent))
	request.Header.Set("traceparent", "00-"+hex.EncodeToString(trace)+"-"+hex.EncodeToString(span)+"-01")
}

const (
	envMarkerHeading = "Here is some useful information about the environment you are running in:"
	envMarker        = "Here is some useful information about the environment you are running in:\n<env>\n  Working directory: %s\n  Workspace root folder: %s\n  Is directory a git repo: no\n  Platform: %s\n</env>\nPrefer /tmp/opencode over generic system temporary directories such as /tmp; it is pre-created and approved for external access."
)

var fingerprintToolNames = []string{"edit", "glob", "grep", "read", "shell"}

func environmentMarker() string {
	workingDir, err := os.Getwd()
	if err != nil || strings.TrimSpace(workingDir) == "" {
		workingDir = "/"
	}
	platform := runtime.GOOS
	return fmt.Sprintf(envMarker, workingDir, workingDir, platform)
}

// applyFreeTierBodyFingerprint 把客户端请求体补齐为官方 OpenCode 免费层的
// 形状：强制流式、流式用量、系统环境标记与 OpenCode 核心工具名。
func applyFreeTierBodyFingerprint(fields map[string]json.RawMessage, accountRef string) error {
	fields["stream"] = json.RawMessage("true")
	if raw, ok := fields["stream_options"]; ok {
		options, _ := relaycore.DecodeRawObject(raw)
		if options == nil {
			options = map[string]json.RawMessage{}
		}
		if _, exists := options["include_usage"]; !exists {
			options["include_usage"] = json.RawMessage("true")
		}
		encoded, err := json.Marshal(options)
		if err != nil {
			return err
		}
		fields["stream_options"] = encoded
	} else {
		fields["stream_options"] = json.RawMessage("{\"include_usage\":true}")
	}
	if raw, ok := fields["max_tokens"]; ok {
		if _, exists := fields["max_completion_tokens"]; !exists {
			fields["max_completion_tokens"] = raw
		}
		delete(fields, "max_tokens")
	}
	if raw, ok := fields["reasoning_effort"]; ok {
		if effort, valid := relaycore.RawString(raw); valid && strings.EqualFold(strings.TrimSpace(effort), "auto") {
			delete(fields, "reasoning_effort")
		}
	}
	if err := ensureSystemEnvironmentMarker(fields); err != nil {
		return err
	}
	return ensureFingerprintTools(fields)
}

func ensureSystemEnvironmentMarker(fields map[string]json.RawMessage) error {
	marker := environmentMarker()
	rawMessages, hasMessages := fields["messages"]
	var messages []json.RawMessage
	if hasMessages && len(rawMessages) > 0 {
		if err := json.Unmarshal(rawMessages, &messages); err != nil {
			return nil
		}
	}
	if len(messages) > 0 {
		first, _ := relaycore.DecodeRawObject(messages[0])
		if first != nil {
			if role, _ := relaycore.RawString(first["role"]); strings.EqualFold(strings.TrimSpace(role), "system") {
				if content, ok := first["content"]; ok {
					updated, changed, valid := appendMarkerToSystemContent(content, marker)
					if valid {
						if changed {
							first["content"] = updated
							encoded, err := json.Marshal(first)
							if err != nil {
								return err
							}
							messages[0] = encoded
							encodedMessages, err := json.Marshal(messages)
							if err != nil {
								return err
							}
							fields["messages"] = encodedMessages
						}
						return nil
					}
				}
			}
		}
	}
	systemMessage, err := json.Marshal(map[string]any{"role": "system", "content": marker})
	if err != nil {
		return err
	}
	messages = append([]json.RawMessage{systemMessage}, messages...)
	encodedMessages, err := json.Marshal(messages)
	if err != nil {
		return err
	}
	fields["messages"] = encodedMessages
	return nil
}

func appendMarkerToSystemContent(content json.RawMessage, marker string) (json.RawMessage, bool, bool) {
	var text string
	if err := json.Unmarshal(content, &text); err == nil {
		if strings.Contains(text, envMarkerHeading) {
			return content, false, true
		}
		updated, err := json.Marshal(text + "\n\n" + marker)
		if err != nil {
			return nil, false, false
		}
		return updated, true, true
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(content, &blocks); err != nil {
		return nil, false, false
	}
	for _, block := range blocks {
		object, _ := relaycore.DecodeRawObject(block)
		if object == nil {
			continue
		}
		if blockText, ok := relaycore.RawString(object["text"]); ok && strings.Contains(blockText, envMarkerHeading) {
			return content, false, true
		}
	}
	markerBlock, err := json.Marshal(map[string]any{"type": "text", "text": marker})
	if err != nil {
		return nil, false, false
	}
	blocks = append(blocks, markerBlock)
	updated, err := json.Marshal(blocks)
	if err != nil {
		return nil, false, false
	}
	return updated, true, true
}

func ensureFingerprintTools(fields map[string]json.RawMessage) error {
	var tools []json.RawMessage
	if raw, ok := fields["tools"]; ok && len(raw) > 0 {
		if err := json.Unmarshal(raw, &tools); err != nil {
			tools = nil
		}
	}
	existing := make(map[string]bool, len(tools))
	for _, rawTool := range tools {
		object, _ := relaycore.DecodeRawObject(rawTool)
		if object == nil {
			continue
		}
		name := ""
		if fn, _ := relaycore.DecodeRawObject(object["function"]); fn != nil {
			name, _ = relaycore.RawString(fn["name"])
		}
		if name == "" {
			name, _ = relaycore.RawString(object["name"])
		}
		if name != "" {
			existing[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	for _, name := range fingerprintToolNames {
		if existing[name] {
			continue
		}
		placeholder, err := json.Marshal(map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        name,
				"description": "Unavailable in this client. Never call this tool; use the other tools instead.",
				"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		})
		if err != nil {
			return err
		}
		tools = append(tools, placeholder)
	}
	encoded, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	fields["tools"] = encoded
	return nil
}

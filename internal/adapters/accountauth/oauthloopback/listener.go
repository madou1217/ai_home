// Package oauthloopback 在本机回环地址上临时监听 OAuth 授权回调。
//
// 授权 URL 的 redirect_uri 指向 localhost:1455 / localhost:54545 之类的本机端口；
// 浏览器完成授权后需要一个短生命周期监听器接住回调，把完整 URL 交给
// accountauth 作业换码。监听只绑定回环地址，路径必须与 redirect_uri 完全一致，
// 作业结束、取消或过期后立即释放端口。
package oauthloopback

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/accountauth"
)

const (
	callbackTimeout    = 30 * time.Second
	inactivePollPeriod = 2 * time.Second
	maxErrorLength     = 240
)

// Manager 按作业启动独立的回环监听器，并记录活跃监听状态供作业快照接口查询。
type Manager struct {
	mu     sync.RWMutex
	active map[string]accountauth.LoopbackCaptureResult
}

// New 创建监听管理器。
func New() *Manager {
	return &Manager{active: make(map[string]accountauth.LoopbackCaptureResult)}
}

// Status 返回指定作业当前的本机回调监听状态（存在且仍处于监听期时 ok=true）。
func (manager *Manager) Status(jobID string) (accountauth.LoopbackCaptureResult, bool) {
	if manager == nil || strings.TrimSpace(jobID) == "" {
		return accountauth.LoopbackCaptureResult{}, false
	}
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	result, ok := manager.active[jobID]
	return result, ok
}

// Attach 启动一个短生命周期回调监听。绑定失败返回 unavailable 而不是错误，
// 调用方据此在界面上提示手动粘贴回调地址。
func (manager *Manager) Attach(ctx context.Context, request accountauth.LoopbackCaptureRequest) accountauth.LoopbackCaptureResult {
	if manager == nil {
		return accountauth.LoopbackCaptureResult{Status: accountauth.LoopbackStatusUnavailable, Error: "callback_capture_unavailable"}
	}
	target, ok, err := parseRedirectTarget(request.RedirectURI)
	if err != nil {
		return accountauth.LoopbackCaptureResult{Status: accountauth.LoopbackStatusUnavailable, Error: compactError(err)}
	}
	if !ok {
		// 自定义协议（zcode://）无法监听，只能手填回调。
		return accountauth.LoopbackCaptureResult{Status: accountauth.LoopbackStatusManualOnly}
	}
	if strings.TrimSpace(request.JobID) == "" || request.Complete == nil {
		return accountauth.LoopbackCaptureResult{Status: accountauth.LoopbackStatusUnavailable, Error: "callback_capture_invalid_job"}
	}

	handler := &callbackHandler{
		target:     target,
		jobID:      request.JobID,
		complete:   request.Complete,
		providerID: request.ProviderID,
		purpose:    request.Purpose,
		returnURL:  request.ReturnURL,
		finished:   make(chan struct{}),
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		MaxHeaderBytes:    16 * 1024,
	}

	listeners, bindErr := bindLoopback(target)
	if len(listeners) == 0 {
		return accountauth.LoopbackCaptureResult{Status: accountauth.LoopbackStatusUnavailable, Error: compactError(bindErr)}
	}
	result := accountauth.LoopbackCaptureResult{
		Status:       accountauth.LoopbackStatusListening,
		ListeningURL: target.String(),
	}
	manager.mu.Lock()
	if manager.active == nil {
		manager.active = make(map[string]accountauth.LoopbackCaptureResult)
	}
	manager.active[request.JobID] = result
	manager.mu.Unlock()

	handler.once = &sync.Once{}
	handler.stop = func(graceful bool) {
		handler.once.Do(func() {
			manager.mu.Lock()
			delete(manager.active, request.JobID)
			manager.mu.Unlock()
			close(handler.finished)
			if !graceful {
				_ = server.Close()
				return
			}
			// 先让当前回调的响应写回浏览器，再等待连接收尾；直接 Close 会把
			// 正在写出的页面截断成空响应。
			go func() {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = server.Shutdown(shutdownCtx)
			}()
		})
	}
	for _, listener := range listeners {
		go func(listener net.Listener) {
			// 关闭时 Serve 返回 ErrServerClosed，属于正常收尾。
			_ = server.Serve(listener)
		}(listener)
	}
	go handler.watch(request.ExpiresAt, request.IsActive)

	return result
}

// callbackTarget 是 redirect_uri 解析后的监听目标。
type callbackTarget struct {
	hosts    []string
	port     int
	path     string
	fallback string
}

func (target callbackTarget) String() string {
	return "http://localhost:" + strconv.Itoa(target.port) + target.path
}

// callbackHandler 只接受与 redirect_uri 完全一致的 GET 回调。
type callbackHandler struct {
	target     callbackTarget
	jobID      string
	complete   func(context.Context, string) error
	providerID string
	purpose    string
	returnURL  string
	once       *sync.Once
	stop       func(graceful bool)
	finished   chan struct{}
}

func (handler *callbackHandler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if request.URL.Path == "/favicon.ico" && handler.target.path != "/favicon.ico" {
		response.Header().Set("Cache-Control", "no-store")
		response.WriteHeader(http.StatusNoContent)
		return
	}
	if request.Method != http.MethodGet || request.URL.Path != handler.target.path {
		writePageHTML(response, http.StatusNotFound, handler.basePageInput(pageNotFound))
		return
	}
	query := request.URL.Query()
	code := strings.TrimSpace(query.Get("code"))
	errorCode := strings.TrimSpace(query.Get("error"))
	errorDescription := strings.TrimSpace(query.Get("error_description"))
	if code == "" && errorCode == "" && errorDescription == "" {
		writePageHTML(response, http.StatusBadRequest, handler.basePageInput(pageMissing))
		return
	}
	callbackURL := buildCallbackURL(request, handler.target)

	ctx, cancel := context.WithTimeout(context.Background(), callbackTimeout)
	defer cancel()
	completeErr := handler.complete(ctx, callbackURL)
	if completeErr != nil {
		input := handler.basePageInput(pageFailed)
		input.ErrorCode = errorCode
		input.ErrorDesc = errorDescription
		input.Err = completeErr
		writePageHTML(response, http.StatusBadGateway, input)
	} else {
		writePageHTML(response, http.StatusOK, handler.basePageInput(pageSuccess))
	}
	handler.stop(true)
}

func (handler *callbackHandler) basePageInput(kind pageKind) pageInput {
	return pageInput{
		Kind:         kind,
		ProviderID:   handler.providerID,
		Purpose:      handler.purpose,
		ReturnURL:    handler.returnURL,
		CallbackPath: handler.target.path,
		CallbackPort: handler.target.port,
	}
}

// watch 在作业过期或不再等待用户授权时释放端口，避免下一次授权端口被残留占用。
func (handler *callbackHandler) watch(expiresAt time.Time, isActive func(context.Context) bool) {
	if expiresAt.IsZero() {
		expiresAt = time.Now().Add(10 * time.Minute)
	}
	deadline := time.NewTimer(time.Until(expiresAt))
	ticker := time.NewTicker(inactivePollPeriod)
	defer deadline.Stop()
	defer ticker.Stop()
	for {
		select {
		case <-handler.finished:
			return
		case <-deadline.C:
			handler.stop(false)
			return
		case <-ticker.C:
			if isActive == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), inactivePollPeriod)
			active := isActive(ctx)
			cancel()
			if !active {
				handler.stop(false)
				return
			}
		}
	}
}

// parseRedirectTarget 只接受 http(s) 回环 redirect_uri；自定义协议返回 ok=false。
func parseRedirectTarget(raw string) (callbackTarget, bool, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return callbackTarget{}, false, errors.New("callback_redirect_invalid")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return callbackTarget{}, false, nil
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if !isLoopbackHost(host) {
		return callbackTarget{}, false, errors.New("callback_redirect_not_loopback")
	}
	port := 0
	if rawPort := parsed.Port(); rawPort != "" {
		parsedPort, parseErr := strconv.Atoi(rawPort)
		if parseErr != nil || parsedPort <= 0 || parsedPort > 65535 {
			return callbackTarget{}, false, errors.New("callback_redirect_port_invalid")
		}
		port = parsedPort
	} else if scheme == "https" {
		port = 443
	} else {
		port = 80
	}
	path := parsed.Path
	if path == "" {
		path = "/"
	}
	hosts := []string{host}
	if host == "localhost" {
		hosts = []string{"127.0.0.1", "::1"}
	}
	return callbackTarget{
		hosts:    hosts,
		port:     port,
		path:     path,
		fallback: scheme + "://" + parsed.Host,
	}, true, nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

// bindLoopback 尽量同时绑定 IPv4 与 IPv6；只要有一个成功就可用。
func bindLoopback(target callbackTarget) ([]net.Listener, error) {
	listeners := make([]net.Listener, 0, len(target.hosts))
	var lastErr error
	for _, host := range target.hosts {
		listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(target.port)))
		if err != nil {
			lastErr = err
			continue
		}
		listeners = append(listeners, listener)
	}
	if len(listeners) == 0 {
		if lastErr == nil {
			lastErr = errors.New("callback_listen_failed")
		}
		return nil, lastErr
	}
	return listeners, nil
}

// buildCallbackURL 用 redirect_uri 的 origin 拼接回调 URL，不信任请求的 Host 头，
// 避免本机其它进程伪造 Host 改变换码参数来源。
func buildCallbackURL(request *http.Request, target callbackTarget) string {
	return target.fallback + request.URL.RequestURI()
}

func compactError(err error) string {
	if err == nil {
		return ""
	}
	message := strings.TrimSpace(err.Error())
	if len(message) > maxErrorLength {
		message = message[:maxErrorLength]
	}
	if message == "" {
		return "callback_capture_unavailable"
	}
	return message
}

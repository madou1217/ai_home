package accountauth

import (
	"context"
	"net/url"
	"strings"
	"time"
)

// 回调捕获状态与 WebUI 的 callbackCaptureStatus 同值。
const (
	// LoopbackStatusListening 表示监听已建立，浏览器回调会被自动接收。
	LoopbackStatusListening = "listening"
	// LoopbackStatusManualOnly 表示 redirect_uri 不是可监听的 HTTP 回环地址，只能手填。
	LoopbackStatusManualOnly = "manual_only"
	// LoopbackStatusUnavailable 表示监听启动失败，保留手动提交回调的兜底路径。
	LoopbackStatusUnavailable = "unavailable"
)

// LoopbackPurposeCLI 标记来自命令行直连登录的回调捕获。
const LoopbackPurposeCLI = "cli"

// LoopbackCaptureRequest 是一次 OAuth 作业的本机回调监听参数。
type LoopbackCaptureRequest struct {
	// JobID 是作业标识。
	JobID string
	// RedirectURI 是授权 URL 里的 redirect_uri，决定监听端口与路径。
	RedirectURI string
	// ExpiresAt 是作业过期时刻；零值按默认窗口处理。
	ExpiresAt time.Time
	// IsActive 可选：返回作业是否仍在等待；为 false 时释放监听。
	IsActive func(context.Context) bool
	// Complete 在收到回调 URL 后执行换码与账号写入。
	Complete func(ctx context.Context, callbackURL string) error
	// ProviderID 可选：发起授权的 Provider，用于回调结果页展示平台名称与图标。
	ProviderID string
	// Purpose 可选：授权用途（register / reauth / cli 等），用于回调结果页场景说明。
	Purpose string
	// ReturnURL 可选：完成授权后「返回 AI Home」的跳转地址，只接受 http/https。
	ReturnURL string
}

// LoopbackCaptureResult 是监听启动结果。
type LoopbackCaptureResult struct {
	Status       string
	ListeningURL string
	Error        string
}

// LoopbackCapture 按作业启动本机 OAuth 回调监听。
//
// 实现必须只绑定回环地址，并在作业结束、取消或过期后释放端口；启动失败返回
// LoopbackStatusUnavailable 而不是让整个授权作业失败。
type LoopbackCapture interface {
	Attach(ctx context.Context, request LoopbackCaptureRequest) LoopbackCaptureResult
}

// RedirectURIFromAuthorizationURL 从授权 URL 的查询参数里取 redirect_uri。
//
// 授权地址只在创建响应里交付一次；回调监听和前端展示只需要这一个派生值，
// 不需要传输层各自复制一套解析逻辑。
func RedirectURIFromAuthorizationURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return ""
	}
	query := parsed.Query()
	for _, key := range []string{"redirect_uri", "redirectUri", "redirect"} {
		if value := strings.TrimSpace(query.Get(key)); value != "" {
			return value
		}
	}
	return ""
}

// WebUIAccountsReturnURL 从 WebUI 请求的 Origin / Referer 推导账号页回跳地址。
//
// 只保留经过校验的 http(s) scheme 与 Host，路径固定为 WebUI 账号页（base /ui + /accounts），
// 不信任请求传入的任意路径，也不回传 Origin: null 或非 http(s) 来源。
func WebUIAccountsReturnURL(origin, referer string) string {
	if base := httpOrigin(origin); base != "" {
		return base + "/ui/accounts"
	}
	if parsed, ok := httpURL(referer); ok {
		return parsed.Scheme + "://" + parsed.Host + "/ui/accounts"
	}
	return ""
}

func httpOrigin(raw string) string {
	parsed, ok := httpURL(strings.TrimSpace(raw))
	if !ok {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func httpURL(raw string) (*url.URL, bool) {
	if raw == "" || raw == "null" {
		return nil, false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return nil, false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, false
	}
	if parsed.Host == "" || parsed.User != nil {
		return nil, false
	}
	return parsed, true
}

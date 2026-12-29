package inferencegateway

import (
	"context"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/inference"
)

type accountProxyContextKey struct{}
type accountEgressInfoContextKey struct{}
type accountProxyMetaContextKey struct{}
type callerManagedEgressFailoverKey struct{}

// AccountEgressInfo 描述账号出口的完整解析结果，避免调用方把「显式直连」与
// 「未绑定（可沿用环境代理）」混为一谈。
type AccountEgressInfo struct {
	Bound    bool
	Direct   bool
	Mode     string // pool / url / system / tun / direct / ssh / unbound
	ProxyURL string
}

// AccountEgressDetailResolver 是 AccountEgressResolver 的可选扩展端口：
// 返回完整出口模式（含显式 direct），便于传输层禁止环境代理泄漏与观测记录。
type AccountEgressDetailResolver interface {
	ResolveAccountEgressInfo(
		ctx context.Context,
		provider inference.ProviderID,
		accountRef string,
	) (AccountEgressInfo, error)
}

// AccountProxyMetadata 记录当前上游尝试的账号元信息，便于传输层在未进入业务处理前触发出口轮换。
type AccountProxyMetadata struct {
	Provider   inference.ProviderID
	AccountRef string
	Model      string
}

// AccountEgressResolver 返回账号当前应使用的出口代理。
// required=true 表示账号绑定了出口；url 为空时调用方必须失败关闭。
type AccountEgressResolver interface {
	ResolveAccountProxy(
		ctx context.Context,
		provider inference.ProviderID,
		accountRef string,
	) (proxyURL string, required bool, err error)
}

// AccountEgressFailover 是 AccountEgressResolver 的可选扩展端口：
// 在请求未进入上游业务处理（零字节已发或握手前传输中断）时冷却故障出口节点并轮换车道。
type AccountEgressFailover interface {
	FailoverAccountProxy(
		ctx context.Context,
		provider inference.ProviderID,
		accountRef string,
		model string,
		proxyURL string,
		reason string,
		startedAt time.Time,
	) (rotated bool, fromNode string, toNode string, nextProxyURL string)
	NoteAccountProxySuccess(accountRef string)
}

// WithAccountProxyURL 把本次上游调用的账号出口代理写入 Context。
func WithAccountProxyURL(ctx context.Context, proxyURL string) context.Context {
	value := strings.TrimSpace(proxyURL)
	if value == "" {
		return ctx
	}
	return context.WithValue(ctx, accountProxyContextKey{}, value)
}

// AccountProxyURL 读取本次上游调用的账号出口代理；空串表示直连。
func AccountProxyURL(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(accountProxyContextKey{}).(string)
	return strings.TrimSpace(value)
}

// WithAccountEgressInfo 把完整账号出口决策写入 Context。
func WithAccountEgressInfo(ctx context.Context, info AccountEgressInfo) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, accountEgressInfoContextKey{}, info)
}

// AccountEgressInfoFromContext 读取完整账号出口决策。
func AccountEgressInfoFromContext(ctx context.Context) (AccountEgressInfo, bool) {
	if ctx == nil {
		return AccountEgressInfo{}, false
	}
	info, ok := ctx.Value(accountEgressInfoContextKey{}).(AccountEgressInfo)
	return info, ok
}

// WithAccountProxyMeta 把本次上游调用的 Provider / 账号 / 模型写入 Context。
func WithAccountProxyMeta(ctx context.Context, provider inference.ProviderID, accountRef, model string) context.Context {
	ref := strings.TrimSpace(accountRef)
	if ref == "" {
		return ctx
	}
	return context.WithValue(ctx, accountProxyMetaContextKey{}, AccountProxyMetadata{
		Provider:   provider,
		AccountRef: ref,
		Model:      strings.TrimSpace(model),
	})
}

// AccountProxyMeta 读取本次上游调用的账号元信息。
func AccountProxyMeta(ctx context.Context) AccountProxyMetadata {
	if ctx == nil {
		return AccountProxyMetadata{}
	}
	value, _ := ctx.Value(accountProxyMetaContextKey{}).(AccountProxyMetadata)
	return value
}

// WithCallerManagedEgressFailover 标记调用方已在外层重试循环接管出口轮换，
// 避免底层 HTTP 传输层再叠加一次内层轮换造成重试次数相乘。
func WithCallerManagedEgressFailover(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, callerManagedEgressFailoverKey{}, true)
}

// CallerManagedEgressFailover 报告调用方是否已接管出口轮换。
func CallerManagedEgressFailover(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	value, _ := ctx.Value(callerManagedEgressFailoverKey{}).(bool)
	return value
}

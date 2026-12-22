package inferencegateway

import (
	"context"
	"errors"
	"strings"

	"github.com/madou1217/ai_home/application/gatewaytraffic"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

var (
	// ErrInvalidPinnedAccount 表示请求级固定账号不是规范 AccountRef。
	ErrInvalidPinnedAccount = errors.New("固定推理账号无效")
)

// pinnedAccountContextKey 使用私有零尺寸类型隔离请求级路由元数据。
type pinnedAccountContextKey struct{}

// WithPinnedAccount 返回只携带固定 AccountRef 的子 Context。
//
// 本函数不读取账号或凭据；账号资格仍由征召器按模型、运行态和认证合同校验。
func WithPinnedAccount(
	ctx context.Context,
	accountRef accountcore.AccountRef,
) (context.Context, error) {
	if ctx == nil || !accountRef.IsValid() {
		return nil, ErrInvalidPinnedAccount
	}
	if StrictPinnedAccount(ctx) {
		if prior, ok := PinnedAccount(ctx); !ok || prior != accountRef {
			return nil, ErrInvalidPinnedAccount
		}
	}
	return context.WithValue(ctx, pinnedAccountContextKey{}, accountRef), nil
}

// accountObserverContextKey 隔离请求级「本次尝试使用了哪个账号」观察者。
type accountObserverContextKey struct{}

// AccountObserver 在每次单账号尝试开始前收到账号与 Provider；最后一次调用即服务该请求的账号。
// HTTP 入站用它在响应头提交前写入 x-aih-server-account-ref（与 Node 宿主一致）。
type AccountObserver func(accountRef accountcore.AccountRef, providerID string)

// WithAccountObserver 返回携带账号观察者的子 Context；nil 观察者原样返回。
func WithAccountObserver(ctx context.Context, observer AccountObserver) context.Context {
	if ctx == nil || observer == nil {
		return ctx
	}
	return context.WithValue(ctx, accountObserverContextKey{}, observer)
}

// observeAccount 通知当前请求的账号观察者（若有）。
func observeAccount(ctx context.Context, accountRef accountcore.AccountRef, providerID string) {
	if ctx == nil {
		return
	}
	if observer, ok := ctx.Value(accountObserverContextKey{}).(AccountObserver); ok && observer != nil {
		observer(accountRef, providerID)
	}
}

// PinnedAccount 返回请求明确固定的账号；未设置时返回 false。
func PinnedAccount(ctx context.Context) (accountcore.AccountRef, bool) {
	if ctx == nil {
		return "", false
	}
	accountRef, ok := ctx.Value(pinnedAccountContextKey{}).(accountcore.AccountRef)
	return accountRef, ok && accountRef.IsValid()
}

// fallbackAccountContextKey 保存钉选回落时必须排除的原钉选账号。
type fallbackAccountContextKey struct{}

// withoutPinnedAccount 返回摘掉固定账号的子 Context，供钉选回落普通账号池使用。
//
// 原钉选账号在本请求内已尝试失败（或不可调度），而请求级失败要到请求结束才结算
// 冷却，因此回落征召显式排除它，避免同一请求再打一次刚失败的账号。
func withoutPinnedAccount(ctx context.Context) context.Context {
	accountRef, pinned := PinnedAccount(ctx)
	if !pinned {
		return ctx
	}
	ctx = context.WithValue(ctx, pinnedAccountContextKey{}, accountcore.AccountRef(""))
	return context.WithValue(ctx, fallbackAccountContextKey{}, accountRef)
}

// excludedFallbackAccount 返回钉选回落时排除的账号。
func excludedFallbackAccount(ctx context.Context) (accountcore.AccountRef, bool) {
	if ctx == nil {
		return "", false
	}
	accountRef, ok := ctx.Value(fallbackAccountContextKey{}).(accountcore.AccountRef)
	return accountRef, ok && accountRef.IsValid()
}

// FallbackPinnedAccount reports the original pinned account while a non-strict
// pin runs its fallback phase. The account remains excluded from recruitment;
// this is only evidence that the request originated from an explicit pin.
func FallbackPinnedAccount(ctx context.Context) (accountcore.AccountRef, bool) {
	return excludedFallbackAccount(ctx)
}

// requestSessionKeyContextKey 隔离请求级会话标识，用于账号会话亲和。
type requestSessionKeyContextKey struct{}

// WithRequestSessionKey 返回携带请求会话标识的子 Context；空标识原样返回。
func WithRequestSessionKey(ctx context.Context, sessionKey string) context.Context {
	if ctx == nil || sessionKey == "" {
		return ctx
	}
	gatewaytraffic.From(ctx).BindSession(sessionKey)
	return context.WithValue(ctx, requestSessionKeyContextKey{}, sessionKey)
}

// quotaBucketContextKey 标记本次尝试消费的额度档位。
type quotaBucketContextKey struct{}

// ContextWithQuotaBucket 把额度档位带给用量记账；空值不写入。
func ContextWithQuotaBucket(ctx context.Context, bucket string) context.Context {
	trimmed := strings.TrimSpace(bucket)
	if ctx == nil || trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, quotaBucketContextKey{}, trimmed)
}

// RequestQuotaBucket 返回本次尝试消费的额度档位；空表示不区分档位。
func RequestQuotaBucket(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	bucket, _ := ctx.Value(quotaBucketContextKey{}).(string)
	return bucket
}

// RequestSessionKey 返回请求会话标识；未设置时返回空字符串。
func RequestSessionKey(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	sessionKey, _ := ctx.Value(requestSessionKeyContextKey{}).(string)
	return sessionKey
}

// strictPinnedAccountContextKey is opt-in; ordinary preferred pins retain
// their existing fallback behavior.
type strictPinnedAccountContextKey struct{}

func WithStrictPinnedAccount(ctx context.Context) (context.Context, error) {
	if _, ok := PinnedAccount(ctx); !ok {
		return nil, ErrInvalidPinnedAccount
	}
	return context.WithValue(ctx, strictPinnedAccountContextKey{}, true), nil
}

func StrictPinnedAccount(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	strict, _ := ctx.Value(strictPinnedAccountContextKey{}).(bool)
	return strict
}

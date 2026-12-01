// Package accountscope 在单次上游调用内传递账号引用，供适配器派生账号级
// 会话命名空间；不进入任何请求头或日志。
package accountscope

import (
	"context"

	accountcore "github.com/madou1217/ai_home/core/accounts"
)

type key struct{}

// With 把本次调用的账号引用放进 Context；空引用原样返回。
func With(ctx context.Context, ref accountcore.AccountRef) context.Context {
	if ctx == nil || !ref.IsValid() {
		return ctx
	}
	return context.WithValue(ctx, key{}, ref.String())
}

// From 读取本次调用的账号引用；没有时返回空串。
func From(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(key{}).(string)
	return value
}

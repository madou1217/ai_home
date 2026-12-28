package effortbinding

import (
	"context"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/core/inference"
)

// Intent 是一次请求的客户端推理档位意图。
//
// Explicit=false（如 --effort high）：Source 是客户端意图，优先查持久化绑定，
// 该 Source 没有任何持久化绑定时交回现有自动阶梯对齐。
// Explicit=true（如 --effort high:xhigh）：本次请求显式指定 Source → Target 映射，
// 不使用持久化规则、不做跨目标档位回退，找不到支持 Target 的候选即如实失败。
type Intent struct {
	Source   inference.ReasoningEffort
	Target   inference.ReasoningEffort
	Explicit bool
}

// ParseSpec 解析 --effort 取值：支持 "high" 或 "high:xhigh"（大小写不敏感）。
func ParseSpec(raw string) (Intent, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return Intent{}, ErrInvalidSpec
	}
	sourceText, targetText, hasColon := strings.Cut(trimmed, ":")
	if !hasColon {
		source := inference.ReasoningEffort(sourceText)
		if !source.IsValid() {
			return Intent{}, fmt.Errorf("%w: %q", ErrInvalidSpec, raw)
		}
		return Intent{Source: source}, nil
	}
	if strings.Contains(targetText, ":") {
		return Intent{}, fmt.Errorf("%w: %q", ErrInvalidSpec, raw)
	}
	source := inference.ReasoningEffort(strings.TrimSpace(sourceText))
	target := inference.ReasoningEffort(strings.TrimSpace(targetText))
	if !source.IsValid() || !target.IsValid() {
		return Intent{}, fmt.Errorf("%w: %q", ErrInvalidSpec, raw)
	}
	return Intent{Source: source, Target: target, Explicit: true}, nil
}

// Validate 校验 Intent 自身合法性。
func (intent Intent) Validate() error {
	if !intent.Source.IsValid() {
		return fmt.Errorf("%w: %q", ErrInvalidSource, intent.Source)
	}
	if intent.Explicit && !intent.Target.IsValid() {
		return fmt.Errorf("%w: %q", ErrInvalidTargetEffort, intent.Target)
	}
	return nil
}

// Spec 返回规范化字符串形式（"high" 或 "high:xhigh"）。
func (intent Intent) Spec() string {
	if intent.Explicit {
		return string(intent.Source) + ":" + string(intent.Target)
	}
	return string(intent.Source)
}

// IntentFromSources 统一「显式头/参数 spec」与「请求体 effort」的优先级：
// 显式 spec 非空时以 spec 为准；否则使用请求体携带的 reasoning effort。
func IntentFromSources(specHeader string, bodyEffort inference.ReasoningEffort) (Intent, bool, error) {
	if trimmed := strings.TrimSpace(specHeader); trimmed != "" {
		intent, err := ParseSpec(trimmed)
		if err != nil {
			return Intent{}, false, err
		}
		return intent, true, nil
	}
	if bodyEffort == "" {
		return Intent{}, false, nil
	}
	if !bodyEffort.IsValid() {
		// 请求体档位不在 Canonical 词汇里时不接管（交回原有处理/上游裁决），也不报绑定错误。
		return Intent{}, false, nil
	}
	return Intent{Source: bodyEffort}, true, nil
}

type intentContextKey struct{}

// WithIntent 把已解析并校验的 Intent 放进请求上下文（HTTP 入站解析一次后全链路透传）。
func WithIntent(ctx context.Context, intent Intent) context.Context {
	if ctx == nil || intent.Validate() != nil {
		return ctx
	}
	return context.WithValue(ctx, intentContextKey{}, intent)
}

// IntentFromContext 读取 HTTP 入站中间件预先解析的 Intent。
func IntentFromContext(ctx context.Context) (Intent, bool) {
	if ctx == nil {
		return Intent{}, false
	}
	intent, ok := ctx.Value(intentContextKey{}).(Intent)
	return intent, ok && intent.Validate() == nil
}

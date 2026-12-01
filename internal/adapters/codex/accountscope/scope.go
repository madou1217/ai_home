// Package accountscope 在单次上游调用内传递账号引用，供适配器派生账号级
// 会话命名空间；不进入任何请求头或日志。
package accountscope

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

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

// Namespace 返回账号引用的稳定命名空间（16 位 hex）。
func Namespace(ref string) string {
	if ref == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(ref))
	return hex.EncodeToString(sum[:8])
}

// PromptCacheKey 把请求体中的 prompt_cache_key 追加账号命名空间。
// 没有该字段或 JSON 无法解析时原样返回。
func PromptCacheKey(payload []byte, namespace string) []byte {
	if namespace == "" || !bytes.Contains(payload, []byte("\"prompt_cache_key\"")) {
		return payload
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(payload, &object) != nil {
		return payload
	}
	raw, ok := object["prompt_cache_key"]
	if !ok {
		return payload
	}
	var key string
	if json.Unmarshal(raw, &key) != nil || strings.TrimSpace(key) == "" {
		return payload
	}
	encoded, err := json.Marshal(key + "-" + namespace)
	if err != nil {
		return payload
	}
	object["prompt_cache_key"] = encoded
	rewritten, err := json.Marshal(object)
	if err != nil {
		return payload
	}
	return rewritten
}

// NamespacedUUID 由（命名空间, 原值）派生稳定的 UUID 形状标识。
func NamespacedUUID(value string, namespace string) string {
	sum := sha256.Sum256([]byte(namespace + "|" + value))
	b := sum[:16]
	b[6] = (b[6] & 0x0f) | 0x50
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[0:4]) + "-" +
		hex.EncodeToString(b[4:6]) + "-" +
		hex.EncodeToString(b[6:8]) + "-" +
		hex.EncodeToString(b[8:10]) + "-" +
		hex.EncodeToString(b[10:16])
}

// Package effortspec 在推理入站解析 X-AIH-Effort-Spec 请求头为领域 Intent。
//
// 客户端（如 aih opencode relay --effort）通过该头传递完整规格（high 或 high:xhigh），
// 请求体里的 reasoning_effort 只是客户端档位值。入站解析一次放进 ctx，Canonical 与
// 家族透传链路上的后续 handler 共享同一个解析结果，非法值在触网前以 400 拒绝。
package effortspec

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/application/effortbinding"
)

// Middleware 解析并校验 X-AIH-Effort-Spec；未携带该头时原样透传。
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if next == nil {
			http.NotFound(response, request)
			return
		}
		if request == nil {
			next.ServeHTTP(response, request)
			return
		}
		raw := strings.TrimSpace(request.Header.Get(effortbinding.SpecHeaderName))
		if raw == "" {
			next.ServeHTTP(response, request)
			return
		}
		intent, err := effortbinding.ParseSpec(raw)
		if err != nil {
			response.Header().Set("Content-Type", "application/json; charset=utf-8")
			response.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(response).Encode(map[string]any{
				"error": map[string]string{
					"type":    "invalid_request_error",
					"code":    "invalid_effort_spec",
					"message": err.Error(),
				},
			})
			return
		}
		next.ServeHTTP(response, request.WithContext(effortbinding.WithIntent(request.Context(), intent)))
	})
}

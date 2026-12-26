// Package webuinetcompatapi 暴露 Windows TUN 兼容守护的读取与手动修复入口。
package webuinetcompatapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/netcompat"
)

const (
	// Path 是守护状态的只读契约。
	Path = "/v1/management/webui/netcompat"
	// RepairPath 手动触发一次完整修复（改配置/重启核心/重启网卡）。
	RepairPath = Path + "/repair"
	// 修复最多包含两次 18s 健康等待、两次 10s 稳定期校验和两次 Clash 重启，留足余量。
	repairTimeout = 150 * time.Second
)

// ErrInvalidDependencies 表示缺少鉴权或数据根。
var ErrInvalidDependencies = errors.New("网络兼容守护接口依赖无效")

// Authorizer 校验管理密钥。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Dependencies 是接口依赖。
type Dependencies struct {
	Authorizer Authorizer
	AIHomeDir  string
}

// Handler 处理 GET 状态与 POST 修复。
type Handler struct {
	authorizer Authorizer
	aiHomeDir  string
}

// NewHandler 创建守护状态入口。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{authorizer: dependencies.Authorizer, aiHomeDir: dependencies.AIHomeDir}, nil
}

// ServeHTTP 读取状态或执行修复。
func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.authorizer == nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "netcompat_unavailable"})
		return
	}
	if !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(response, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	switch request.URL.Path {
	case Path:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		writeJSON(response, http.StatusOK, map[string]any{"ok": true, "status": netcompat.ReadStatus(handler.aiHomeDir)})
	case RepairPath:
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		status := netcompat.ReadStatus(handler.aiHomeDir)
		if !status.Supported {
			writeJSON(response, http.StatusNotImplemented, map[string]any{"ok": false, "error": "netcompat_unsupported", "status": status})
			return
		}
		ctx, cancel := context.WithTimeout(request.Context(), repairTimeout)
		defer cancel()
		writeJSON(response, http.StatusOK, map[string]any{"ok": true, "status": netcompat.Repair(ctx, handler.aiHomeDir)})
	default:
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
	}
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

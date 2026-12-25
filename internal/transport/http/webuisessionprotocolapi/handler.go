// Package webuisessionprotocolapi exposes authenticated management endpoints
// for native protocol-level session intervention (Claude UDS, Codex app-server,
// Canonical Chat Runtime, and AGY persistent sessions).
package webuisessionprotocolapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/sessionprotocol"
	"github.com/madou1217/ai_home/internal/transport/http/httpjson"
)

const (
	Path           = "/v1/management/webui/session-protocol"
	TargetPath     = Path + "/targets/{targetKey}"
	TargetSendPath = Path + "/targets/{targetKey}/send"

	maxSendBodyBytes = 64 << 10
)

var ErrInvalidDependencies = errors.New("session protocol handler dependencies are invalid")

type Authorizer interface {
	Authorized(*http.Request) bool
}

type Dependencies struct {
	Authorizer Authorizer
	Service    *sessionprotocol.Service
}

type Handler struct {
	authorizer Authorizer
	service    *sessionprotocol.Service
}

func NewHandler(deps Dependencies) (*Handler, error) {
	if deps.Authorizer == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		authorizer: deps.Authorizer,
		service:    deps.Service,
	}, nil
}

func (h *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if h == nil || h.authorizer == nil {
		writeError(response, http.StatusServiceUnavailable, "protocol_unavailable", "协议介入服务不可用")
		return
	}
	if !h.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, http.StatusUnauthorized, "unauthorized", "需要管理密钥")
		return
	}
	if len(request.Header.Values("X-Aih-Server-Id")) != 0 || request.URL.RawQuery != "" {
		writeError(response, http.StatusForbidden, "target_not_allowed", "协议介入不接受未解析的目标或查询参数")
		return
	}
	if h.service == nil {
		writeError(response, http.StatusServiceUnavailable, "protocol_unavailable", "协议介入服务不可用")
		return
	}

	prefix := Path + "/targets/"
	rest, ok := strings.CutPrefix(request.URL.EscapedPath(), prefix)
	if !ok || rest == "" {
		writeError(response, http.StatusNotFound, "not_found", "session protocol route not found")
		return
	}
	rawKey, action, hasSlash := strings.Cut(rest, "/")
	targetKey, err := url.PathUnescape(rawKey)
	if err != nil || strings.TrimSpace(targetKey) == "" {
		writeError(response, http.StatusBadRequest, "invalid_target_key", "无效的会话目标标识")
		return
	}
	if !hasSlash {
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET")
			return
		}
		h.serveTarget(response, request, targetKey)
		return
	}
	if action == "send" {
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 POST")
			return
		}
		h.serveSend(response, request, targetKey)
		return
	}
	writeError(response, http.StatusNotFound, "not_found", "session protocol route not found")
}

func (h *Handler) serveTarget(response http.ResponseWriter, request *http.Request, targetKey string) {
	ep, err := h.service.ResolveTarget(request.Context(), targetKey)
	if err != nil {
		deliveries := h.service.Deliveries(targetKey)
		switch {
		case errors.Is(err, sessionprotocol.ErrInvalidRequest):
			writeError(response, http.StatusBadRequest, "invalid_target_key", "无效的会话目标标识")
		case errors.Is(err, sessionprotocol.ErrProtocolUnsupported):
			writeJSON(response, http.StatusOK, map[string]any{
				"ok":         true,
				"targetKey":  targetKey,
				"supported":  false,
				"endpoint":   nil,
				"deliveries": deliveries,
				"reason":     err.Error(),
			})
		case errors.Is(err, sessionprotocol.ErrSessionNotFound):
			writeError(response, http.StatusNotFound, "session_not_found", "当前服务器上没有该存活会话")
		default:
			writeError(response, http.StatusServiceUnavailable, "protocol_probe_failed", "无法探测目标会话协议端点")
		}
		return
	}
	h.service.RefreshDeliveries(targetKey, *ep)
	deliveries := h.service.Deliveries(targetKey)
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":         true,
		"targetKey":  targetKey,
		"supported":  true,
		"endpoint":   ep.CapabilityView,
		"deliveries": deliveries,
	})
}

func (h *Handler) serveSend(response http.ResponseWriter, request *http.Request, targetKey string) {
	var payload map[string]string
	err := httpjson.DecodeRequest(response, request, &payload, maxSendBodyBytes)
	switch {
	case errors.Is(err, httpjson.ErrBodyTooLarge):
		writeError(response, http.StatusRequestEntityTooLarge, "payload_too_large", "请求体过大")
		return
	case errors.Is(err, httpjson.ErrUnsupportedMediaType):
		writeError(response, http.StatusUnsupportedMediaType, "unsupported_media_type", "请求 Content-Type 必须是 application/json")
		return
	case err != nil || payload["body"] == "" || payload["requestId"] == "":
		writeError(response, http.StatusBadRequest, "invalid_protocol_request", "仅接受非空字符串 body、requestId 与可选 mode")
		return
	}
	if len(payload) > 3 {
		writeError(response, http.StatusBadRequest, "invalid_protocol_request", "存在未识别的请求字段")
		return
	}
	for k := range payload {
		if k != "body" && k != "requestId" && k != "mode" {
			writeError(response, http.StatusBadRequest, "invalid_protocol_request", "存在未识别的请求字段")
			return
		}
	}

	receipt, delivery, err := h.service.Send(request.Context(), sessionprotocol.SendRequest{
		TargetKey: targetKey,
		Body:      payload["body"],
		RequestID: payload["requestId"],
		From:      "webui",
		Mode:      payload["mode"],
	})
	if err != nil {
		writeProtocolError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":        true,
		"targetKey": targetKey,
		"receipt":   receipt,
		"delivery":  delivery,
	})
}

func writeProtocolError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sessionprotocol.ErrInvalidRequest):
		writeError(response, http.StatusBadRequest, "invalid_protocol_request", err.Error())
	case errors.Is(err, sessionprotocol.ErrSessionNotFound):
		writeError(response, http.StatusNotFound, "session_not_found", "当前服务器上没有该存活会话")
	case errors.Is(err, sessionprotocol.ErrProtocolUnsupported):
		writeError(response, http.StatusUnprocessableEntity, "protocol_unsupported", err.Error())
	case errors.Is(err, sessionprotocol.ErrTargetNotReady):
		writeError(response, http.StatusConflict, "protocol_target_not_ready", err.Error())
	case errors.Is(err, sessionprotocol.ErrTargetBusy):
		writeError(response, http.StatusConflict, "protocol_target_busy", err.Error())
	case errors.Is(err, sessionprotocol.ErrRequestConflict):
		writeError(response, http.StatusConflict, "protocol_request_conflict", "requestId 已用于其他消息内容")
	default:
		writeError(response, http.StatusBadGateway, "protocol_send_failed", err.Error())
	}
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

func writeError(response http.ResponseWriter, status int, code, message string) {
	writeJSON(response, status, map[string]any{
		"ok":      false,
		"error":   code,
		"message": message,
	})
}

package webuicollaborationapi

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/collaboration"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/transport/http/httpjson"
)

const (
	windowsPrefix      = Path + "/windows/"
	WindowMessagesPath = windowsPrefix + "{sessionKey}/messages"
	windowProbeTimeout = 8 * time.Second
	maxWindowNoteBytes = 64 << 10
)

var windowSessionKey = regexp.MustCompile(`^native:[0-9a-f]{40}$`)

// LiveSessionCollector excludes historical and cached rows without a verified pane.
type LiveSessionCollector interface {
	CollectLiveSessions(context.Context) ([]persistent.SessionRow, error)
}

type windowMessagesResponse struct {
	OK         bool                    `json:"ok"`
	SessionKey string                  `json:"sessionKey"`
	Messages   []collaboration.Message `json:"messages"`
}

type windowNoteResponse struct {
	OK         bool                  `json:"ok"`
	SessionKey string                `json:"sessionKey"`
	Message    collaboration.Message `json:"message"`
}

func (handler *Handler) serveWindowMessages(response http.ResponseWriter, request *http.Request, key string) {
	if request.Method != http.MethodGet && request.Method != http.MethodPost {
		response.Header().Set("Allow", "GET, POST")
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET 和 POST")
		return
	}
	// The proxy consumes both header and query targets. This endpoint takes no
	// query parameters: never reinterpret an unconsumed target as this server.
	if len(request.Header.Values("X-Aih-Server-Id")) != 0 || request.URL.RawQuery != "" {
		writeError(response, http.StatusForbidden, "window_target_not_allowed", "窗口消息不接受未解析的目标或查询参数")
		return
	}
	if !windowSessionKey.MatchString(key) {
		writeError(response, http.StatusBadRequest, "invalid_session_key", "无效的原生窗口标识")
		return
	}
	if handler.nativeSessions == nil || !filepath.IsAbs(handler.aiHomeDir) {
		writeError(response, http.StatusServiceUnavailable, "collaboration_unavailable", "窗口协作不可用")
		return
	}

	// Finish reading the bounded body before probing, so a slow upload cannot
	// hold a previously verified window open for a later send.
	var note map[string]string
	if request.Method == http.MethodPost {
		// A map keeps field names case-sensitive. DecodeRequest also rejects
		// duplicate keys and trailing JSON. Never normalize the message text.
		err := httpjson.DecodeRequest(response, request, &note, maxWindowNoteBytes)
		switch {
		case errors.Is(err, httpjson.ErrBodyTooLarge):
			writeError(response, http.StatusRequestEntityTooLarge, "payload_too_large", "窗口消息请求体过大")
			return
		case errors.Is(err, httpjson.ErrUnsupportedMediaType):
			writeError(response, http.StatusUnsupportedMediaType, "unsupported_media_type", "请求 Content-Type 必须是 application/json")
			return
		case err != nil || len(note) != 2 || note["body"] == "" || note["requestId"] == "":
			writeError(response, http.StatusBadRequest, "invalid_window_note", "仅接受非空字符串 body 和 requestId")
			return
		}
	}

	ctx := request.Context()
	live, err := handler.liveWindow(ctx, key)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "terminal_directory_unavailable", "无法核对本机窗口清单")
		return
	}
	if !live {
		writeError(response, http.StatusNotFound, "window_not_found", "当前服务器上没有该存活窗口")
		return
	}
	if request.Method == http.MethodGet {
		messages, err := collaboration.ReadWindowConversation(ctx, handler.aiHomeDir, key)
		if err != nil {
			writeWindowError(response, err)
			return
		}
		if messages == nil {
			messages = []collaboration.Message{}
		}
		writeJSON(response, http.StatusOK, windowMessagesResponse{OK: true, SessionKey: key, Messages: messages})
		return
	}
	message, err := collaboration.SendWindowNote(ctx, handler.aiHomeDir, key, note["body"], note["requestId"])
	if err != nil {
		writeWindowError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, windowNoteResponse{OK: true, SessionKey: key, Message: message})
}

func (handler *Handler) liveWindow(parent context.Context, key string) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, windowProbeTimeout)
	defer cancel()
	rows, err := handler.nativeSessions.CollectLiveSessions(ctx)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		// Live denotes an attached client, not whether the pane is alive.
		if row.Pane != nil && persistent.NativeSessionKey(row) == key {
			// Size rechecks the same pane identity in case it changed during discovery.
			_, _, ok := row.Pane.Size(ctx)
			return ok, ctx.Err()
		}
	}
	return false, ctx.Err()
}

func writeWindowError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, collaboration.ErrInvalidWindowNote):
		writeError(response, http.StatusBadRequest, "invalid_window_note", "窗口消息正文或请求标识无效")
	case errors.Is(err, collaboration.ErrRequestConflict):
		writeError(response, http.StatusConflict, "window_request_conflict", "requestId 已用于其他窗口或消息内容")
	default:
		writeError(response, http.StatusInternalServerError, "window_messages_failed", "窗口消息操作失败")
	}
}

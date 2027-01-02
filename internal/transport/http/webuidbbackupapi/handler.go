// Package webuidbbackupapi 提供受管数据库备份的管理面接口（列表/创建/校验/删除/清理/设置/恢复暂存）。
package webuidbbackupapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/dbbackup"
)

// Path 是备份管理接口的基础路径（router 会自动派生 /v0/webui/backup-db 公开入口）。
const Path = "/v1/management/webui/backup-db"

const maxBodyBytes = 32 * 1024

// Authorizer 校验管理请求授权。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Dependencies 汇总接口依赖。
type Dependencies struct {
	Authorizer Authorizer
	Service    *dbbackup.Service
}

// Handler 处理备份管理请求。
type Handler struct {
	authorizer Authorizer
	service    *dbbackup.Service
}

func NewHandler(deps Dependencies) (*Handler, error) {
	if deps.Authorizer == nil || deps.Service == nil {
		return nil, errors.New("backup_db_api_dependencies_required")
	}
	return &Handler{authorizer: deps.Authorizer, service: deps.Service}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorizer.Authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized", "message": "管理鉴权失败"})
		return
	}
	action := strings.TrimSpace(r.PathValue("action"))
	if action == "" {
		action = path.Base(strings.TrimSuffix(r.URL.Path, "/"))
	}
	switch r.Method {
	case http.MethodGet:
		ov, err := h.service.Overview(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "overview_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, ov)
		return
	case http.MethodPost:
		h.handlePost(w, r, action)
		return
	default:
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
	}
}

func (h *Handler) handlePost(w http.ResponseWriter, r *http.Request, action string) {
	var body struct {
		ID              string `json:"id"`
		Note            string `json:"note"`
		Keep            int    `json:"keep"`
		AutoEnabled     *bool  `json:"autoEnabled"`
		IntervalMinutes int    `json:"intervalMinutes"`
		MaxCount        int    `json:"maxCount"`
		MinFreeGB       int    `json:"minFreeGB"`
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_json", "message": "请求体必须是 JSON 对象"})
				return
			}
		}
	}
	switch action {
	case "create":
		h.startJob(w, "create", "", body.Note)
	case "verify":
		if strings.TrimSpace(body.ID) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "id_required", "message": "缺少备份 ID"})
			return
		}
		h.startJob(w, "verify", body.ID, "")
	case "restore":
		if strings.TrimSpace(body.ID) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "id_required", "message": "缺少备份 ID"})
			return
		}
		h.startJob(w, "restore-stage", body.ID, "")
	case "health-check":
		h.startJob(w, "health-check", "", "")
	case "cancel-restore":
		if err := h.service.CancelRestore(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "cancel_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已取消待执行的恢复"})
	case "delete":
		if err := h.service.Delete(body.ID); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, dbbackup.ErrNotFound) {
				status = http.StatusNotFound
			}
			writeJSON(w, status, map[string]any{"ok": false, "error": "delete_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case "prune":
		removed, err := h.service.Prune(body.Keep)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "prune_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
	case "settings":
		ctx := r.Context()
		current, err := h.service.LoadSettings(ctx)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "settings_load_failed", "message": err.Error()})
			return
		}
		next := current
		if body.AutoEnabled != nil {
			next.AutoEnabled = *body.AutoEnabled
		}
		if body.IntervalMinutes > 0 {
			next.IntervalMinutes = body.IntervalMinutes
		}
		if body.MaxCount > 0 {
			next.MaxCount = body.MaxCount
		}
		if body.MinFreeGB > 0 {
			next.MinFreeGB = body.MinFreeGB
		}
		saved, err := h.service.SaveSettings(ctx, next)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "settings_save_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": saved})
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "unknown_action", "message": "不支持的备份操作: " + action})
	}
}

func (h *Handler) startJob(w http.ResponseWriter, kind, targetID, note string) {
	job, err := h.service.StartJob(kind, targetID, note)
	if err != nil {
		if errors.Is(err, dbbackup.ErrJobBusy) {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "backup_job_busy", "message": "已有备份/恢复任务正在运行，请等待完成"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "job_start_failed", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "job": job})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

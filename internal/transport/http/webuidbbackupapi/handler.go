// Package webuidbbackupapi 提供受管数据库备份的管理面接口（列表/创建/校验/删除/清理/设置/恢复暂存）。
package webuidbbackupapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/dbbackup"
)

// Path 是备份管理接口的基础路径（router 会自动派生 /v0/webui/backup-db 公开入口）。
const Path = "/v1/management/webui/backup-db"

// WatchPath 是备份与健康监控的 SSE 推送入口（router 自动派生 /v0/webui/backup-db/watch）。
const WatchPath = Path + "/watch"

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
		if action == "watch" || strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/watch") {
			h.serveWatch(w, r)
			return
		}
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
		ID                    string `json:"id"`
		Note                  string `json:"note"`
		Keep                  int    `json:"keep"`
		AutoEnabled           *bool  `json:"autoEnabled"`
		IntervalMinutes       int    `json:"intervalMinutes"`
		MaxCount              int    `json:"maxCount"`
		MinFreeGB             int    `json:"minFreeGB"`
		Enabled               *bool  `json:"enabled"`
		SampleIntervalSeconds int    `json:"sampleIntervalSeconds"`
		HealthIntervalMinutes int    `json:"healthIntervalMinutes"`
		WALWarnMB             int    `json:"walWarnMB"`
		LatencyWarnMS         int    `json:"latencyWarnMs"`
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
	case "probe":
		snap := h.service.RunMonitorProbe(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "monitor": snap})
	case "monitor-settings":
		ctx := r.Context()
		current, err := h.service.LoadMonitorSettings(ctx)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "monitor_settings_load_failed", "message": err.Error()})
			return
		}
		next := current
		if body.Enabled != nil {
			next.Enabled = *body.Enabled
		}
		if body.SampleIntervalSeconds > 0 {
			next.SampleIntervalSeconds = body.SampleIntervalSeconds
		}
		if body.HealthIntervalMinutes > 0 {
			next.HealthIntervalMinutes = body.HealthIntervalMinutes
		}
		if body.WALWarnMB > 0 {
			next.WALWarnMB = body.WALWarnMB
		}
		if body.LatencyWarnMS > 0 {
			next.LatencyWarnMS = body.LatencyWarnMS
		}
		saved, err := h.service.SaveMonitorSettings(ctx, next)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "monitor_settings_save_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "monitorSettings": saved})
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

// serveWatch 通过 SSE 推送备份与数据库健康监控快照：首帧全量，之后由服务端事件驱动，客户端无需轮询。
func (h *Handler) serveWatch(w http.ResponseWriter, r *http.Request) {
	flusher, _ := w.(http.Flusher)
	events, cancel := h.service.Subscribe()
	defer cancel()

	header := w.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if flusher != nil {
		flusher.Flush()
	}
	if err := h.writeOverviewEvent(w, r); err != nil {
		return
	}
	if flusher != nil {
		flusher.Flush()
	}

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case _, ok := <-events:
			if !ok {
				return
			}
			// 合并短时间内的连续变更，避免任务进度细粒度刷新放大写频率。
			drain := true
			for drain {
				select {
				case <-events:
				default:
					drain = false
				}
			}
			if err := h.writeOverviewEvent(w, r); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		case <-heartbeat.C:
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

func (h *Handler) writeOverviewEvent(w io.Writer, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ov, err := h.service.Overview(ctx)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"type": "overview", "overview": ov})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", payload)
	return err
}

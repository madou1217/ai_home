// Package webuitodolistapi exposes the shared TodoList HTTP & SSE contract used
// by both WebUI Markdown Editor (`markdown-editor -> todolist`) and `aih todo`.
package webuitodolistapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/todolist"
)

const (
	BasePath     = "/v1/management/webui/todolist"
	SyncPath     = BasePath + "/sync"
	TasksPath    = BasePath + "/tasks"
	TaskPrefix   = TasksPath + "/"
	GroupsPath   = BasePath + "/groups"
	GroupPrefix  = GroupsPath + "/"
	WatchPath    = BasePath + "/watch"
	maxBodyBytes = 2 * 1024 * 1024
)

var ErrInvalidDependencies = errors.New("待办清单接口依赖无效")

type Authorizer interface {
	Authorized(request *http.Request) bool
}

type Dependencies struct {
	Authorizer Authorizer
	Store      *todolist.Store
}

type Handler struct {
	authorizer Authorizer
	store      *todolist.Store
}

func NewHandler(deps Dependencies) (*Handler, error) {
	if deps.Authorizer == nil || deps.Store == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		authorizer: deps.Authorizer,
		store:      deps.Store,
	}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.authorizer == nil || !h.authorizer.Authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	path := strings.TrimRight(r.URL.Path, "/")
	switch {
	case path == BasePath:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		snap := h.store.Snapshot(r.URL.Query().Get("workspace"))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"version":         snap.Version,
			"updatedAtMs":     snap.UpdatedAtMs,
			"groups":          snap.Groups,
			"tasks":           snap.Tasks,
			"deletedGroupIds": snap.DeletedGroupIDs,
			"deletedTaskIds":  snap.DeletedTaskIDs,
		})

	case path == SyncPath:
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		var payload todolist.SyncPayload
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "同步数据格式无效"})
			return
		}
		snap, err := h.store.Merge(payload)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "sync_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"version":         snap.Version,
			"updatedAtMs":     snap.UpdatedAtMs,
			"groups":          snap.Groups,
			"tasks":           snap.Tasks,
			"deletedGroupIds": snap.DeletedGroupIDs,
			"deletedTaskIds":  snap.DeletedTaskIDs,
		})

	case path == TasksPath:
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		var body struct {
			Workspace string                  `json:"workspace"`
			GroupID   string                  `json:"groupId"`
			Title     string                  `json:"title"`
			Done      bool                    `json:"done"`
			Note      string                  `json:"note"`
			Priority  string                  `json:"priority"`
			Items     []todolist.NewTaskInput `json:"items"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "请求体无效"})
			return
		}
		inputs := body.Items
		if len(inputs) == 0 && strings.TrimSpace(body.Title) != "" {
			inputs = []todolist.NewTaskInput{{
				Workspace: body.Workspace,
				GroupID:   body.GroupID,
				Title:     body.Title,
				Done:      body.Done,
				Note:      body.Note,
				Priority:  body.Priority,
			}}
		} else {
			for i := range inputs {
				if inputs[i].Workspace == "" {
					inputs[i].Workspace = body.Workspace
				}
				if inputs[i].GroupID == "" {
					inputs[i].GroupID = body.GroupID
				}
			}
		}
		created, err := h.store.CreateTasks(inputs)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "create_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tasks": created})

	case strings.HasPrefix(path, TaskPrefix):
		id := strings.TrimSpace(strings.TrimPrefix(path, TaskPrefix))
		switch r.Method {
		case http.MethodPatch, http.MethodPut:
			var patch todolist.TaskPatch
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "更新参数无效"})
				return
			}
			task, err := h.store.UpdateTask(id, patch)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "update_failed", "message": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task": task})
		case http.MethodDelete:
			if err := h.store.DeleteTask(id); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "delete_failed", "message": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		default:
			w.Header().Set("Allow", "PATCH, DELETE")
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		}

	case path == GroupsPath:
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		var body struct {
			ID        string `json:"id"`
			Workspace string `json:"workspace"`
			Name      string `json:"name"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "请求体无效"})
			return
		}
		group, err := h.store.UpsertGroup(body.ID, body.Workspace, body.Name)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "group_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "group": group})

	case strings.HasPrefix(path, GroupPrefix):
		id := strings.TrimSpace(strings.TrimPrefix(path, GroupPrefix))
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", http.MethodDelete)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		if err := h.store.DeleteGroup(id); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "delete_failed", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})

	case path == WatchPath:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		h.watch(w, r)

	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "route_not_found"})
	}
}

func (h *Handler) watch(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "streaming_unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	events, cancel := h.store.Subscribe()
	defer cancel()

	_, _ = fmt.Fprintf(w, "data: {\"type\":\"connected\",\"atMs\":%d}\n\n", time.Now().UnixMilli())
	flusher.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			_, _ = fmt.Fprintf(w, ": heartbeat %d\n\n", time.Now().UnixMilli())
			flusher.Flush()
		case evt, open := <-events:
			if !open {
				return
			}
			encoded, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", encoded)
			flusher.Flush()
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

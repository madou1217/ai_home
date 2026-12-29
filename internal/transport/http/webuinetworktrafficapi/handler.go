// Package webuinetworktrafficapi exposes unified per-request network route and
// speed observability plus on-demand 5-mode egress verification.
package webuinetworktrafficapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/nettrace"
)

const (
	BasePath        = "/v1/management/webui/network/traffic"
	LivePath        = BasePath + "/live"
	WatchPath       = BasePath + "/watch"
	VerifyModesPath = BasePath + "/verify-modes"
)

var ErrInvalidDependencies = errors.New("网络流量观测接口依赖无效")

type Authorizer interface {
	Authorized(request *http.Request) bool
}

type Dependencies struct {
	Authorizer Authorizer
	Service    *nettrace.Service
	AIHomeDir  string
	Enricher   nettrace.EgressEnricher
}

type Handler struct {
	authorizer Authorizer
	service    *nettrace.Service
	aiHomeDir  string
	enricher   nettrace.EgressEnricher
}

func NewHandler(deps Dependencies) (*Handler, error) {
	if deps.Authorizer == nil || deps.Service == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		authorizer: deps.Authorizer,
		service:    deps.Service,
		aiHomeDir:  strings.TrimSpace(deps.AIHomeDir),
		enricher:   deps.Enricher,
	}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.authorizer == nil || !h.authorizer.Authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	path := strings.TrimRight(r.URL.Path, "/")
	switch path {
	case BasePath:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		h.query(w, r)
	case LivePath:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		snap := h.service.Live(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"generatedAtMs":   snap.GeneratedAtMS,
			"host":            snap.Host,
			"inFlight":        snap.InFlight,
			"poolConnections": snap.PoolConnections,
		})
	case WatchPath:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		h.watch(w, r)
	case VerifyModesPath:
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		result := nettrace.VerifyEgressModes(ctx, h.aiHomeDir, h.enricher)
		writeJSON(w, http.StatusOK, result)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "route_not_found"})
	}
}

func (h *Handler) query(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := nettrace.QueryFilter{
		Category:   q.Get("category"),
		Provider:   q.Get("provider"),
		AccountRef: q.Get("accountRef"),
		EgressMode: q.Get("egressMode"),
		Status:     q.Get("status"),
		Search:     q.Get("search"),
		Cursor:     q.Get("cursor"),
	}
	if v, err := strconv.ParseInt(q.Get("fromMs"), 10, 64); err == nil && v > 0 {
		filter.FromMS = v
	}
	if v, err := strconv.ParseInt(q.Get("toMs"), 10, 64); err == nil && v > 0 {
		filter.ToMS = v
	}
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		filter.Limit = v
	}
	result, err := h.service.Query(r.Context(), filter)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"items":      result.Items,
		"nextCursor": result.NextCursor,
		"summary":    result.Summary,
	})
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

	events, cancel := h.service.Subscribe()
	defer cancel()

	// Send initial ping so clients mark connected right away.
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

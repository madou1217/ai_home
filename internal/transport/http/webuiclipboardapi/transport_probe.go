package webuiclipboardapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

const probeTimeout = 24 * time.Second

func (h *Handler) InvalidateProbes() { h.probes.Clear() }
func (h *Handler) CloseProbes()      { h.probes.Close() }

type probeResult struct {
	target clipboardruntime.ProbeTarget
	paths  []clipboard.TransportStatus
}

func (h *Handler) startProbe(ctx context.Context, async bool) (probeResult, *asyncop.Job[probeResult], error) {
	target, err := h.ProbeTarget(ctx)
	if err != nil {
		return probeResult{}, nil, err
	}
	run := func(ctx context.Context) (probeResult, error) {
		paths, err := h.ProbeTransports(ctx, target)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return probeResult{target: target, paths: paths}, err
	}
	if async {
		job, err := h.probes.StartShared(probeTimeout, run)
		return probeResult{}, job, err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	result, err := run(ctx)
	return result, nil, err
}

// A manual probe exchanges peer capabilities, so only POST can start one.
// Legacy callers still wait for the final result. Never retain the transfer
// preview in a job; sample live telemetry only for an authenticated response.
func (h *Handler) handleTransportsProbe(w http.ResponseWriter, r *http.Request) {
	var observation probeResult
	var job *asyncop.Job[probeResult]
	var wait time.Duration
	var err error
	q := r.URL.Query()
	switch {
	case r.Method != http.MethodPost && r.Method != http.MethodGet:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的请求方法")
		return
	case r.Method == http.MethodPost && q.Has("operationId"):
		writeError(w, http.StatusBadRequest, "invalid_operation", "请使用 GET 查询探测进度")
		return
	case h.ProbeTransports == nil || h.ProbeTarget == nil:
		writeError(w, http.StatusServiceUnavailable, "clipboard_probe_unavailable", "路径探测服务未就绪")
		return
	case r.Method == http.MethodPost:
		observation, job, err = h.startProbe(r.Context(), q.Get("async") == "1")
		wait = 110 * time.Millisecond
	default:
		job = h.probes.Lookup(q.Get("operationId"))
		if job == nil {
			err = asyncop.ErrExpired
		}
	}
	if err == nil && job != nil {
		var pending bool
		observation, pending, err = h.probes.Wait(r.Context(), job, wait)
		if pending {
			writeJSON(w, http.StatusAccepted, map[string]any{"pending": true, "kind": "clipboard_probe", "operationId": job.ID(), "retryAfterMs": 35})
			return
		}
	}
	// A CLI settings change can precede the periodic watcher. Never serve a
	// completed observation for a different device during that interval.
	if err == nil {
		var current clipboardruntime.ProbeTarget
		current, err = h.ProbeTarget(r.Context())
		if err == nil && !current.SameRevision(observation.target) {
			err = clipboardruntime.ErrProbeChanged
		}
	}
	switch {
	case errors.Is(err, asyncop.ErrBusy):
		writeError(w, http.StatusTooManyRequests, "clipboard_probe_busy", "路径探测繁忙，请稍后重试")
	case errors.Is(err, asyncop.ErrExpired), errors.Is(err, clipboardruntime.ErrProbeChanged):
		writeError(w, http.StatusConflict, "clipboard_probe_expired", "探测已失效或配置发生变化，请重新探测")
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "clipboard_probe_incomplete", "业务路径验证未在期限内完成，请稍后重试")
	case err != nil || len(observation.paths) == 0:
		writeError(w, http.StatusServiceUnavailable, "clipboard_probe_failed", "无法完成路径验证，请稍后重试")
	default:
		result := map[string]any{"ok": true, "transports": observation.paths, "transfer": h.Meter.Snapshot(time.Now())}
		if r.Method == http.MethodGet {
			result["operationId"] = q.Get("operationId")
		}
		writeJSON(w, http.StatusOK, result)
	}
}

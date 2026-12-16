package aihserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	rd "github.com/madou1217/ai_home/internal/runtime/remotedesktop"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

// Store only the identity of the established session and its server-info probe.
// Never keep route credentials, remote error strings, or a stale connected snapshot.
type desktopConnectResult struct {
	sessionID string
	healthy   bool
	hostname  string
}

type desktopConnectJobs = asyncop.Group[desktopConnectResult]

func (r *remoteDesktopRuntime) handleConnect(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil || len(q) > 1 || len(q["operationId"]) > 1 || len(q["async"]) > 1 {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_operation"})
		return
	}
	switch req.Method {
	case http.MethodGet:
		if q.Get("operationId") == "" {
			writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少连接回执编号"})
			return
		}
		r.replyConnect(w, req, r.connects.Lookup(q.Get("operationId")))
		return
	case http.MethodPost:
		if len(q) != 0 && q.Get("async") != "1" && q.Get("async") != "0" {
			writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": "请使用 GET 查询连接回执"})
			return
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	revision, run := r.bridge.PrepareConnect()
	var target struct {
		desktopTarget
		ExpectedRevision string `json:"expectedRevision"`
	}
	if err := decodeRDJSON(req, &target); err != nil || target.empty() || target.HostID != "" && target.ProfileID != "" {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "target_server_required", "message": "请选择安装了 Apollo 或 Sunshine 的远端主机"}})
		return
	}
	if req.Context().Err() != nil {
		return
	}
	if target.ExpectedRevision != "" && target.ExpectedRevision != revision {
		r.writeConnectResult(w, "", desktopConnectResult{}, rd.ErrConnectCanceled)
		return
	}
	connect := r.connectRequest(target.desktopTarget, target.HostID)
	if q.Get("async") != "1" {
		// Existing clients expect a terminal response, not a receipt.
		bridge, err := run(context.WithoutCancel(req.Context()), connect)
		result := desktopConnectResult{}
		if err == nil {
			result = probeConnectedDesktop(req.Context(), bridge)
		}
		r.writeConnectResult(w, "", result, err)
		return
	}
	job, err := r.connects.Start(time.Minute, 1, func(ctx context.Context) (desktopConnectResult, error) {
		bridge, err := run(ctx, connect)
		if err != nil {
			if errors.Is(err, rd.ErrConnectCanceled) {
				return desktopConnectResult{}, rd.ErrConnectCanceled
			}
			return desktopConnectResult{}, errDesktopConnectFailed
		}
		return probeConnectedDesktop(ctx, bridge), nil
	})
	if err != nil {
		writeRDJSON(w, http.StatusConflict, map[string]any{"error": "暂时不能新建连接，请刷新桌面状态核对"})
		return
	}
	r.replyConnect(w, req, job)
}

var errDesktopConnectFailed = errors.New("远程桌面连接失败，请检查目标主机和网络")

func probeConnectedDesktop(ctx context.Context, bridge rd.BridgeStatus) desktopConnectResult {
	si, healthy := rd.ProbeServerInfo(ctx, "http://127.0.0.1:47989/serverinfo")
	return desktopConnectResult{sessionID: bridge.SessionID, healthy: healthy, hostname: si.Hostname}
}

func (r *remoteDesktopRuntime) replyConnect(w http.ResponseWriter, req *http.Request, job *asyncop.Job[desktopConnectResult]) {
	result, pending, err := r.connects.Wait(req.Context(), job, 80*time.Millisecond)
	if pending {
		writeRDJSON(w, http.StatusAccepted, map[string]any{"kind": "remote_desktop_connect", "pending": true, "operationId": job.ID(), "retryAfterMs": 80})
		return
	}
	if errors.Is(err, asyncop.ErrExpired) {
		writeRDJSON(w, http.StatusGone, map[string]any{"error": "连接回执已失效，请刷新桌面状态核对"})
		return
	}
	id := job.ID()
	if req.Method == http.MethodPost {
		r.connects.Forget(job)
		id = ""
	}
	r.writeConnectResult(w, id, result, err)
}

func (r *remoteDesktopRuntime) writeConnectResult(w http.ResponseWriter, id string, result desktopConnectResult, err error) {
	// A disconnect or replacement may have won during the server-info probe,
	// even for a legacy synchronous client.
	bridge := r.bridge.LiveStatus()
	if err == nil && (result.sessionID == "" || bridge.SessionID != result.sessionID || bridge.State != "connected") {
		err = rd.ErrConnectCanceled
	}
	body := map[string]any{"ok": true, "bridge": bridge}
	if id != "" {
		body["operationId"] = id
	}
	switch {
	case errors.Is(err, rd.ErrConnectCanceled):
		body["canceled"] = true
	case err != nil:
		body["ok"] = false
		body["error"] = map[string]any{"code": "remote_desktop_connect_failed", "message": err.Error()}
		writeRDJSON(w, http.StatusBadGateway, body)
		return
	default:
		body["bridgeHealthy"] = result.healthy
		body["bridgeHostName"] = result.hostname
	}
	writeRDJSON(w, http.StatusOK, body)
}

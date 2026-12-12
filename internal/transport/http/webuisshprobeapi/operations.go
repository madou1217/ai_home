package webuisshprobeapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/sshremote"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

// Operations belongs to one server. The input (including any inline key)
// lives only on the running call, never in the pollable result.
type Operations struct {
	jobs asyncop.Group[probeReply]
}

func (o *Operations) Invalidate() { o.jobs.Clear() }
func (o *Operations) Close() error {
	o.jobs.Close()
	return nil
}

type probeInput struct {
	savedID string
	inline  connection
	timeout time.Duration
}

type probeReply struct {
	revision              *[32]byte
	status                int
	code, reason, message string
	result                sshremote.ProbeResult
}

func (reply probeReply) write(w http.ResponseWriter, id string) {
	if reply.code != "" {
		if reply.reason != "" {
			writeJSON(w, reply.status, map[string]any{"ok": false, "error": reply.code, "reason": reply.reason, "message": reply.message})
		} else {
			writeError(w, reply.status, reply.code, reply.message)
		}
		return
	}
	body := map[string]any{"ok": true, "result": reply.result}
	if id != "" {
		body["operationId"] = id
	}
	writeJSON(w, http.StatusOK, body)
}

func (handler *Handler) runProbe(ctx context.Context, input probeInput) probeReply {
	target := input.inline
	var byID map[string]map[string]any
	var revision *[32]byte
	usesSaved := input.savedID != "" || target.EgressConnectionID != ""
	if usesSaved {
		raw, found, err := handler.connections.ReadConnections(ctx)
		if err != nil {
			return probeReply{status: http.StatusInternalServerError, code: "ssh_connections_read_failed"}
		}
		sum := sha256.Sum256([]byte(raw))
		revision = &sum
		byID, err = parseConnectionsMap(raw, found)
		if err != nil {
			return probeReply{status: http.StatusInternalServerError, code: "ssh_connections_invalid", message: "ssh_connections 不是合法 JSON"}
		}
		if input.savedID != "" {
			obj, ok := byID[input.savedID]
			if !ok {
				return probeReply{status: http.StatusNotFound, code: "not_found", message: "Connection not found."}
			}
			target = connectionFromObject(obj)
		}
	}
	if target.Host == "" {
		return probeReply{status: http.StatusBadRequest, code: "missing_host", message: "Host is required."}
	}
	config, ok := buildSSHConfig(target, byID, handler.hostHomeDir)
	if !ok {
		return probeReply{status: http.StatusConflict, code: "egress_connection_invalid", message: "该连接依赖的出口/跳板连接不存在或形成环。"}
	}
	if reason, message := validateKeyFileConfig(config, handler.hostHomeDir); reason != "" {
		return probeReply{status: http.StatusBadRequest, code: "invalid_identity_file", reason: reason, message: message}
	}
	if ctx.Err() != nil {
		return expiredProbe()
	}
	result, err := handler.prober.Probe(ctx, config, input.timeout)
	if err != nil {
		return probeReply{status: http.StatusInternalServerError, code: "probe_failed", message: "SSH 探测失败"}
	}
	return probeReply{result: result, revision: revision}
}

// A CLI edit can bypass the WebUI invalidation hook, including after a job
// has finished. Recheck the saved chain at delivery, not on pending polls.
func (handler *Handler) deliver(ctx context.Context, w http.ResponseWriter, reply probeReply, id string) {
	if reply.revision != nil {
		checkCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		raw, found, err := handler.connections.ReadConnections(checkCtx)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "ssh_connections_read_failed", "暂时无法核对 SSH 连接配置")
			return
		}
		if !found || sha256.Sum256([]byte(raw)) != *reply.revision {
			expiredProbe().write(w, "")
			return
		}
	}
	reply.write(w, id)
}

func expiredProbe() probeReply {
	return probeReply{status: http.StatusConflict, code: "ssh_probe_expired", message: "SSH 探测已失效或配置已变更，请重新探测"}
}

func (handler *Handler) submit(w http.ResponseWriter, r *http.Request, input probeInput) {
	// The transport owns the actual timeout and returns a timedOut diagnostic;
	// leave headroom for loading the saved jump chain and reporting that result.
	job, err := handler.operations.jobs.Start(input.timeout+5*time.Second, 8, func(ctx context.Context) (probeReply, error) {
		return handler.runProbe(ctx, input), nil
	})
	if errors.Is(err, asyncop.ErrBusy) {
		writeError(w, http.StatusTooManyRequests, "ssh_probe_busy", "SSH 探测繁忙，请稍后重试")
		return
	}
	if err != nil {
		expiredProbe().write(w, "")
		return
	}
	handler.poll(w, r, job, 110*time.Millisecond)
}

func (handler *Handler) poll(w http.ResponseWriter, r *http.Request, job *asyncop.Job[probeReply], wait time.Duration) {
	reply, pending, err := handler.operations.jobs.Wait(r.Context(), job, wait)
	switch {
	case errors.Is(err, asyncop.ErrExpired):
		expiredProbe().write(w, "")
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, "probe_failed", "SSH 探测未完成")
	case pending:
		writeJSON(w, http.StatusAccepted, map[string]any{"pending": true, "kind": "ssh_probe", "operationId": job.ID(), "retryAfterMs": 35})
	default:
		handler.deliver(r.Context(), w, reply, job.ID())
	}
}

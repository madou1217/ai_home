package webuisshapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

// TerminalOperations belongs to one host. Only the running launch holds the
// SSH config. Receipts contain no credentials, command, request or PTY output.
type TerminalOperations struct {
	jobs asyncop.Group[shellReply]
}

func (ops *TerminalOperations) Close() error {
	ops.jobs.Close()
	return nil
}

type shellReply struct {
	TerminalLaunchResult
	Label, RemoteRoot, Host string
	failure                 *TerminalLaunchError
	binding                 string
}

func (reply shellReply) write(w http.ResponseWriter, id string) {
	if failure := reply.failure; failure != nil {
		code := failure.Code
		if code == "" {
			code = "remote_terminal_open_failed"
		}
		writeError(w, http.StatusServiceUnavailable, code, failure.Message)
		return
	}
	body := map[string]any{
		"ok": true, "sessionKey": reply.SessionKey, "termId": reply.TermID,
		"reused": reply.Reused, "durable": reply.Durable,
		"label": reply.Label, "remoteRoot": reply.RemoteRoot, "host": reply.Host,
	}
	if id != "" {
		body["operationId"] = id
	}
	writeJSON(w, http.StatusOK, body)
}

// Polling never starts an SSH session. Recheck the target only on delivery.
func (h *WorkspaceTerminalHandler) handleShellReceipt(w http.ResponseWriter, r *http.Request, workspaceID string) bool {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err == nil && r.Method == http.MethodPost && !q.Has("operationId") && len(q["async"]) <= 1 &&
		(!q.Has("async") || q.Get("async") == "0" || q.Get("async") == "1") {
		return false
	}
	if err != nil || r.Method != http.MethodGet || len(q) != 1 || len(q["operationId"]) != 1 || q.Get("operationId") == "" {
		writeError(w, http.StatusBadRequest, "invalid_operation", "远程终端操作参数无效")
		return true
	}
	job := h.operations.jobs.LookupScoped(workspaceID, q.Get("operationId"))
	h.waitShell(w, r, job, workspaceID, false)
	return true
}

func (h *WorkspaceTerminalHandler) startShell(w http.ResponseWriter, r *http.Request, workspaceID string, launch TerminalLaunchRequest, view shellReply) {
	run := func(ctx context.Context) (shellReply, error) {
		view.binding = launch.Remote.Binding
		view.TerminalLaunchResult, view.failure = h.launcher.LaunchTerminal(ctx, launch)
		if view.SessionKey == "" {
			view.SessionKey = launch.SessionKey
		}
		return view, nil
	}
	if h.operations == nil || r.URL.Query().Get("async") != "1" {
		reply, _ := run(r.Context())
		reply.write(w, "")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	job, err := h.operations.jobs.StartScoped(workspaceID, time.Minute, 4, run)
	if errors.Is(err, asyncop.ErrBusy) {
		writeError(w, http.StatusTooManyRequests, "ssh_terminal_busy", "终端正在连接，请稍后查看状态")
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "ssh_terminal_unavailable", "终端服务不可用")
		return
	}
	h.waitShell(w, r, job, workspaceID, true)
}

func (h *WorkspaceTerminalHandler) waitShell(w http.ResponseWriter, r *http.Request, job *asyncop.Job[shellReply], workspaceID string, initial bool) {
	jobs := &h.operations.jobs
	reply, pending, err := jobs.Wait(r.Context(), job, 80*time.Millisecond)
	switch {
	case errors.Is(err, asyncop.ErrExpired):
		writeError(w, http.StatusGone, "ssh_terminal_expired", "回执已失效，请刷新终端状态")
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, "ssh_terminal_incomplete", "无法确认终端启动结果，请刷新状态")
	case pending:
		writeJSON(w, http.StatusAccepted, map[string]any{"pending": true, "kind": "ssh_terminal", "operationId": job.ID(), "retryAfterMs": 80})
	default:
		id := job.ID()
		if initial {
			jobs.Forget(job)
			id = ""
		}
		if reply.failure == nil && !h.matchesTarget(r.Context(), workspaceID, reply.binding) {
			writeError(w, http.StatusConflict, "ssh_target_changed", "工作区目标已变更，请刷新后核实原终端")
			return
		}
		reply.write(w, id)
	}
}

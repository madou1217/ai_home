// Package workspaceop bounds the HTTP wait for authenticated workspace I/O.
// Only typed inputs enter a job; the HTTP request and its credentials never do.
package workspaceop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

type Operations struct {
	reads    asyncop.Group[Result]
	restores asyncop.Group[Result]
}

// Result holds one bounded workspace response, not a reusable file cache.
type Result struct {
	Data      map[string]any
	MediaType string
	Media     []byte
}

type Load func(context.Context) (Result, error)
type WriteError func(http.ResponseWriter, error)

func (ops *Operations) Close() error {
	ops.reads.Close()
	ops.restores.Close()
	return nil
}

func (ops *Operations) Read(w http.ResponseWriter, r *http.Request, load Load, fail WriteError) {
	ops.serve(w, r, false, "", load, fail)
}

// Restore accepts exactly one POST. GET can only observe a previous receipt.
func (ops *Operations) Restore(w http.ResponseWriter, r *http.Request, commit string, load Load, fail WriteError) {
	ops.serve(w, r, true, commit, load, fail)
}

func (ops *Operations) serve(w http.ResponseWriter, r *http.Request, restore bool, commit string, load Load, fail WriteError) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	id, deferred := q.Get("operationId"), q.Get("async") == "1"
	if err != nil || len(q["async"]) > 1 || (q.Has("async") && !deferred && q.Get("async") != "0") ||
		len(q["operationId"]) > 1 || (q.Has("operationId") && (id == "" || q.Has("async"))) ||
		(restore && id == "" && r.Method != http.MethodPost) || ((!restore || id != "") && r.Method != http.MethodGet) {
		problem(w, 400, "invalid_operation", "工作区操作参数无效")
		return
	}
	if restore {
		// The POST body is authoritative. Bind even a body-only submission
		// to that commit, and require it again on every receipt GET.
		if commit == "" || len(q["commit"]) > 1 || (q.Has("commit") && q.Get("commit") != commit) {
			problem(w, http.StatusBadRequest, "invalid_checkpoint", "检查点标识缺失或不一致")
			return
		}
		q.Set("commit", commit)
	}
	if r.Context().Err() != nil {
		return
	}
	// The receipt is valid only for the same route and complete selection
	// (project, relative path, flags or session/commit), never just an ID.
	q.Del("async")
	q.Del("operationId")
	binding := sha256.Sum256([]byte(r.URL.EscapedPath() + "?" + q.Encode()))
	scope := hex.EncodeToString(binding[:])
	jobs, limit := &ops.reads, 8
	if restore {
		jobs, limit = &ops.restores, 1
	}
	var result Result
	var job *asyncop.Job[Result]
	// Only the asynchronous worker waits for a cold SSH handshake. The
	// initial HTTP response still waits at most 60 ms for a fast result.
	const timeout = webuiremoteworkspace.OperationTimeout
	switch {
	case id != "":
		job = jobs.LookupScoped(scope, id)
	case deferred && restore:
		job, err = jobs.StartScoped(scope, timeout, limit, load)
	case deferred:
		job, err = jobs.StartRead(scope, timeout, limit, load)
	default:
		// Legacy callers cannot understand a 202. Keep their cancellation.
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if restore {
			result, err = jobs.RunScoped(ctx, scope, limit, load)
		} else {
			result, err = load(ctx)
		}
	}
	if err == nil && (id != "" || deferred) {
		var pending bool
		var wait time.Duration
		if deferred {
			wait = 60 * time.Millisecond
		} else if !restore {
			// A fast SSH reply often arrives just after the first receipt GET
			// (60 ms + 150 ms). Wake on completion instead of another backoff.
			wait = 120 * time.Millisecond
		}
		result, pending, err = jobs.Wait(r.Context(), job, wait)
		if id != "" && r.Context().Err() != nil {
			return // do not consume a read receipt on a canceled poll
		}
		if pending {
			reply(w, http.StatusAccepted, map[string]any{"pending": true, "kind": "workspace", "operationId": job.ID(), "retryAfterMs": 150})
			return
		}
		// Inline results have no published receipt. A successful read with
		// a published ID is released below, only after the HTTP write.
		if deferred || (!restore && err != nil) {
			jobs.Forget(job)
		}
	}
	var delivered bool
	switch {
	case errors.Is(err, asyncop.ErrExpired):
		problem(w, 410, "operation_expired", "工作区回执已失效，请刷新状态核实")
	case errors.Is(err, asyncop.ErrBusy):
		problem(w, 429, "workspace_busy", "工作区繁忙，请稍后再试")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), errors.Is(err, asyncop.ErrFailed):
		problem(w, 504, "workspace_operation_incomplete", "无法确认工作区操作结果，请刷新状态核实")
	case err != nil:
		fail(w, err)
	case result.MediaType != "":
		w.Header().Set("Content-Type", result.MediaType)
		w.Header().Set("Content-Length", strconv.Itoa(len(result.Media)))
		if id != "" {
			w.Header().Set("X-Aih-Operation-Id", id)
		}
		n, writeErr := w.Write(result.Media)
		delivered = writeErr == nil && n == len(result.Media)
	default:
		body := maps.Clone(result.Data)
		if id != "" {
			body["operationId"] = id
		}
		delivered = reply(w, http.StatusOK, body) == nil
	}
	// A published restore remains queryable until expiry even on success.
	if delivered && id != "" && !restore && r.Context().Err() == nil {
		jobs.Forget(job)
	}
}

func problem(w http.ResponseWriter, status int, code, message string) {
	reply(w, status, map[string]any{"ok": false, "error": code, "message": message})
}

func reply(w http.ResponseWriter, status int, body map[string]any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(body)
}

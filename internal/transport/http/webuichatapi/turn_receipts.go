package webuichatapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/madou1217/ai_home/application/clientkeystats"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

// These receipts cover dispatch, not inference. The normal actor still owns
// command idempotency, validation, checkpoints, and all subsequent SSE events.
type turnReceipt struct {
	sessionID, commandID string
	result               map[string]any
	failure              *chatruntime.CanonicalDiagnostic
}

type turnReceipts = asyncop.Group[turnReceipt]

func (handler *Handler) Close() error {
	if rt, _ := handler.currentRuntime(); rt != nil {
		rt.StopTurnStarts()
	}
	handler.turnReceipts.Close()
	return nil
}

// Management routing selects the actual device before this handler. A host
// has its own handler and runtime, never a client-selected namespace. The
// remote-session header is usage attribution, not a trusted device identity.
// Caller holds runtimeMu for the lookup/admission, never while waiting.
func (handler *Handler) receiptScope(rt *chatruntime.Service, sessionID string) string {
	if rt != handler.runtime {
		return ""
	}
	return strconv.FormatUint(handler.runtimeGeneration, 10) + ":" + sessionID
}

func (handler *Handler) handleSessionCommands(w http.ResponseWriter, r *http.Request, rt *chatruntime.Service, cli *chatruntime.CLIInteractionCoordinator, sessionID string) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["async"]) > 1 || (q.Has("async") && q.Get("async") != "0" && q.Get("async") != "1") ||
		(q.Has("operationId") && (r.Method != http.MethodGet || len(q) != 1 || len(q["operationId"]) != 1 || q.Get("operationId") == "")) {
		writeRuntimeError(w, chatruntime.ErrInvalid("invalid_operation"))
		return
	}
	if r.Method == http.MethodGet && q.Has("operationId") {
		handler.runtimeMu.RLock()
		job := handler.turnReceipts.LookupScoped(handler.receiptScope(rt, sessionID), q.Get("operationId"))
		handler.runtimeMu.RUnlock()
		handler.replyTurn(w, r, job, false)
		return
	}
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	var input map[string]any
	if routeErr := decodeJSONObject(r, handler.maxBodyBytes, &input); routeErr != nil {
		writeRouteError(w, routeErr)
		return
	}
	if q.Get("async") != "1" {
		// Existing clients require a completed dispatch in the 202 response.
		result, err := dispatchSessionCommand(r.Context(), rt, cli, sessionID, input)
		if err != nil {
			writeRuntimeError(w, err)
			return
		}
		writeJSONResponse(w, http.StatusAccepted, mergeOKMap(nil, result))
		return
	}
	if id, ok := input["sessionId"]; ok && id != sessionID {
		writeRuntimeError(w, chatruntime.NewError("chat_actor_session_mismatch", http.StatusConflict, nil))
		return
	}
	input["sessionId"] = sessionID
	cmd, err := chatruntime.NormalizeCommandInput(input)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	if cmd.Type != "turn.submit" && cmd.Type != "turn.retry" {
		writeRuntimeError(w, chatruntime.ErrInvalid("unsupported_async_command"))
		return
	}
	if r.Context().Err() != nil {
		return
	}
	// Hold at most one dispatch per session. No request, headers, credentials,
	// raw provider error or command body is retained in a completed receipt.
	dispatch := map[string]any{
		"sessionId": sessionID, "commandId": cmd.CommandID, "type": cmd.Type, "payload": cmd.Payload,
	}
	if expected, ok := input["expectedExecutionAccountRef"]; ok {
		dispatch["expectedExecutionAccountRef"] = expected
	}
	remote := clientkeystats.RemoteSessionFromContext(r.Context())
	handler.runtimeMu.RLock()
	job, err := handler.turnReceipts.StartScoped(handler.receiptScope(rt, sessionID), 2*time.Minute, 8, func(ctx context.Context) (turnReceipt, error) {
		// A turn is not an answer to a CLI interaction, even if it contains
		// an interactionId in an extension field.
		result, err := rt.DispatchCommand(clientkeystats.WithRemoteSession(ctx, remote), sessionID, dispatch)
		if err != nil {
			diag := chatruntime.SanitizeCanonicalDiagnostic(err, chatruntime.DiagnosticOptions{
				FallbackCode: "chat_runtime_failed", IncludeDetails: true, IncludeStatusCode: true,
			})
			return turnReceipt{sessionID: sessionID, commandID: cmd.CommandID, failure: &diag}, nil
		}
		return turnReceipt{result: result}, nil
	})
	handler.runtimeMu.RUnlock()
	if err != nil {
		writeRuntimeError(w, chatruntime.NewErrorWithMessage("chat_dispatch_busy", http.StatusTooManyRequests, "消息正在提交或服务繁忙，请核对会话状态。", nil))
		return
	}
	handler.replyTurn(w, r, job, true)
}

func dispatchSessionCommand(ctx context.Context, rt *chatruntime.Service, cli *chatruntime.CLIInteractionCoordinator, sessionID string, command map[string]any) (map[string]any, error) {
	if cli != nil {
		if result, handled, err := cli.Dispatch(ctx, sessionID, command); handled || err != nil {
			return result, err
		}
	}
	return rt.DispatchCommand(ctx, sessionID, command)
}

func (handler *Handler) replyTurn(w http.ResponseWriter, r *http.Request, job *asyncop.Job[turnReceipt], initial bool) {
	result, pending, err := handler.turnReceipts.Wait(r.Context(), job, 60*time.Millisecond)
	if pending {
		writeJSONResponse(w, http.StatusAccepted, map[string]any{
			"kind": "chat_turn", "operationId": job.ID(), "pending": true, "retryAfterMs": 60,
		})
		return
	}
	var receiptID string
	if initial {
		handler.turnReceipts.Forget(job)
	} else if job != nil {
		receiptID = job.ID()
	}
	switch {
	case errors.Is(err, asyncop.ErrExpired):
		writeRuntimeError(w, chatruntime.NewErrorWithMessage("chat_receipt_expired", http.StatusGone, "提交回执已失效，请刷新会话核对，勿重复发送。", nil))
	case err != nil:
		writeRuntimeError(w, chatruntime.NewErrorWithMessage("chat_dispatch_unconfirmed", http.StatusGatewayTimeout, "无法确认消息是否已提交，请刷新会话核对，勿重复发送。", nil))
	case result.failure != nil:
		writeRuntimeDiagnostic(w, *result.failure, receiptID, result.sessionID, result.commandID)
	default:
		body := mergeOKMap(nil, result.result)
		if receiptID != "" {
			body["operationId"] = receiptID
		}
		writeJSONResponse(w, http.StatusOK, body)
	}
}

// HasActiveWork also covers the gap between an HTTP 202 and durable dispatch.
func (handler *Handler) HasActiveWork(ctx context.Context) (bool, error) {
	handler.runtimeMu.RLock()
	defer handler.runtimeMu.RUnlock()
	if handler.runtime == nil {
		return false, errors.New("chat runtime unavailable")
	}
	if handler.turnReceipts.Running() {
		return true, nil
	}
	return handler.runtime.HasActiveWork(ctx)
}

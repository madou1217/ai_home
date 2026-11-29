// Package collaborationcodex adapts an operator-owned Codex App Server thread
// using AIH's existing RPC transport. It does not control Canonical sessions.
package collaborationcodex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/collaboration"
)

var accountPattern = regexp.MustCompile(`^[1-9][0-9]{0,8}$`)
var modelPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,127}$`)

type Endpoint struct {
	executable, account, model, directory string
	client                                *chatruntime.CodexAppServerClient
	handle                                *chatruntime.CodexTurnHandle
	thread                                string
	events                                chan chatruntime.CodexJSONRPCMessage
	dead                                  chan struct{}
	failOnce                              sync.Once
}

func New(executable, account, model, directory string) (*Endpoint, error) {
	if !accountPattern.MatchString(account) || !modelPattern.MatchString(model) || model == "auto" {
		return nil, errors.New("Codex bridge requires numeric Claude relay account and explicit model")
	}
	dir, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	if info, e := os.Stat(dir); e != nil || !info.IsDir() {
		return nil, errors.New("invalid Codex working directory")
	}
	exe, err := filepath.Abs(executable)
	if err != nil {
		return nil, err
	}
	return &Endpoint{executable: exe, account: account, model: model, directory: dir, events: make(chan chatruntime.CodexJSONRPCMessage, 32), dead: make(chan struct{})}, nil
}
func (e *Endpoint) fail() { e.failOnce.Do(func() { close(e.dead) }) }
func (e *Endpoint) enqueue(m chatruntime.CodexJSONRPCMessage) {
	select {
	case <-e.dead:
		return
	case e.events <- m:
	default:
		e.fail()
	}
}
func stringValue(v any) string      { s, _ := v.(string); return s }
func mapValue(v any) map[string]any { m, _ := v.(map[string]any); return m }

func (e *Endpoint) Open(ctx context.Context, profile string) (string, error) {
	env := []string{}
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "CODEX_HOME=") && !strings.HasPrefix(item, "CODEX_SQLITE_HOME=") {
			env = append(env, item)
		}
	}
	env = append(env, "CODEX_HOME="+profile, "CODEX_SQLITE_HOME="+profile)
	// Only a dedicated new thread, with built-in execution tools disabled.
	e.client = chatruntime.NewCodexAppServerClient(chatruntime.CodexAppServerClientOptions{
		Command: e.executable, Args: []string{"codex", "relay", "claude", e.account, "app-server", "--listen", "stdio://", "-c", "model=" + e.model, "-c", "model_reasoning_effort=\"none\"", "-c", "web_search=\"disabled\"", "-c", "features.shell_tool=false", "-c", "features.unified_exec=false"}, Env: env, RequestTimeout: 30 * time.Second,
	})
	params := map[string]any{"cwd": e.directory, "model": e.model, "approvalPolicy": "never", "sandbox": "read-only", "ephemeral": true, "developerInstructions": "Use only the provided collaboration reply tool. Do not execute shell, files, or other tools.", "dynamicTools": collaboration.ManagedToolDefinitions(), "config": map[string]any{"features.shell_tool": false, "features.unified_exec": false, "features.skills": false, "project_doc_max_bytes": 0, "web_search": "disabled", "mcp_servers": map[string]any{}}}
	response, err := e.client.Request(ctx, "thread/start", params)
	if err != nil {
		return "", err
	}
	e.thread = stringValue(mapValue(response["thread"])["id"])
	if e.thread == "" || stringValue(response["model"]) != e.model {
		return "", errors.New("Codex thread or model identity mismatch")
	}
	e.handle, err = e.client.BindTurnScoped(ctx, e.thread, chatruntime.CodexTurnBinding{
		OnNotification: func(m chatruntime.CodexJSONRPCMessage) {
			if m.Method == "thread/closed" {
				e.fail()
				return
			}
			if m.Method == "turn/completed" {
				e.enqueue(m)
			}
		},
		OnServerRequest:  e.enqueue,
		OnDisconnected:   func(error) { e.fail() },
		OnReconnectStart: func(context.Context) error { e.fail(); return errors.New("managed collaboration does not auto-resume") },
	})
	if err != nil {
		return "", err
	}
	return e.thread, nil
}

func (e *Endpoint) RunTurn(ctx context.Context, content string, call collaboration.ManagedToolCall) error {
	select {
	case <-e.dead:
		return errors.New("Codex connection lost")
	default:
	}
	result, err := e.handle.Request(ctx, "turn/start", map[string]any{"threadId": e.thread, "model": e.model, "input": []map[string]any{{"type": "text", "text": content, "text_elements": []any{}}}})
	if err != nil {
		return err
	}
	turn := stringValue(mapValue(result["turn"])["id"])
	if turn == "" {
		return errors.New("Codex turn identity missing")
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-e.dead:
			return errors.New("Codex connection lost or event overflow")
		case m := <-e.events:
			if m.ID != nil {
				if m.Method != "item/tool/call" || stringValue(m.Params["threadId"]) != e.thread || stringValue(m.Params["turnId"]) != turn || stringValue(m.Params["tool"]) != "collab_reply_ack" {
					_ = e.reject(m)
					return errors.New("unexpected Codex server request")
				}
				args, err := json.Marshal(m.Params["arguments"])
				if err != nil {
					return err
				}
				value, err := call(ctx, "collab_reply_ack", args)
				if err != nil {
					_ = e.respond(m, map[string]any{"success": false, "contentItems": []map[string]any{{"type": "inputText", "text": "collaboration tool rejected"}}})
					return err
				}
				raw, err := json.Marshal(value)
				if err != nil {
					return err
				}
				if err = e.respond(m, map[string]any{"success": true, "contentItems": []map[string]any{{"type": "inputText", "text": string(raw)}}}); err != nil {
					return err
				}
				continue
			}
			if m.Method == "thread/closed" {
				return errors.New("Codex native thread closed")
			}
			if m.Method == "turn/completed" {
				native := mapValue(m.Params["turn"])
				if stringValue(m.Params["threadId"]) != e.thread || stringValue(native["id"]) != turn {
					return errors.New("Codex terminal identity mismatch")
				}
				if stringValue(native["status"]) != "completed" {
					return errors.New("Codex native turn did not complete")
				}
				return nil
			}
		}
	}
}
func (e *Endpoint) reject(m chatruntime.CodexJSONRPCMessage) error {
	ctx, stop := context.WithTimeout(m.Context, 5*time.Second)
	defer stop()
	return e.client.RespondError(ctx, m.ID, -32601, "request not authorized")
}
func (e *Endpoint) respond(m chatruntime.CodexJSONRPCMessage, result map[string]any) error {
	ctx, stop := context.WithTimeout(m.Context, 5*time.Second)
	defer stop()
	return e.client.Respond(ctx, m.ID, result)
}

func (e *Endpoint) Done() <-chan struct{} { return e.dead }

func (e *Endpoint) Close() error {
	e.fail()
	if e.handle != nil {
		e.handle.Unbind()
	}
	if e.client != nil {
		return e.client.Close()
	}
	return nil
}

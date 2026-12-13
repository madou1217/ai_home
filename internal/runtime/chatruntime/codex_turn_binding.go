package chatruntime

import (
	"context"
	"net/http"
	"os/exec"
	"strings"
)

type codexScopedTurnClient interface {
	BindTurnScoped(context.Context, string, CodexTurnBinding) (*CodexTurnHandle, error)
}

// CodexTurnHandle 精确定位一代绑定。断连后仍能撤销旧队列事件，不误伤同名新绑定。
type CodexTurnHandle struct {
	client       *CodexAppServerClient
	cmd          *exec.Cmd
	threadID     string
	registration *codexTurnRegistration
}

// A reconnect assigns registration.cmd before initialize and thread recovery.
// Wait for the existing recovery only, then pin the published connection for
// the entire operation. A later disconnection must fail, never migrate an RPC.
func (handle *CodexTurnHandle) pinReadyConnection(ctx context.Context) (context.Context, error) {
	if handle == nil || handle.client == nil || handle.registration == nil || !handle.registration.active.Load() {
		return nil, NewError("codex_app_server_disconnected", http.StatusBadGateway, nil)
	}
	c := handle.client
	wait, cancel := context.WithTimeout(ctx, c.requestTimeout)
	defer cancel()
	if err := c.WaitForRecovery(wait); err != nil {
		return nil, err
	}
	pinned, err := c.pinPublishedConnection(ctx, handle)
	if wait.Err() != nil {
		return nil, wait.Err()
	}
	return pinned, err
}

// Between turns, an inspection has an actor claim instead of a turn handle.
// It must not combine observations or send cleanup RPCs across connections.
func (c *CodexAppServerClient) pinPublishedConnection(ctx context.Context, handle *CodexTurnHandle) (context.Context, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prior, scoped := ctx.Value(codexRPCConnectionKey{}).(*exec.Cmd)
	if !c.ready || !c.connected || c.recovery != nil || c.closed || c.retiring || c.cmd == nil ||
		scoped && prior != c.cmd || handle != nil && (handle.registration.cmd != c.cmd ||
		c.bindings[handle.threadID] != handle.registration || !handle.registration.active.Load()) {
		return nil, NewError("codex_app_server_disconnected", http.StatusBadGateway, nil)
	}
	if scoped {
		return ctx, nil
	}
	return context.WithValue(ctx, codexRPCConnectionKey{}, c.cmd), nil
}

// Request sends only on the connection originally bound to this handle.
// It cannot trigger a fresh connection or silently replay a turn after loss.
func (handle *CodexTurnHandle) Request(ctx context.Context, method string, params any) (map[string]any, error) {
	if handle == nil || !handle.registration.active.Load() {
		return nil, NewError("codex_app_server_disconnected", http.StatusBadGateway, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return handle.client.Request(context.WithValue(ctx, codexRPCConnectionKey{}, handle.cmd), method, params)
}

func (handle *CodexTurnHandle) Unbind() {
	if handle == nil {
		return
	}
	handle.registration.active.Store(false)
	c := handle.client
	c.mu.Lock()
	if c.bindings[handle.threadID] == handle.registration {
		delete(c.bindings, handle.threadID)
	}
	idle := c.idleObserverLocked()
	c.mu.Unlock()
	if idle != nil {
		idle()
	}
}

func (handle *CodexTurnHandle) Release(ctx context.Context) error {
	if handle == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		// 未发起上游释放仍必须完成本地精确清理，不能留下 inactive 的池所有者。
		handle.Unbind()
		return err
	}
	handle.registration.active.Store(false)
	handle.client.mu.Lock()
	cmd := handle.registration.cmd
	handle.client.mu.Unlock()
	ctx = context.WithValue(ctx, codexRPCConnectionKey{}, cmd)
	err := handle.client.releaseThread(ctx, handle.threadID, true, handle.registration)
	if err != nil {
		handle.Unbind()
	}
	return err
}

// BindTurnScoped 只绑定已就绪的连接；release-in-progress 先在锁外有界等待。
func (c *CodexAppServerClient) BindTurnScoped(ctx context.Context, threadID string, binding CodexTurnBinding) (*CodexTurnHandle, error) {
	return c.registerTurn(ctx, threadID, binding, false)
}

func (c *CodexAppServerClient) registerTurn(ctx context.Context, threadID string, binding CodexTurnBinding, legacy bool) (*CodexTurnHandle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, c.requestTimeout)
	defer cancel()
	cmd, scoped := ctx.Value(codexRPCConnectionKey{}).(*exec.Cmd)
	if !scoped {
		if err := c.EnsureConnected(ctx); err != nil {
			return nil, err
		}
		c.mu.Lock()
		if !c.ready || !c.connected || c.closed || c.retiring {
			c.mu.Unlock()
			return nil, NewError("codex_app_server_disconnected", http.StatusBadGateway, nil)
		}
		cmd = c.cmd
		c.mu.Unlock()
	}
	return c.bindTurn(ctx, cmd, threadID, binding, legacy)
}

// BindTurn 保留旧接口；新 driver 必须保留 scoped handle 才能精确解绑旧代次。
func (c *CodexAppServerClient) BindTurn(threadID string, binding CodexTurnBinding) {
	_, err := c.registerTurn(context.Background(), threadID, binding, true)
	if err != nil && binding.OnDisconnected != nil {
		binding.OnDisconnected(err)
	}
}

func (c *CodexAppServerClient) bindTurn(ctx context.Context, cmd *exec.Cmd, threadID string, binding CodexTurnBinding, legacy bool) (*CodexTurnHandle, error) {
	id := strings.TrimSpace(threadID)
	if id == "" {
		return nil, NewError("codex_thread_id_required", http.StatusBadRequest, nil)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		if c.closed || c.retiring || !c.ready || c.cmd != cmd {
			c.mu.Unlock()
			return nil, NewError("codex_app_server_disconnected", http.StatusBadGateway, nil)
		}
		if release := c.releases[id]; release != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release.done:
			}
			if release.err != nil {
				return nil, release.err
			}
			continue
		}
		// A second claimant cannot replace an active owner, even during the
		// gap between disabling callbacks and handing off to releaseThread.
		if c.bindings[id] != nil {
			c.mu.Unlock()
			return nil, NewError("codex_thread_already_bound", http.StatusConflict, nil)
		}
		registration := &codexTurnRegistration{binding: binding, cmd: cmd, legacy: legacy}
		registration.active.Store(true)
		c.bindings[id] = registration
		c.mu.Unlock()
		return &CodexTurnHandle{client: c, cmd: cmd, threadID: id, registration: registration}, nil
	}
}

// UnbindTurn 为旧调用方保留当前绑定的清理；跨代 cleanup 使用 handle.Unbind。
func (c *CodexAppServerClient) UnbindTurn(threadID string) {
	id := strings.TrimSpace(threadID)
	c.mu.Lock()
	if binding := c.bindings[id]; binding != nil && binding.legacy {
		binding.active.Store(false)
		delete(c.bindings, id)
	}
	idle := c.idleObserverLocked()
	c.mu.Unlock()
	if idle != nil {
		idle()
	}
}

package codexlocalappserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/codexappserverws"
	"github.com/madou1217/ai_home/internal/runtime/codexstatepage"
	"github.com/madou1217/ai_home/internal/transport/http/codexappserverapi"
)

const (
	controlStatusPath = "/_aih/control/status"
	controlSendPath   = "/_aih/control/send"
	maxControlBody    = 64 << 10
)

type handler struct {
	ctx    context.Context
	config Config
	env    []string
	slots  chan struct{}

	controlMu sync.Mutex
	control   *codexappserverws.ControlBridge
}

func newHandler(ctx context.Context, config Config, env []string) (*handler, error) {
	if strings.TrimSpace(config.Command) == "" || !filepath.IsAbs(config.Cwd) || len(config.AuthToken) < 32 || len(config.AuthToken) > 8192 || strings.ContainsAny(config.AuthToken, "\r\n\x00") {
		return nil, errors.New("local_app_server_options_invalid")
	}
	if info, err := os.Stat(config.Cwd); err != nil || !info.IsDir() {
		return nil, errors.New("local_app_server_cwd_invalid")
	}
	cleanEnv := make([]string, 0, len(env))
	for _, value := range env {
		if strings.HasPrefix(value, "AIH_CODEX_LOCAL_REMOTE_TOKEN=") || strings.HasPrefix(value, "AIH_CODEX_REMOTE_AUTH_TOKEN=") {
			continue
		}
		cleanEnv = append(cleanEnv, value)
	}
	return &handler{ctx: ctx, config: config, env: cleanEnv, slots: make(chan struct{}, 8)}, nil
}

func (h *handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if request.URL.RawQuery != "" {
		http.NotFound(response, request)
		return
	}
	if request.Header.Get("Origin") != "" {
		http.Error(response, "local_app_server_cli_only", http.StatusForbidden)
		return
	}
	fields := strings.Fields(request.Header.Get("Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || subtle.ConstantTimeCompare([]byte(fields[1]), []byte(h.config.AuthToken)) != 1 {
		http.Error(response, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch request.URL.Path {
	case controlStatusPath:
		h.serveControlStatus(response, request)
		return
	case controlSendPath:
		h.serveControlSend(response, request)
		return
	case "/":
	default:
		http.NotFound(response, request)
		return
	}
	if request.Method != http.MethodGet {
		response.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !codexappserverapi.IsUpgradeRequest(request) {
		http.Error(response, "upgrade_required", http.StatusUpgradeRequired)
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		http.Error(response, "local_app_server_busy", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithCancel(request.Context())
	defer cancel()
	stopHost := context.AfterFunc(h.ctx, cancel)
	defer stopHost()
	launch, err := effectiveLaunchConfig(ctx, h.config, h.env)
	if err != nil {
		http.Error(response, "local_app_server_effective_config_unavailable", http.StatusBadGateway)
		return
	}
	controller := http.NewResponseController(response)
	_ = controller.SetReadDeadline(time.Time{})
	_ = controller.SetWriteDeadline(time.Time{})
	conn, err := websocket.Accept(response, request, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	preserveProvider := h.config.PreserveThreadProviderOnResume == nil || *h.config.PreserveThreadProviderOnResume
	rewrite := codexappserverws.RewriteOptions{
		Cwd:                            h.config.Cwd,
		SkipInjectCwd:                  !h.config.InjectCwd,
		ServiceTier:                    launch.serviceTier,
		CurrentAccountOnly:             h.config.CurrentAccountOnly,
		PreserveThreadProviderOnResume: preserveProvider,
		TargetModelProvider:            launch.modelProvider,
	}
	sqliteHome := resolveCodexSQLiteHome(h.env)
	beforeThreadResume := func(callCtx context.Context, threadID, targetProvider string) bool {
		if sqliteHome == "" {
			return false
		}
		alignCtx, alignCancel := context.WithTimeout(callCtx, 3*time.Second)
		defer alignCancel()
		aligned, alignErr := codexstatepage.AlignThreadModelProvider(alignCtx, sqliteHome, threadID, targetProvider)
		if alignErr != nil {
			fmt.Fprintf(os.Stderr, "[aih] align thread %s provider to %s failed: %v\n", threadID, targetProvider, alignErr)
			return false
		}
		return aligned
	}
	control := codexappserverws.NewControlBridge()
	h.setControl(control)
	defer func() {
		control.Close()
		h.clearControl(control)
	}()
	// 身份等价的终端复用同一个 app-server 进程；插件/MCP 子进程仍按线程各自拉起。
	// 共享后端不再携带进程级会话身份，改由每个终端在线程创建时声明。
	if lease, ok := h.acquireSharedBackend(ctx); ok {
		if session, dialErr := codexappserverws.DialSharedBackend(ctx, lease.URL, 0); dialErr == nil {
			rewrite.PerTerminalConfig = codexappserverws.PerTerminalHeaderConfigs(h.config.Args)
			defer lease.Release()
			codexappserverapi.BridgeAppServerStdio(ctx, conn, &codexappserverapi.StdioSession{
				Stdin:  session.Stdin,
				Stdout: session.Stdout,
				Close:  session.Close,
			}, codexappserverapi.StdioBridgeOptions{
				Rewrite:            rewrite,
				ThreadFilter:       codexappserverws.NewThreadFilter(nil),
				BeforeThreadResume: beforeThreadResume,
				Control:            control,
			})
			return
		}
		lease.Release()
	}
	process, err := codexappserverws.StartAppServerProcess(codexappserverws.StartProcessOptions{Command: h.config.Command, Args: h.config.Args, Env: h.env, Dir: h.config.Cwd, WindowsVerbatim: h.config.WindowsVerbatim})
	if err != nil {
		http.Error(response, "local_app_server_start_failed", http.StatusBadGateway)
		return
	}
	defer process.Close()
	if err = process.WaitForStartup(ctx, 150*time.Millisecond); err != nil {
		http.Error(response, "local_app_server_start_failed", http.StatusBadGateway)
		return
	}
	stdio := &codexappserverapi.StdioSession{Stdin: process.Stdin(), Stdout: process.Stdout(), Stderr: process.Stderr(), Wait: func() error { <-process.Done(); return process.WaitErr() }, Close: func() error { process.Close(); return nil }}
	codexappserverapi.BridgeAppServerStdio(ctx, conn, stdio, codexappserverapi.StdioBridgeOptions{
		Rewrite:            rewrite,
		BeforeThreadResume: beforeThreadResume,
		Control:            control,
	})
}

func (h *handler) setControl(control *codexappserverws.ControlBridge) {
	h.controlMu.Lock()
	h.control = control
	h.controlMu.Unlock()
}

func (h *handler) clearControl(control *codexappserverws.ControlBridge) {
	h.controlMu.Lock()
	if h.control == control {
		h.control = nil
	}
	h.controlMu.Unlock()
}

func (h *handler) activeControl() *codexappserverws.ControlBridge {
	h.controlMu.Lock()
	defer h.controlMu.Unlock()
	return h.control
}

func (h *handler) serveControlStatus(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeControlJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		return
	}
	status := h.activeControl().Status()
	writeControlJSON(response, http.StatusOK, map[string]any{
		"ok":           true,
		"ready":        status.Ready,
		"threadId":     status.ThreadID,
		"activeTurnId": status.ActiveTurnID,
		"state":        status.State,
	})
}

func (h *handler) serveControlSend(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeControlJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		return
	}
	raw, err := io.ReadAll(io.LimitReader(request.Body, maxControlBody+1))
	if err != nil || len(raw) > maxControlBody {
		writeControlJSON(response, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "payload_too_large"})
		return
	}
	var payload struct {
		Body string `json:"body"`
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || strings.TrimSpace(payload.Body) == "" {
		writeControlJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_control_send"})
		return
	}
	control := h.activeControl()
	if control == nil {
		writeControlJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "codex_bridge_not_ready"})
		return
	}
	callCtx, cancel := context.WithTimeout(request.Context(), 15*time.Second)
	defer cancel()
	res, err := control.SendMessage(callCtx, payload.Body, payload.Mode)
	if err != nil {
		switch {
		case errors.Is(err, codexappserverws.ErrControlInvalidInput):
			writeControlJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_control_send", "message": err.Error()})
		case errors.Is(err, codexappserverws.ErrControlClosed), errors.Is(err, codexappserverws.ErrControlNoThread):
			writeControlJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": err.Error()})
		default:
			writeControlJSON(response, http.StatusBadGateway, map[string]any{"ok": false, "error": "codex_control_rpc_failed", "message": err.Error()})
		}
		return
	}
	writeControlJSON(response, http.StatusOK, map[string]any{
		"ok":            true,
		"receiptStatus": res.ReceiptStatus,
		"threadId":      res.ThreadID,
		"turnId":        res.TurnID,
	})
}

func writeControlJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

func resolveCodexSQLiteHome(env []string) string {
	values := envMap(env)
	if dir := strings.TrimSpace(values["CODEX_SQLITE_HOME"]); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(values["CODEX_HOME"]); dir != "" {
		return dir
	}
	if home := strings.TrimSpace(values["HOME"]); home != "" {
		return filepath.Join(home, providerroot.ConfigDir("codex"))
	}
	return ""
}

// acquireSharedBackend 按身份指纹借用可复用的后端；关闭时回落到每终端后端。
func (h *handler) acquireSharedBackend(ctx context.Context) (*PoolLease, bool) {
	if h.config.Pooled != nil && !*h.config.Pooled {
		return nil, false
	}
	lease, err := acquirePooledBackend(ctx, h.config, h.env)
	if err != nil || lease == nil {
		fmt.Fprintf(os.Stderr, "aih pool acquire failed: %v\n", err)
		return nil, false
	}
	return lease, true
}

package webuiterminalapi

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/pty"
	"github.com/madou1217/ai_home/internal/runtime/terminalsession"
)

const nativeSessionPrefix = "native:"

type directorySession struct {
	SessionKey      string `json:"sessionKey"`
	TermID          string `json:"termId,omitempty"`
	Label           string `json:"label"`
	Provider        string `json:"provider,omitempty"`
	Cwd             string `json:"cwd"`
	NativeSessionID string `json:"nativeSessionId,omitempty"`
	Source          string `json:"source"`
	Status          string `json:"status"`
}

// LiveSessionCollector excludes historical and non-attachable tmux rows.
type LiveSessionCollector interface {
	CollectLiveSessions(context.Context) ([]persistent.SessionRow, error)
}

// NativeRows shares a single, immutable per-host directory read with the WebUI
// window inventory. Clone before enriching or sorting. Never attach on the
// authority of the snapshot alone; recheck the pinned pane first.
func (handler *Handler) NativeRows(ctx context.Context) ([]persistent.SessionRow, error) {
	if handler == nil || handler.nativeSessions == nil {
		return nil, nil
	}
	return handler.rows.Get(ctx, time.Second, 8*time.Second, handler.nativeSessions.CollectLiveSessions)
}

// A project directory (or the default provider label) cannot distinguish two
// live windows. Keep the unique end of AIH's p-<project>-<stamp> names.
func nativeDirectoryLabel(row persistent.SessionRow) string {
	project := filepath.Base(row.StartPath)
	if project == "." || project == string(filepath.Separator) {
		project = filepath.Base(row.Path)
	}
	name := strings.TrimPrefix(row.Name, "p-")
	if suffix, ok := strings.CutPrefix(name, project+"-"); ok && len(suffix) > 8 {
		name = project + "-" + suffix[len(suffix)-8:]
	}
	if len(name) > 20 { // Probed session names contain only safe ASCII.
		name = name[:9] + "…" + name[len(name)-8:]
	}
	parts := []string{row.Provider}
	if label := strings.TrimSpace(row.Label); label != "" && !strings.EqualFold(label, row.Provider) && label != row.Name && label != name && label != project {
		parts = append(parts, label)
	}
	parts = append(parts, name)
	if project != "." && project != string(filepath.Separator) && project != name && !strings.HasPrefix(strings.TrimPrefix(row.Name, "p-"), project+"-") {
		parts = append(parts, project)
	}
	return strings.Join(parts, " · ")
}

func (handler *Handler) handleSessions(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	rows, err := handler.NativeRows(request.Context())
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "terminal_directory_unavailable", "会话清单读取失败，请重试")
		return
	}
	items := make([]directorySession, 0, len(rows))
	for _, row := range rows {
		key := persistent.NativeSessionKey(row)
		if key == "" {
			continue
		}
		items = append(items, directorySession{SessionKey: key, Label: nativeDirectoryLabel(row),
			Provider: row.Provider, Cwd: row.Path, NativeSessionID: row.NativeID, Source: "native", Status: "running"})
	}
	for _, snapshot := range handler.sessions.List() {
		if snapshot.Status != terminalsession.StatusRunning || snapshot.ID == "" || snapshot.Key == "" ||
			normalizeSessionKey(snapshot.Key) != snapshot.Key || strings.HasPrefix(snapshot.Key, nativeSessionPrefix) {
			continue
		}
		items = append(items, directorySession{SessionKey: snapshot.Key, TermID: snapshot.ID,
			Label: handler.shellForSnapshot(snapshot), Cwd: snapshot.Dir, Source: "web", Status: string(snapshot.Status)})
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "sessions": items})
}

// resolveNative can only return a server-discovered target, never a socket,
// command or argument supplied by the viewer. A key is not proof of liveness.
func (handler *Handler) resolveNative(ctx context.Context, key string) (persistent.SessionRow, error) {
	rows, err := handler.NativeRows(ctx)
	if err != nil {
		return persistent.SessionRow{}, err
	}
	for _, row := range rows {
		if persistent.NativeSessionKey(row) == key {
			return row, nil
		}
	}
	return persistent.SessionRow{}, nil
}

func (handler *Handler) probeNative(ctx context.Context, key string) DurableProbe {
	row, err := handler.resolveNative(ctx, key)
	if err != nil {
		return DurableProbe{State: DurableUnavailable}
	}
	if row.Pane != nil {
		if _, _, ok := row.Pane.Size(ctx); ok {
			return DurableProbe{State: DurableAlive}
		}
	}
	return DurableProbe{State: DurableMissing}
}

func (handler *Handler) attachNative(response http.ResponseWriter, request *http.Request, key, muxID string) {
	if !isValidMuxWSID(muxID) || strings.TrimSpace(muxID) == "" {
		writeError(response, http.StatusBadRequest, "mux_id_required", "缺少终端视图标识")
		return
	}
	row, err := handler.resolveNative(request.Context(), key)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "terminal_directory_unavailable", "会话清单读取失败")
		return
	}
	if row.Pane == nil {
		writeTerminalError(response, http.StatusNotFound, errTerminalNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 3*time.Second)
	defer cancel()
	cols, lines, ok := row.Pane.Size(ctx)
	if !ok {
		writeTerminalError(response, http.StatusNotFound, errTerminalNotFound)
		return
	}
	cols, lines = normalizeSize(cols, lines)
	handler.mu.Lock()
	stream := handler.muxes[muxID]
	handler.mu.Unlock()
	if stream == nil {
		writeError(response, http.StatusServiceUnavailable, "terminal_mux_unavailable", "终端视图正在连接，请重试")
		return
	}
	result, failure := handler.borrowNative(ctx, stream, row, pty.Size{Cols: uint16(cols), Rows: uint16(lines)})
	handler.writeOpenResult(response, result, failure, statusForAttach)
}

// Only this viewer's tmux client runs under the PTY service. No durable
// create/close operation owns the provider, its shell or any of its children.
func (handler *Handler) borrowNative(ctx context.Context, stream *muxStream, row persistent.SessionRow, size pty.Size) (*openResult, *terminalError) {
	stream.nativeMu.Lock()
	defer stream.nativeMu.Unlock()
	if ctx.Err() != nil || !stream.hasWatchers() || handler.isClosed() {
		return nil, &terminalError{code: "terminal_mux_unavailable", message: "终端视图正在连接，请重试"}
	}
	key := persistent.NativeSessionKey(row)
	// A reconnect can reuse the public mux ID while the old client's Kill
	// is still in flight. Reuse only within this exact stream lifetime.
	if stream.nativeID == "" {
		stream.nativeID = rand.Text()
	}
	clientKey := key + "@" + stream.nativeID
	command, args := row.Pane.AttachCommand()
	snapshot, err := handler.sessions.Create(ctx, terminalsession.Spec{
		Key: clientKey, Path: command, Args: args, Dir: handler.resolveCwd(row.Path),
		// The client already has an executable and an exact -S target. Never
		// inherit server credentials or a parent TMUX/TMUX_PANE environment.
		Env: []string{"TERM=xterm-256color", "LANG=C.UTF-8"}, CompleteEnv: true,
		Size: size, Persistent: true, Durable: true,
	})
	if errors.Is(err, terminalsession.ErrTooManySessions) {
		return nil, errTooManyTerminals
	}
	if err != nil {
		return nil, &terminalError{code: "native_terminal_attach_failed", message: "无法接入原会话"}
	}
	if snapshot.Reused {
		// The first attach already owns the guarded subscription. Never
		// resurrect a revoked viewer, even while its PTY is still running.
		viewer := handler.viewerFor(snapshot)
		if snapshot.Key != clientKey || viewer == nil || !viewer.confirm(ctx, time.Now()) {
			return nil, errTerminalNotFound
		}
		snapshot.Key = key
		return &openResult{snapshot: snapshot, shell: "native", muxID: stream.id, durable: true, reused: true}, nil
	}
	// A successful PTY spawn does not imply a successful tmux attach. Wait
	// for this PID on the exact pane before publishing output or its term ID.
	started := time.Now()
	if snapshot.Key != clientKey || !handler.nativeClientReady(ctx, row.Pane, snapshot) {
		_ = handler.sessions.Kill(snapshot.ID)
		return nil, errTerminalNotFound
	}
	viewer := newNativeViewer(handler, row.Pane, snapshot, started)
	handler.mu.Lock()
	ready := ctx.Err() == nil && !handler.isClosed() && handler.muxes[stream.id] == stream
	if ready {
		handler.meta[snapshot.ID] = &sessionMeta{muxID: stream.id, shell: "native", native: viewer}
	}
	handler.mu.Unlock()
	if !ready {
		viewer.cancel()
		_ = handler.sessions.Kill(snapshot.ID)
		return nil, errTerminalNotFound
	}
	go viewer.watch()
	if !stream.subscribeViewer(handler.sessions, snapshot.ID, viewer) {
		viewer.release()
		return nil, errTerminalNotFound
	}
	snapshot.Key = key
	return &openResult{snapshot: snapshot, shell: "native", muxID: stream.id, durable: true}, nil
}

func (handler *Handler) nativeClientReady(ctx context.Context, pane *persistent.LivePane, snapshot terminalsession.Snapshot) bool {
	if snapshot.ProcessID <= 0 {
		return false
	}
	for delay := 10 * time.Millisecond; ; delay *= 2 {
		if ctx.Err() != nil {
			return false
		}
		if _, err := handler.sessions.Attach(snapshot.ID); err != nil {
			return false
		}
		if pane.ClientName(ctx, snapshot.ProcessID) != "" {
			return true
		}
		if delay > 320*time.Millisecond {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
		}
	}
}

func (handler *Handler) handleFocus(response http.ResponseWriter, request *http.Request) {
	var body struct {
		TermID string `json:"termId"`
		Active bool   `json:"active"`
	}
	handler.readJSON(request, handler.maxBody, &body)
	viewer, ok := handler.actionViewer(request.Context(), strings.TrimSpace(body.TermID))
	if !ok {
		writeTerminalError(response, http.StatusNotFound, errTerminalNotFound)
		return
	}
	if viewer != nil {
		ctx, cancel := context.WithTimeout(request.Context(), 3*time.Second)
		defer cancel()
		stop := context.AfterFunc(viewer.ctx, cancel)
		defer stop()
		if !viewer.pane.RefreshClient(ctx, viewer.pid, body.Active) {
			// Unsupported flags need not retire a healthy client. Recheck
			// the pinned identity rather than assuming the cause of failure.
			if !viewer.confirm(ctx, time.Now()) {
				writeTerminalError(response, http.StatusNotFound, errTerminalNotFound)
				return
			}
			writeNativeClientUnavailable(response, "client_not_found")
			return
		}
	}
	writeJSON(response, http.StatusOK, map[string]bool{"ok": true})
}

func writeNativeClientUnavailable(response http.ResponseWriter, reason string) {
	writeJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "terminal_client_unavailable", "reason": reason, "message": "终端客户端尚未就绪"})
}

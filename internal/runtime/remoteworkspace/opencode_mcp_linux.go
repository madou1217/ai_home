//go:build linux

package remoteworkspace

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
)

const openCodeMCPRoute = "/aih-authority-mcp"
const openCodeMCPTransportPolicy = "streamable-http-json-v1"
const openCodeExecSchema = `{"type":"object","additionalProperties":false,"properties":{"executable":{"type":"string","minLength":1,"maxLength":128,"description":"Authority executable NAME, never an absolute path or a shell string"},"args":{"type":"array","maxItems":256,"items":{"type":"string","maxLength":4096}},"cwd":{"type":"string","description":"Workspace-relative directory; use . for the root"},"pathArgs":{"type":"array","maxItems":256,"uniqueItems":true,"items":{"type":"integer","minimum":0},"description":"Indices of argv paths, each relative to the workspace ROOT, explicitly translated for cwd"},"timeoutMs":{"type":"integer","minimum":1,"maximum":120000}},"required":["executable","args","cwd","pathArgs"]}`

type openCodeMCPTransport struct {
	server                       *http.Server
	address, bearer, transportID string
	protocolVersion              string
	initialized, notified        bool // protected by bridge.mu
	requests                     chan struct{}
	handlers                     sync.WaitGroup
	serveDone                    chan struct{}
	serveErr                     error // only read after serveDone
	closeOnce                    sync.Once
	closeErr                     error
	drained                      bool                 // only read after Close returns
	diagnostics                  *openCodeDiagnostics // immutable after construction; display-only
}

func newOpenCodeAuthorityBridge(ctx context.Context, w *NativeWorkspace, store *openCodeSessionStore, authorize func(context.Context, acpclient.PermissionRequest) (acpclient.PermissionDecision, error), diagnostics *openCodeDiagnostics) (*openCodeAuthorityBridge, error) {
	if ctx == nil || ctx.Err() != nil || w == nil || w.Terminals() == nil || store == nil || store.lock == nil {
		return nil, errors.New("live exclusive OpenCode authority owner required")
	}
	var random [48]byte
	if _, err := io.ReadFull(rand.Reader, random[:]); err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	b := &openCodeAuthorityBridge{openCodeMCPTransport: openCodeMCPTransport{diagnostics: diagnostics}, ctx: lifetime, cancel: cancel, workspace: w, store: store, root: store.record.Root, authorize: authorize}
	if err := b.checkScope(); err != nil {
		cancel()
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		cancel()
		return nil, err
	}
	b.address, b.bearer, b.transportID = listener.Addr().String(), hex.EncodeToString(random[:32]), hex.EncodeToString(random[32:])
	b.requests, b.serveDone = make(chan struct{}, 4), make(chan struct{})
	b.server = &http.Server{
		Handler:           http.HandlerFunc(b.serveHTTP),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: openCodeRequestLifetime + 30*time.Second, IdleTimeout: 15 * time.Second,
		MaxHeaderBytes: 8 * 1024, ErrorLog: log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return lifetime },
	}
	go func() {
		defer close(b.serveDone)
		b.serveErr = b.server.Serve(listener)
		// Unexpected listener loss must prevent another command admission.
		b.stopAdmission()
	}()
	return b, nil
}

func (b *openCodeAuthorityBridge) descriptor() acp.McpServer {
	return acp.McpServer{Http: &acp.McpServerHttpInline{
		Name: openCodeAuthorityName, Type: "http", Url: "http://" + b.address + openCodeMCPRoute,
		Headers: []acp.HttpHeader{{Name: "Authorization", Value: "Bearer " + b.bearer}},
	}}
}

func (b *openCodeAuthorityBridge) stopAdmission() {
	b.mu.Lock()
	b.stopping, b.turn, b.grant = true, false, nil
	b.mu.Unlock()
	b.cancel()
}

// Close owns the one listener and joins every admitted handler/finalizer.
// A timeout is UNKNOWN, not a quiescence claim: the caller retains the private
// profile lock and dirty checkpoint rather than enabling a new generation.
func (b *openCodeAuthorityBridge) Close() error {
	b.closeOnce.Do(func() {
		b.stopAdmission()
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		err := b.server.Shutdown(ctx)
		if err != nil {
			b.closeErr = errors.Join(err, b.server.Close())
		}
		joined := make(chan struct{})
		go func() { b.handlers.Wait(); b.callbacks.Wait(); close(joined) }()
		select {
		case <-joined:
		case <-ctx.Done():
			b.closeErr = errors.Join(b.closeErr, errors.New("OpenCode MCP handler drain UNKNOWN"))
			return
		}
		select {
		case <-b.serveDone:
		case <-ctx.Done():
			b.closeErr = errors.Join(b.closeErr, errors.New("OpenCode MCP listener close UNKNOWN"))
			return
		}
		if b.serveErr != nil && !errors.Is(b.serveErr, http.ErrServerClosed) {
			b.closeErr = errors.Join(b.closeErr, errors.New("OpenCode MCP listener failed"))
		}
		b.drained = b.closeErr == nil
	})
	return b.closeErr
}

type openCodeMCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func validOpenCodeMCPID(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > 256 || string(raw) == "null" {
		return false
	}
	if raw[0] == '"' {
		var id string
		return json.Unmarshal(raw, &id) == nil && id != "" && !strings.ContainsAny(id, "\x00\r\n")
	}
	for i, c := range raw {
		if (c < '0' || c > '9') && !(i == 0 && c == '-') {
			return false
		}
	}
	return json.Valid(raw)
}

func (b *openCodeAuthorityBridge) reply(w http.ResponseWriter, id json.RawMessage, result any, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	response := map[string]any{"jsonrpc": "2.0", "id": id}
	if code != 0 {
		response["error"] = map[string]any{"code": code, "message": message}
	} else {
		response["result"] = result
	}
	if err := json.NewEncoder(w).Encode(response); err != nil {
		b.mu.Lock()
		b.poisoned = true
		b.mu.Unlock()
	}
}

func (b *openCodeAuthorityBridge) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// Authenticate ALL requests, including discovery, unsupported methods and
	// routes. No Host/loopback exemption, URL bearer or alternate auth source.
	if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.bearer)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Host != b.address || r.Header.Get("Origin") != "" || r.URL.Path != openCodeMCPRoute || r.URL.RawQuery != "" || r.URL.RawPath != "" || r.URL.ForceQuery || r.URL.IsAbs() {
		http.Error(w, "not admitted", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not supported", http.StatusMethodNotAllowed)
		return
	}
	select {
	case b.requests <- struct{}{}:
		defer func() { <-b.requests }()
	default:
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	b.mu.Lock()
	if b.stopping {
		b.mu.Unlock()
		http.Error(w, "closed", http.StatusServiceUnavailable)
		return
	}
	b.handlers.Add(1)
	b.mu.Unlock()
	defer b.handlers.Done()
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if err != nil {
		http.Error(w, "bounded request required", http.StatusRequestEntityTooLarge)
		return
	}
	var request openCodeMCPRequest
	if decodeOpenCodeJSON(raw, &request) != nil || request.JSONRPC != "2.0" || (len(request.ID) > 0 && !validOpenCodeMCPID(request.ID)) {
		http.Error(w, "invalid JSON-RPC request", http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	initialized, notified, protocol := b.initialized, b.notified, b.protocolVersion
	b.mu.Unlock()
	if request.Method == "initialize" {
		if initialized || len(request.ID) == 0 || r.Header.Get("Mcp-Session-Id") != "" {
			http.Error(w, "invalid initialization", http.StatusBadRequest)
			return
		}
		var init struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(request.Params, &init) != nil {
			http.Error(w, "invalid initialization", http.StatusBadRequest)
			return
		}
		switch init.ProtocolVersion {
		case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
		default:
			b.reply(w, request.ID, nil, -32602, "unsupported MCP protocol")
			return
		}
		b.mu.Lock()
		if b.stopping || b.initialized {
			b.mu.Unlock()
			http.Error(w, "invalid initialization", http.StatusBadRequest)
			return
		}
		b.initialized = true
		b.protocolVersion = init.ProtocolVersion
		b.mu.Unlock()
		w.Header().Set("Mcp-Session-Id", b.transportID)
		b.reply(w, request.ID, map[string]any{"protocolVersion": init.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": openCodeAuthorityName, "version": openCodeAuthorityPolicy}}, 0, "")
		b.diagnostics.mcpStage("initialize_reply_attempted")
		return
	}
	if len(r.Header.Values("Mcp-Protocol-Version")) > 1 || (r.Header.Get("Mcp-Protocol-Version") != "" && r.Header.Get("Mcp-Protocol-Version") != protocol) {
		http.Error(w, "MCP protocol mismatch", http.StatusBadRequest)
		return
	}
	if !initialized || len(r.Header.Values("Mcp-Session-Id")) != 1 || r.Header.Get("Mcp-Session-Id") != b.transportID {
		http.Error(w, "MCP session required", http.StatusBadRequest)
		return
	}
	if request.Method == "notifications/initialized" && len(request.ID) == 0 {
		b.mu.Lock()
		b.notified = true
		b.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		b.diagnostics.mcpStage("initialized_accepted")
		return
	}
	if len(request.ID) == 0 {
		http.Error(w, "unsupported notification", http.StatusBadRequest)
		return
	}
	if !notified {
		b.reply(w, request.ID, nil, -32600, "MCP not initialized")
		return
	}
	switch request.Method {
	case "ping":
		b.reply(w, request.ID, map[string]any{}, 0, "")
	case "tools/list":
		var params struct {
			Cursor string `json:"cursor,omitempty"`
		}
		if len(request.Params) > 0 && decodeOpenCodeJSON(request.Params, &params) != nil || params.Cursor != "" {
			b.reply(w, request.ID, nil, -32602, "invalid cursor")
			return
		}
		b.reply(w, request.ID, map[string]any{"tools": []any{map[string]any{"name": "exec", "description": "Run one structured command on the remote workspace authority after real human approvals. Never use a local shell, absolute executable, shell string, or local fallback. Paths marked in pathArgs are relative to workspace root.", "inputSchema": json.RawMessage(openCodeExecSchema)}}}, 0, "")
		b.diagnostics.mcpStage("tools_list_reply_attempted")
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Meta      json.RawMessage `json:"_meta,omitempty"`
		}
		if decodeOpenCodeJSON(request.Params, &params) != nil || params.Name != "exec" {
			b.reply(w, request.ID, nil, -32602, "only structured authority exec is supported")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), openCodeRequestLifetime)
		result := b.execute(ctx, params.Arguments)
		cancel()
		data, err := json.Marshal(result)
		if err != nil {
			b.reply(w, request.ID, nil, -32603, "authority result encoding failed")
			return
		}
		failed := result.Incomplete || result.ExitCode == nil || *result.ExitCode != 0 || result.Signal != ""
		b.reply(w, request.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": string(data)}}, "isError": failed}, 0, "")
	default:
		b.reply(w, request.ID, nil, -32601, "method not supported")
	}
}

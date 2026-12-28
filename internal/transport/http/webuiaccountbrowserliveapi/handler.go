// Package webuiaccountbrowserliveapi exposes authenticated server-routed HTTP
// streams and a legacy loopback first-frame-auth WebSocket for the interactive
// account browser surface. It owns transport security and wire framing only;
// browser lifecycle, runtime selection, and UI integration live elsewhere.
package webuiaccountbrowserliveapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
)

// BasePath is the canonical management route prefix for the live account
// browser transport.
const BasePath = "/v1/management/webui/account-browser/live"

const (
	capabilitiesPath    = BasePath + "/capabilities"
	maxAuthTokenBytes   = 4096
	maxCommandTypeBytes = 32
	maxCommandURLBytes  = 8192
	maxCommandTextBytes = 2048
	maxCommandKeyBytes  = 64
	maxPointerButton    = 16
)

// ErrInvalidDependencies indicates that required Handler dependencies are nil.
var ErrInvalidDependencies = errors.New("webui account browser live api dependencies invalid")

var (
	errInvalidCommand = errors.New("invalid browser command")
	errEventTooLarge  = errors.New("browser event exceeds size limit")
)

// Authorizer validates WebUI management credentials on an HTTP request.
type Authorizer interface {
	Authorized(request *http.Request) bool
}

const (
	ScopeTask    = "task"
	ScopeAccount = "account"
	// ScopeJob is a per-job OAuth browser profile. It exists because a new
	// account has no accountRef until the OAuth callback creates it.
	ScopeJob = "job"
)

var (
	ErrInvalidScope         = errors.New("invalid browser scope")
	ErrScopeUnavailable     = errors.New("browser scope unavailable")
	ErrAccountScopeRequired = errors.New("account browser scope requires a durable profile")
	// ErrProxyUnavailable means the profile explicitly selected a proxy exit
	// that could not be established. Starting the browser direct would leak
	// the host address, so the stream must fail closed instead.
	ErrProxyUnavailable = errors.New("browser proxy unavailable")
)

// ScopeRequest is the only scope data accepted from the WebUI. It contains
// stable account identifiers, never a filesystem path or a native process id.
type ScopeRequest struct {
	Scope      string `json:"scope,omitempty"`
	Provider   string `json:"provider,omitempty"`
	AccountRef string `json:"accountRef,omitempty"`
	AuthJob    string `json:"authJob,omitempty"`
	// Browser selects the installed Chromium runtime for this session.
	Browser string `json:"browser,omitempty"`
	// Import* selects a local browser profile whose cookies are restored into
	// the isolated profile before the first frame.
	ImportBrowser string `json:"importBrowser,omitempty"`
	ImportProfile string `json:"importProfile,omitempty"`
	ImportDomain  string `json:"importDomain,omitempty"`
	// Width/Height size the browser viewport for this session.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// UseProxy asks the execution host to route this browser through its own
	// configured egress. It is only honored where no account binding overrides it.
	UseProxy bool `json:"useProxy,omitempty"`
	// Instance selects an isolated task profile for concurrent browser tabs.
	// Job/account scopes derive their profile from their identity instead.
	Instance string `json:"instance,omitempty"`
	// Takeover lets an explicit start/wake replace an existing controller lease
	// for the same profile instead of failing with browser_surface_already_controlled.
	Takeover bool `json:"takeover,omitempty"`
}

// ImportOptions is the server-validated cookie import selection.
type ImportOptions struct {
	Browser string
	Profile string
	Domain  string
}

// Scope is server-owned runtime selection. DataDir never enters an HTTP
// response and must only be returned by a server-side ScopeResolver.
type Scope struct {
	Kind          string
	DataDir       string
	ProxyURL      string
	ProxyRequired bool
	// ProxySelector/ProxyMode are profile hints. They are resolved to a live
	// ProxyURL only when a browser is about to launch (ProxyBinder), so reading
	// or editing a fingerprint never depends on an exit being reachable.
	ProxySelector string
	ProxyMode     string
	// TombstoneDir holds the last navigated URL for wake-on-demand. It is a
	// server-owned directory inside the same isolation boundary as DataDir.
	TombstoneDir string
	Browser      string
	Import       *ImportOptions
	Width        int
	Height       int
}

// ScopeResolver validates an account identity and returns its private profile
// directory. Implementations must fail closed and must not trust a client path.
type ScopeResolver interface {
	Resolve(context.Context, ScopeRequest) (Scope, error)
}

// ProxyBinder turns a scope's proxy hint into a live local entry. It runs only
// on the launch path; fingerprint and resume reads must not depend on an exit
// being reachable.
type ProxyBinder interface {
	BindProxy(context.Context, Scope) (Scope, error)
}

// ProxyProbeResult is the outcome of one exit-reputation check. A completed
// probe always has OK=true; Available/Challenged describe the exit itself.
type ProxyProbeResult struct {
	OK         bool   `json:"ok"`
	Available  bool   `json:"available"`
	Challenged bool   `json:"challenged"`
	IP         string `json:"ip,omitempty"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
	ElapsedMs  int64  `json:"elapsedMs,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ProxyProbe checks whether an exit is already challenged by Google. It never
// launches a browser and refuses to fall back to the host's direct route.
type ProxyProbe interface {
	ProbeProxy(context.Context, string) (ProxyProbeResult, error)
}

// ProxyWarmer starts an exit entry ahead of the first precheck. It performs no
// network probe and never launches a browser.
type ProxyWarmer interface {
	WarmProxy(context.Context, string) error
}

// Runtime is the transport-facing port implemented by the browser view runtime.
type Runtime interface {
	Supported() bool
	Serve(ctx context.Context, transport accountbrowserview.Transport) error
}

// ScopedRuntime is optional to preserve task-scope compatibility for hosts that
// have not yet implemented durable account partitions.
type ScopedRuntime interface {
	ServeScoped(ctx context.Context, transport accountbrowserview.Transport, dataDir string) error
}

type ProxyScopedRuntime interface {
	ServeScopedWithOptions(ctx context.Context, transport accountbrowserview.Transport, options accountbrowserview.ScopedOptions) error
}

// Dependencies configures a live account browser HTTP/WebSocket Handler.
type Dependencies struct {
	Authorizer    Authorizer
	Runtime       Runtime
	ScopeResolver ScopeResolver
}

// Handler serves capability discovery and the authenticated loopback WebSocket
// channel for a single task-scoped interactive browser surface.
type Handler struct {
	authorizer    Authorizer
	runtime       Runtime
	scopeResolver ScopeResolver
	streamMu      sync.Mutex
	// streams is keyed by the per-session control token. Different profiles can
	// run at once; the host lock still rejects a second controller for the same
	// profile.
	streams map[string]*httpSession
	// takeoverMu serializes explicit lease handoffs so two simultaneous starters
	// for one profile cannot cancel each other mid-handoff.
	takeoverMu sync.Mutex
}

// NewHandler validates dependencies and returns a fail-closed Handler.
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil || dependencies.Runtime == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		authorizer:    dependencies.Authorizer,
		runtime:       dependencies.Runtime,
		scopeResolver: dependencies.ScopeResolver,
		streams:       make(map[string]*httpSession),
	}, nil
}

// ServeHTTP keeps the old WS loopback policy. New HTTP requests use explicit
// bearer authorization and the existing authenticated control-plane proxy.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.authorizer == nil || h.runtime == nil {
		writeError(w, http.StatusServiceUnavailable, "browser_surface_unavailable")
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == capabilitiesPath:
		h.serveCapabilities(w, r)
	case r.Method == http.MethodGet && r.URL.Path == BasePath+"/sources":
		h.serveSources(w, r)
	case r.Method == http.MethodGet && r.URL.Path == BasePath+"/tabs":
		h.serveTabs(w, r)
	case r.Method == http.MethodGet && r.URL.Path == BasePath+"/sessions":
		h.serveSessions(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/sessions/delete":
		h.serveSessionDelete(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/proxy-probe":
		h.serveProxyProbe(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/proxy-warm":
		h.serveProxyWarm(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/resume":
		h.serveResume(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/fingerprint":
		h.serveFingerprint(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/fingerprint/update":
		h.serveFingerprintUpdate(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/fingerprint/reset":
		h.serveFingerprintReset(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/import-file":
		h.serveImportFile(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/import-tab":
		h.serveImportTab(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/stream":
		h.serveHTTPStream(w, r)
	case r.Method == http.MethodPost && r.URL.Path == BasePath+"/command":
		h.serveHTTPCommand(w, r)
	case r.Method == http.MethodGet && r.URL.Path == BasePath:
		if !isLoopbackRemoteAddr(r.RemoteAddr) {
			writeError(w, http.StatusForbidden, "loopback_required")
			return
		}
		h.serveWebSocket(w, r)
	default:
		writeError(w, http.StatusNotFound, "not_found")
	}
}

func (h *Handler) serveCapabilities(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	caps := accountbrowserview.Capabilities{Supported: h.runtime.Supported()}
	if provider, ok := h.runtime.(interface {
		Capabilities(context.Context) accountbrowserview.Capabilities
	}); ok {
		caps = provider.Capabilities(r.Context())
	}
	scopes := []string{ScopeTask}
	if h.scopeResolver != nil {
		if _, ok := h.runtime.(ScopedRuntime); ok {
			scopes = append(scopes, ScopeAccount)
		}
		if _, ok := h.scopeResolver.(interface{ SupportsJobScope() bool }); ok {
			scopes = append(scopes, ScopeJob)
		}
	}
	writeJSON(w, http.StatusOK, struct {
		accountbrowserview.Capabilities
		OK         bool     `json:"ok"`
		Electron   bool     `json:"electron"`
		Scope      string   `json:"scope"`
		Scopes     []string `json:"scopes"`
		Transports []string `json:"transports"`
	}{caps, true, false, "server-bound", scopes, []string{"http-stream-v1"}})
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	raw := strings.TrimSpace(remoteAddr)
	if raw == "" {
		return false
	}
	if ap, err := netip.ParseAddrPort(raw); err == nil {
		return isStrictLoopback(ap.Addr())
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		addr, parseErr := netip.ParseAddr(host)
		return parseErr == nil && isStrictLoopback(addr)
	}
	addr, err := netip.ParseAddr(raw)
	return err == nil && isStrictLoopback(addr)
}

func isStrictLoopback(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	unmapped := addr.Unmap()
	return unmapped == netip.AddrFrom4([4]byte{127, 0, 0, 1}) || unmapped == netip.IPv6Loopback()
}

func decodeStrictSingleJSON(raw []byte, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errInvalidCommand
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errInvalidCommand
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errInvalidCommand
	}
	return nil
}

func isValidBearerToken(token string) bool {
	if len(token) == 0 || len(token) > maxAuthTokenBytes || strings.TrimSpace(token) == "" {
		return false
	}
	return !strings.ContainsAny(token, "\r\n\x00")
}

func validateCommand(cmd accountbrowserview.Command) bool {
	if len(cmd.Type) == 0 || len(cmd.Type) > maxCommandTypeBytes {
		return false
	}
	switch cmd.Type {
	case "start", "navigate", "key", "text", "pointer", "scroll", "mouse", "touch", "close", "import", "resize":
	default:
		return false
	}
	if cmd.Width != 0 || cmd.Height != 0 {
		if cmd.Width < 320 || cmd.Width > 2560 || cmd.Height < 240 || cmd.Height > 1600 {
			return false
		}
	}
	if cmd.Type == "resize" && (cmd.Width == 0 || cmd.Height == 0) {
		return false
	}
	if cmd.Type == "import" {
		browser, ok := normalizeBrowserChoice(cmd.ImportBrowser)
		if !ok || browser == "" || !validImportProfile(cmd.ImportProfile) {
			return false
		}
		if _, ok := normalizeImportDomain(cmd.ImportDomain); !ok {
			return false
		}
		if cmd.URL != "" && accountbrowserview.ValidateNavigateTarget(cmd.URL) != nil {
			return false
		}
	}
	if len(cmd.URL) > maxCommandURLBytes || strings.ContainsAny(cmd.URL, "\r\n\x00") {
		return false
	}
	if cmd.Type == "navigate" && accountbrowserview.ValidateNavigateTarget(cmd.URL) != nil {
		return false
	}
	if len(cmd.Text) > maxCommandTextBytes || strings.ContainsRune(cmd.Text, 0) {
		return false
	}
	if len(cmd.Key) > maxCommandKeyBytes || strings.ContainsAny(cmd.Key, "\r\n\x00") {
		return false
	}
	if cmd.Button < 0 || cmd.Button > maxPointerButton {
		return false
	}
	if cmd.Type == "pointer" && (cmd.X < 0 || cmd.X > 1 || cmd.Y < 0 || cmd.Y > 1) {
		return false
	}
	if (cmd.Type == "mouse" || cmd.Type == "touch") && !accountbrowserview.ValidInputCommand(cmd) {
		return false
	}
	return isFinite(cmd.X) && isFinite(cmd.Y) && isFinite(cmd.DeltaX) && isFinite(cmd.DeltaY)
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": code})
}

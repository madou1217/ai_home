// Package inferenceingress provides an exact, authenticated HTTP data-plane
// boundary. It never dispatches to the host's mixed management/UI router.
package inferenceingress

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/transport/http/clientauth"
)

// Routes contains only existing protocol handlers, not a general fallback.
type Routes struct {
	Models    http.Handler
	Chat      http.Handler
	Responses http.Handler
	Messages  http.Handler
}

type handler struct {
	authorizer *clientauth.Authorizer
	routes     Routes
}

// NewHandler shares the host's client-key policy and statistics. Missing
// dependencies fail closed; there is no loopback or management-key exemption.
func NewHandler(authorizer *clientauth.Authorizer, routes Routes) http.Handler {
	return &handler{authorizer: authorizer, routes: routes}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Do not normalize, redirect, strip prefixes or accept an absolute-form
	// target. Query semantics belong to the existing protocol handlers: retain
	// the exact query bytes, including ForceQuery, without normalizing them.
	if r == nil || r.URL == nil || r.URL.Scheme != "" || r.URL.Host != "" ||
		r.URL.User != nil || r.URL.Opaque != "" || r.URL.RawPath != "" ||
		r.URL.Fragment != "" || r.URL.RawFragment != "" ||
		(r.RequestURI != "" && r.RequestURI != r.URL.RequestURI()) {
		writeProblem(w, http.StatusNotFound, "not_found", "Resource not found")
		return
	}
	var next http.Handler
	method := http.MethodPost
	switch r.URL.Path {
	case "/v1/models":
		method, next = http.MethodGet, h.routes.Models
	case "/v1/chat/completions":
		next = h.routes.Chat
	case "/v1/responses":
		next = h.routes.Responses
	case "/v1/messages":
		next = h.routes.Messages
	default:
		writeProblem(w, http.StatusNotFound, "not_found", "Resource not found")
		return
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		writeProblem(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed")
		return
	}
	if r.Header.Get("Upgrade") != "" || connectionUpgrade(r.Header.Values("Connection")) {
		writeProblem(w, http.StatusBadRequest, "upgrade_not_supported", "Protocol upgrade not supported")
		return
	}
	// Unlike Authorizer.Middleware, Authorize failure is a terminal rejection.
	// The successful request carries the SAME identity, managed-key limits and
	// statistics scope used on the original listener; do not start a second one.
	_, decorated, scope, ok := clientauth.Authorize(h.authorizer, r, clientauth.SurfaceForPath(r.URL.Path))
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeProblem(w, http.StatusUnauthorized, "invalid_api_key", "Invalid API key")
		return
	}
	defer clientauth.FinishScope(scope, decorated)
	if next == nil {
		writeProblem(w, http.StatusServiceUnavailable, "inference_unavailable", "Inference unavailable")
		return
	}
	next.ServeHTTP(w, decorated)
}

func connectionUpgrade(values []string) bool {
	for _, value := range values {
		for _, token := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}
	return false
}

func writeProblem(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"code": code, "message": message},
	})
}

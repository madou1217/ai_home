package webuitranslationapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/core/clientkeys"
	"github.com/madou1217/ai_home/internal/runtime/translation"
	"github.com/madou1217/ai_home/internal/transport/http/inprocesshttp"
)

const ClientPath = "/v1/translation"

type clientContextKey struct{}
type clientContext struct {
	identity clientkeys.Identity
	gateway  translation.GatewayConfig
	slots    chan struct{}
}

// ClientHandler exposes only data-plane operations. The outer router has already
// authenticated the ordinary client key and attached its identity and limits.
// Forward the exact caller key through the canonical in-process gateway, never
// the management/default gateway credential or an environment-provided URL.
func (h *Handler) ClientHandler(gateway http.Handler) http.Handler {
	slots := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			applyCorsHeaders(w.Header(), r)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if gateway == nil {
			writeTranslationError(w, r, http.StatusServiceUnavailable, "translation_unavailable", "客户端翻译网关不可用", nil)
			return
		}
		id, ok := clientkeys.IdentityFromContext(r.Context())
		scheme, key, found := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !found || !strings.EqualFold(scheme, "Bearer") || key == "" || strings.ContainsAny(key, " \t\r\n") {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeTranslationError(w, r, http.StatusUnauthorized, "unauthorized", "需要普通推理 API Key", nil)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == ClientPath+"/capabilities":
			writeJSON(w, r, http.StatusOK, map[string]any{"ok": true, "protocol": "aih.translation.v1", "streaming": true, "serverRouting": true, "externalBatch": id.Master, "cacheVersion": translation.CacheVersion})
		case r.Method == http.MethodGet && r.URL.Path == ClientPath+"/cache":
			h.handleCache(w, r, translation.CacheScope(key, id.KeyID), false, false)
		case r.Method == http.MethodPost && r.URL.Path == ClientPath+"/cache/clear":
			h.handleCache(w, r, translation.CacheScope(key, id.KeyID), false, true)
		case r.Method == http.MethodPost && r.URL.Path == ClientPath+"/stream":
			cfg := h.gateway
			cfg.BaseURL = func() string { return "http://aih-internal.invalid" }
			cfg.ClientKey = func() string { return key }
			cfg.HTTPClient = &http.Client{Transport: inprocesshttp.NewTransport(gateway)}
			ctx := context.WithValue(r.Context(), clientContextKey{}, clientContext{identity: id, gateway: cfg, slots: slots})
			h.handlePostStream(w, r.WithContext(ctx))
		default:
			writeTranslationError(w, r, http.StatusNotFound, "translation_route_not_found", "未找到客户端翻译接口", nil)
		}
	})
}

func getClientContext(ctx context.Context) (clientContext, bool) {
	c, ok := ctx.Value(clientContextKey{}).(clientContext)
	return c, ok
}

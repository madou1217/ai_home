package webuitranslationapi

import (
	"encoding/json"
	"net/http"

	"github.com/madou1217/ai_home/core/clientkeys"
	"github.com/madou1217/ai_home/internal/runtime/translation"
)

func clientCacheScope(client clientContext) string {
	if client.gateway.ClientKey == nil {
		return ""
	}
	return translation.CacheScope(client.gateway.ClientKey(), client.identity.KeyID)
}

func cachePolicy(r *http.Request, body map[string]any, settings *translation.Settings, gateway translation.GatewayConfig, routes []translation.Route, operation string, catalog translation.ModelCatalog) translation.CachePolicy {
	if body["cache"] != true {
		return translation.CachePolicy{}
	}
	config := translation.DefaultSettings()
	if settings != nil {
		config = *settings
	}
	if !config.CacheEnabled {
		return translation.CachePolicy{}
	}
	days := translation.CacheDays(config.CacheDays)
	if value, ok := body["cacheDays"].(float64); ok && value >= 1 && value <= translation.MaxCacheDays && int(value) < days {
		days = int(value)
	}
	policy := translation.CachePolicy{Enabled: true, Days: days, Scope: translation.GatewayCacheScope(gateway)}
	client, public := getClientContext(r.Context())
	if !public {
		return policy
	}
	policy.Scope = clientCacheScope(client)
	if client.identity.Master {
		return policy
	}
	// Scope the result to the authenticated credential and its current permission
	// snapshot. Conservative skip for routes that cannot be proven still visible.
	limits, ok := clientkeys.LimitsFromContext(r.Context())
	if !ok {
		return translation.CachePolicy{}
	}
	for _, entry := range translation.PlanRoutes(routes, operation) {
		route := entry.Route
		if route.Provider != "aih-gateway" || route.ModelProvider == "" || !limits.AllowsProvider(route.ModelProvider) || !limits.AllowsModel(route.Model) {
			return translation.CachePolicy{}
		}
		visible := false
		for _, m := range catalog.Models {
			if m.ID == route.Model && m.Provider == route.ModelProvider && m.AvailableAccountCount > 0 {
				visible = true
				break
			}
		}
		if !visible {
			return translation.CachePolicy{}
		}
	}
	variant, err := json.Marshal(limits)
	if err != nil {
		return translation.CachePolicy{}
	}
	policy.Variant = string(variant)
	return policy
}

func (h *Handler) handleCache(w http.ResponseWriter, r *http.Request, scope string, management, clear bool) {
	all := management && !clear
	if clear {
		body, ok := readJSONObjectBody(w, r, 4096)
		if !ok {
			return
		}
		all = management && body["all"] == true
	}
	ctx := r.Context()
	var info translation.CacheInfo
	var err error
	if clear {
		info, err = translation.ClearTranslationCache(ctx, h.databasePath, scope, all)
	} else {
		info, err = translation.TranslationCacheInfo(ctx, h.databasePath, scope, all)
	}
	if err != nil {
		writeTranslationError(w, r, http.StatusServiceUnavailable, "translation_cache_unavailable", "译文缓存暂不可用", nil)
		return
	}
	cfg := translation.DefaultSettings()
	if saved, e := translation.ReadSettings(ctx, h.databasePath); e != nil {
		writeTranslationError(w, r, http.StatusServiceUnavailable, "translation_cache_unavailable", "缓存设置暂不可用", nil)
		return
	} else if saved != nil {
		cfg = *saved
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"ok": true, "cache": info, "enabled": cfg.CacheEnabled, "days": translation.CacheDays(cfg.CacheDays), "maxDays": translation.MaxCacheDays, "version": translation.CacheVersion})
}

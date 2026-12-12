package webuitoolkitenvapi

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
	"github.com/madou1217/ai_home/internal/transport/http/readview"
)

// remoteSummaryTTL 与 Node 远端汇总缓存一致：15s 内复用，过期同步重测。
const remoteSummaryTTL = 15 * time.Second

// localSummaryTTL 覆盖本机探测：BuildSummary 会并发 spawn 一组版本探测，
// 每次都跑会让页面加载稳定多出数百毫秒。
const localSummaryTTL = 15 * time.Second

type remoteSummaryEntry struct {
	at      time.Time
	payload map[string]any
}

// summaryCache 是远端汇总缓存（按目标 key 分区）。本机单独合并探测。
type summaryCache struct {
	mu      sync.Mutex
	entries map[string]remoteSummaryEntry
}

func (cache *summaryCache) get(key string) (map[string]any, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, ok := cache.entries[key]
	if !ok || time.Since(entry.at) >= remoteSummaryTTL {
		return nil, false
	}
	return entry.payload, true
}

func (cache *summaryCache) put(key string, payload map[string]any) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.entries[key] = remoteSummaryEntry{at: time.Now(), payload: payload}
}

// handleEnvironments 是 GET /environments：本机与远端的探测口径共用同一套领域实现。
func (handler *Handler) handleEnvironments(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET")
		return
	}
	target, err := handler.resolveTarget(request.Context(), request.URL.Query().Get("target"))
	if err != nil {
		writeTargetError(response, err)
		return
	}
	defer target.Close()
	host, err := target.Host(request.Context())
	if err != nil {
		writeTargetError(response, classifyRemoteError(err))
		return
	}
	refresh := request.URL.Query().Get("refresh") == "1"
	if target.Kind == "local" {
		ctx, cancel := readview.WaitBudget(request)
		defer cancel()
		ttl := localSummaryTTL
		if refresh {
			ttl = 0
		}
		summary, err := handler.localSummary.Get(ctx, ttl, 30*time.Second, func(probe context.Context) (environment.Summary, error) {
			return environment.BuildSummary(probe, host, environment.BuildOptions{
				Platform: host.Platform, HomeDir: host.HomeDir,
			}), nil
		})
		if ctx.Err() != nil {
			readview.Pending(response)
			return
		}
		if err != nil {
			writeError(response, http.StatusServiceUnavailable, "environment_probe_failed", "无法核实本机运行环境")
			return
		}
		writeJSON(response, http.StatusOK, summary)
		return
	}
	// Validate the current SSH target first. On a cache hit, do not build
	// and then discard an entire remote inventory.
	if !refresh {
		if cached, ok := handler.summaries.get(target.Key); ok {
			writeJSON(response, http.StatusOK, cached)
			return
		}
	}
	summary := environment.BuildSummary(request.Context(), host, environment.BuildOptions{
		Platform: host.Platform, HomeDir: host.HomeDir,
	})
	payload := map[string]any{}
	encoded := mustJSON(summary)
	_ = decodeJSONMap(encoded, &payload)
	payload["target"] = map[string]any{
		"kind":     target.Kind,
		"id":       target.Key,
		"label":    target.Label,
		"platform": host.Platform,
	}
	payload["probedAt"] = time.Now().UnixMilli()
	handler.summaries.put(target.Key, payload)
	writeJSON(response, http.StatusOK, payload)
}

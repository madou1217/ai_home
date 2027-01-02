package managementops

import (
	"context"
	"strings"
)

// Status 返回 /v0/management/status 的完整状态快照。
func (s *ManagementService) Status(ctx context.Context) StatusResponse {
	if s == nil {
		return StatusResponse{OK: false}
	}
	// Preserve injected account sources and their custom runtime statuses.
	if s.accountRows != nil || s.store == nil {
		response, _ := s.Accounts(ctx)
		return s.statusFrom(ctx, response.Accounts, s.Metrics(ctx))
	}
	now := s.now()
	accounts, err := s.store.ListStatusAccounts(ctx)
	if err != nil {
		return StatusResponse{OK: false}
	}
	rows := make([]ManagementAccount, len(accounts))
	for i, account := range accounts {
		rows[i].AccountRef = account.Ref().String()
		rows[i].Provider = account.ProviderID()
	}
	s.applyRuntimeFacts(ctx, rows, now, false)
	return s.statusFrom(ctx, rows, s.Metrics(ctx))
}

// A watch frame must describe the same accounts and counters it publishes.
func (s *ManagementService) statusFrom(ctx context.Context, rows []ManagementAccount, metrics MetricsResponse) StatusResponse {
	providerIDs := s.ProviderIDs()
	providersMap := make(map[string]ProviderStatus, len(providerIDs))
	for _, p := range providerIDs {
		providersMap[p] = ProviderStatus{Statuses: map[string]int{}}
	}
	var totals StatusTotals
	total := 0
	active := 0
	for _, acct := range rows {
		p := strings.ToLower(strings.TrimSpace(acct.Provider))
		if p == "" {
			p = "unknown"
		}
		ps, ok := providersMap[p]
		if !ok {
			ps = ProviderStatus{Statuses: map[string]int{}}
		}
		ps.Total++
		total++
		rs := strings.TrimSpace(acct.RuntimeStatus)
		if rs == "" {
			rs = "unknown"
		}
		ps.Statuses[rs]++
		if rs == "healthy" {
			ps.Active++
			active++
		}
		incrementStatusTotals(&totals, rs)
		providersMap[p] = ps
	}

	affinity := map[string]int{}
	if s.metrics != nil {
		for k, v := range s.metrics.SnapshotSessionAffinity() {
			affinity[k] = v
		}
	}
	stickyTotal := 0
	for _, p := range providerIDs {
		v := affinity[p]
		affinity[p] = v
		stickyTotal += v
	}
	affinity["total"] = stickyTotal

	s.modelsCache.mu.RLock()
	modelsCached := len(s.modelsCache.models)
	modelsUpdatedAt := s.modelsCache.updatedAt
	s.modelsCache.mu.RUnlock()

	var registryUpdatedAt int64
	if s.store != nil {
		if modelsCached == 0 {
			if count, stamp, err := s.store.EffectiveModelSummary(ctx); err == nil {
				modelsCached, registryUpdatedAt = count, stamp
			}
		} else if stamp, err := s.store.AccountModelCatalogStamp(ctx); err == nil {
			registryUpdatedAt = stamp.UpdatedAtMS
		}
		if modelsUpdatedAt == 0 {
			modelsUpdatedAt = registryUpdatedAt
		}
	}

	uptime := int64(s.now().Sub(s.startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}

	return StatusResponse{
		OK:                     true,
		Backend:                "go-core",
		Host:                   s.host,
		Port:                   s.port,
		APIKeyConfigured:       s.apiKeyConfigured,
		ProviderMode:           s.providerMode,
		Strategy:               s.strategy,
		TotalAccounts:          total,
		ActiveAccounts:         active,
		CooldownAccounts:       total - active,
		StatusTotals:           totals,
		Providers:              providersMap,
		SessionAffinity:        affinity,
		Queue:                  metrics.Queue,
		ModelsCached:           modelsCached,
		ModelsUpdatedAt:        modelsUpdatedAt,
		ModelRegistryUpdatedAt: registryUpdatedAt,
		RequestScope:           metrics.RequestScope,
		SuccessRate:            metrics.SuccessRate,
		TimeoutRate:            metrics.TimeoutRate,
		TotalRequests:          metrics.TotalRequests,
		UptimeSec:              uptime,
		System:                 CollectLocalSystemInfo(s.aiHomeDir, s.startedAt),
		Config:                 CollectLocalConfigSummary(ctx, s.aiHomeDir, s.host, s.port, s.apiKeyConfigured),
	}
}

func incrementStatusTotals(totals *StatusTotals, status string) {
	switch status {
	case "healthy":
		totals.Healthy++
	case "rate_limited":
		totals.RateLimited++
	case "auth_invalid":
		totals.AuthInvalid++
	case "overloaded":
		totals.Overloaded++
	case "transient_network":
		totals.TransientNetwork++
	case "service_unavailable":
		totals.ServiceUnavailable++
	case "upstream_error":
		totals.UpstreamError++
	case "cooling_down":
		totals.CoolingDown++
	default:
		totals.Unknown++
	}
}

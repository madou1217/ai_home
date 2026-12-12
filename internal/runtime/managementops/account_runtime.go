package managementops

import (
	"context"
	"strings"
	"time"

	runtimeapp "github.com/madou1217/ai_home/application/accountruntime"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
)

// Both reads must apply persisted cooldowns and live blocks in the same order.
// Only account detail rows need to decode counters and project model cooldowns.
func (s *ManagementService) applyRuntimeFacts(ctx context.Context, rows []ManagementAccount, now time.Time, details bool) {
	nowMS := now.UnixMilli()
	// 读取 Go 持久运行态及内存调度视图，补齐冷却列表与阻塞原因。
	persistedStates := make(map[string]runtimecore.AccountState)
	if s.store != nil {
		if states, err := s.store.ListAccountStates(ctx); err == nil {
			for _, st := range states {
				persistedStates[st.AccountRef().String()] = st
			}
		}
	}
	liveViews := make(map[string]runtimeapp.AccountView)
	if snapshotter, ok := s.accountRuntime.(runtimeapp.Snapshotter); ok && snapshotter != nil {
		for _, view := range snapshotter.RuntimeSnapshot() {
			liveViews[view.AccountRef.String()] = view
		}
	}

	for i := range rows {
		ref := strings.TrimSpace(rows[i].AccountRef)
		if details && rows[i].ModelCooldowns == nil {
			rows[i].ModelCooldowns = map[string]int64{}
		}
		if rows[i].Status == "" {
			rows[i].Status = "up"
		}
		if rows[i].RuntimeStatus == "" {
			rows[i].RuntimeStatus = "healthy"
		}
		if st, ok := persistedStates[ref]; ok {
			derived := st.DeriveStatus(now)
			if derived.Status() != "" && derived.Status() != "healthy" {
				rows[i].RuntimeStatus = derived.Status()
				if !derived.Until().IsZero() {
					rows[i].RuntimeUntil = derived.Until().UnixMilli()
					if rows[i].RuntimeUntil > rows[i].CooldownUntil {
						rows[i].CooldownUntil = rows[i].RuntimeUntil
					}
				}
				if derived.Reason() != "" {
					rows[i].RuntimeReason = derived.Reason()
				}
			}
			if details {
				applyRuntimeDocumentCounters(&rows[i], st.Document(), nowMS)
			}
		}
		if view, ok := liveViews[ref]; ok {
			applyRuntimeView(&rows[i], view, nowMS, details)
		}
	}
}

func applyRuntimeView(target *ManagementAccount, view runtimeapp.AccountView, nowMS int64, details bool) {
	if details {
		for _, m := range view.Models {
			if !m.CooldownUntil.IsZero() && m.CooldownUntil.UnixMilli() > nowMS {
				until := m.CooldownUntil.UnixMilli()
				target.ModelCooldowns[m.Model.String()] = until
				if until > target.CooldownUntil {
					target.CooldownUntil = until
				}
			}
		}
	}
	if len(view.Blocks) > 0 && target.RuntimeStatus == "healthy" {
		target.RuntimeStatus = runtimeStatusFromKind(view.LastFailureKind)
		if target.RuntimeReason == "" {
			target.RuntimeReason = string(view.Blocks[0])
		}
	}
}

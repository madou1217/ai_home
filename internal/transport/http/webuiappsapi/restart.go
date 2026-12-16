package webuiappsapi

import (
	"context"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appproxyserve"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/launchflow"
	"github.com/madou1217/ai_home/internal/runtime/launchprofile"
	"github.com/madou1217/ai_home/internal/runtime/netguard"
)

// restart kills one non-strict instance and launches it again with the same
// remembered policy. Strict instances are refused because their guard must be
// re-attached before the app runs (the launch path owns that sequencing).
func (handler *Handler) restart(ctx context.Context, id string) commandResult {
	instances, err := appsessions.New(handler.aiHomeDir).List(ctx)
	if err != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "restart_failed", "message": err.Error()}}
	}
	var current *appsessions.Instance
	for index := range instances {
		if instances[index].ID == id {
			current = &instances[index]
			break
		}
	}
	if current == nil {
		return commandResult{http.StatusNotFound, map[string]any{"ok": false, "error": "instance_not_found"}}
	}
	if !current.Live || current.Manual {
		return commandResult{http.StatusConflict, map[string]any{"ok": false, "error": "instance_not_running", "message": "只支持重启已核实的本机应用"}}
	}
	target := netguard.Target{Provider: current.AppID, Surface: "desktop", AccountRef: current.AccountRef, InstanceSlot: current.InstanceSlot}
	// Get the last durable policy, not a cached profile from before a CLI
	// launch or reset. A profile alone cannot disprove a guarded instance.
	profile, found, readErr := launchprofile.New(handler.aiHomeDir).Get(target)
	policy := profile.Policy
	if current.GuardPID != 0 || current.GuardActive || current.GuardBackend != "" || current.GuardError != "" || policy.Mode == netguard.ModeStrict {
		return commandResult{http.StatusConflict, map[string]any{"ok": false, "error": "strict_restart_unsupported", "message": "严格模式实例请从启动表单重新启动（需要先挂 Guard）"}}
	}
	spec, specErr := policy.Proxy.Normalize()
	if handler.profiles == nil || readErr != nil || !found || specErr != nil || launchprofile.ValidateDesktopPolicy(policy) != nil ||
		(current.Proxied && spec.Kind == netguard.ProxyDirect) || (policy.Mode == netguard.ModeDirect && spec.Kind != netguard.ProxyDirect) {
		return commandResult{http.StatusConflict, map[string]any{"ok": false, "error": "restart_policy_unverified", "message": "无法确认原实例的网络策略，未结束原实例，请从启动表单重新启动"}}
	}
	result, listErr := handler.catalog.List(ctx, launcher.ListOptions{})
	if listErr != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "catalog_failed", "message": listErr.Error()}}
	}
	app, resolveErr := resolveApp(result.Apps, current.AppID, "")
	if resolveErr != nil {
		return commandResult{http.StatusNotFound, map[string]any{"ok": false, "error": "app_not_found", "message": "应用不在当前目录"}}
	}
	if applaunch.ProxyModeFor(app) == applaunch.ProxyModeSystem && spec.Kind != netguard.ProxyDirect {
		return commandResult{http.StatusConflict, map[string]any{"ok": false, "error": "system_network_required", "message": applaunch.ErrSystemNetwork.Error()}}
	}
	proxyURL := ""
	var entry appproxyserve.Entry
	switch spec.Kind {
	case netguard.ProxyURL:
		proxyURL = spec.URL
	case netguard.ProxyLocal:
		proxyURL = applaunch.DefaultProxyURL(handler.aiHomeDir)
	case netguard.ProxySelector:
		if handler.proxyEntries == nil {
			return commandResult{http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "proxy_entries_unavailable"}}
		}
		var ensureErr error
		entry, ensureErr = handler.proxyEntries.Ensure(ctx, spec.Selector)
		if ensureErr != nil {
			return commandResult{http.StatusBadGateway, map[string]any{"ok": false, "error": "proxy_entry_failed", "message": ensureErr.Error()}}
		}
		proxyURL = entry.URL
	}
	if ctx.Err() != nil || launchprofile.ValidateResolved(policy, proxyURL) != nil {
		return commandResult{http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "restart_failed"}}
	}
	// Preflight may have waited for a new lease. Never terminate an app
	// after the policy observed at the start has been reset or replaced.
	latest, ok, err := handler.profiles.Get(target)
	if err != nil || !ok || latest.UpdatedAt != profile.UpdatedAt {
		return profileChanged()
	}
	killed, killErr := appsessions.New(handler.aiHomeDir).Kill(ctx, []string{id})
	if killErr != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "kill_failed", "message": killErr.Error()}}
	}
	if len(killed) != 1 || !killed[0].Killed {
		return commandResult{http.StatusConflict, map[string]any{"ok": false, "error": "kill_failed", "message": "原实例未确认结束，已取消重启"}}
	}
	// Kill retires the old temporary proxy when it loses its last consumer.
	// Resolve once more in that case and record ownership on the new row.
	if spec.Kind == netguard.ProxySelector && entry.PID == current.ProxyPID {
		entry, err = handler.proxyEntries.Ensure(ctx, entry.Selector)
		if err != nil {
			return commandResult{http.StatusBadGateway, map[string]any{"ok": false, "error": "proxy_entry_failed", "message": err.Error()}}
		}
		proxyURL = entry.URL
	}
	if ctx.Err() != nil || launchprofile.ValidateResolved(policy, proxyURL) != nil {
		return commandResult{http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "restart_failed"}}
	}
	profileDir := launchflow.ProfileDir(app, proxyURL, handler.aiHomeDir, target)
	activation := &applaunch.Activation{}
	mode, launchErr := handler.launcher.OpenWithProxy(ctx, app, applaunch.ProxyOptions{
		Activation:  activation,
		URL:         proxyURL,
		AIHomeDir:   handler.aiHomeDir,
		ProfileDir:  profileDir,
		Independent: true,
	})
	if launchErr != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "launch_failed", "message": launchErr.Error()}}
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	instance, recordErr := launchflow.Record(finish, launchflow.Options{
		Target:     target,
		Activation: activation,
		Home:       handler.aiHomeDir,
		App:        app,
		ProxyURL:   proxyURL,
		ProfileDir: profileDir,
		Entry:      launchflow.Entry{Selector: entry.Selector, Country: entry.Country, CityCode: entry.CityCode, Region: entry.Region, PID: entry.PID},
	}, mode)
	if recordErr != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "record_failed", "message": recordErr.Error()}}
	}
	if activation.PID > 1 && !instance.Live {
		return commandResult{http.StatusConflict, map[string]any{"ok": false, "error": "activation_exited", "message": "Windows 应用重启后已退出，请核对运行状态"}}
	}
	return commandResult{http.StatusOK, map[string]any{"ok": true, "instance": instance}}
}

package webuiappsapi

import (
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
)

// Filter and project before publishing a receipt. An audit never retains
// launch arguments, proxy credentials or records for other instances.
func auditReport(instances []appsessions.Instance, id string) deskReport {
	exported := make([]map[string]any, 0, len(instances))
	for _, instance := range instances {
		if id != "" && instance.ID != id {
			continue
		}
		exported = append(exported, map[string]any{
			"id":            instance.ID,
			"appId":         instance.AppID,
			"name":          instance.Name,
			"status":        instance.Status,
			"proxied":       instance.Proxied,
			"proxyUrl":      sanitizedProxyURL(instance.ProxyURL),
			"proxySelector": instance.ProxySelector,
			"proxyRegion":   instance.ProxyRegion,
			"egressIp":      instance.EgressIP,
			"guardPid":      instance.GuardPID,
			"guardBackend":  instance.GuardBackend,
			"guardActive":   instance.GuardActive,
			"guardError":    instance.GuardError,
			"dnsMode":       instance.DNSMode,
			"dnsAddr":       instance.DNSAddr,
			"startedAtMs":   instance.StartedAtMs,
			"exitedAtMs":    instance.ExitedAtMs,
			"exitObserved":  instance.ExitObserved,
		})
	}
	return deskReport{"ok": true, "exportedAtMs": time.Now().UnixMilli(), "instances": exported}
}

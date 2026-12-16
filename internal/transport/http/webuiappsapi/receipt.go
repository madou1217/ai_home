package webuiappsapi

import (
	"net/http"
	"net/url"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
)

// A receipt can outlive its HTTP request. Never retain a launch profile,
// proxy credentials, launch arguments, raw subprocess errors or a stale desk.
// Clients read the live desk separately after the action completes.
func (result commandResult) receipt() commandResult {
	src := result.body
	body := map[string]any{"ok": result.status == http.StatusOK}
	for _, key := range []string{"error", "instanceId", "app", "proxyMode", "proxyLabel", "proxyRegion", "proxyPid", "renewed", "removed", "activeInstances", "historyInstances", "guardsActive", "checkedAtMs"} {
		if v, ok := src[key]; ok {
			body[key] = v
		}
	}
	if _, failed := src["profileError"]; failed {
		body["profileError"] = "启动配置写入失败，请检查后重试保存"
	}
	if results, ok := src["results"].([]appsessions.KillResult); ok {
		for i := range results {
			switch results[i].Message {
			case "", appsessions.ProxyStopPending, "进程已退出", "进程身份尚未核实", "进程已退出或身份已变更":
			default:
				results[i].Message = "无法确认进程已结束，请核对运行状态"
			}
		}
		body["results"] = results
	}
	if raw, ok := src["proxyUrl"].(string); ok {
		body["proxyUrl"] = proxyOrigin(raw)
	}
	if status, ok := src["proxy"].(proxycontrol.Status); ok {
		status.HTTPURL, status.SOCKS5URL = proxyOrigin(status.HTTPURL), proxyOrigin(status.SOCKS5URL)
		status.LastError = ""
		body["proxy"] = status
	}
	if instance, ok := src["instance"].(appsessions.Instance); ok {
		body["instance"] = map[string]any{"id": instance.ID, "name": instance.Name, "appId": instance.AppID, "status": instance.Status, "live": instance.Live, "pids": instance.PIDs}
	}
	if preflight, ok := src["preflight"].(map[string]any); ok {
		// CheckTunnel returns fixed local messages (no upstream response body).
		if detail, failed := preflight["detail"].(string); failed {
			body["preflight"] = map[string]any{"health": preflight["health"], "detail": detail}
		} else {
			body["preflight"] = map[string]any{"ok": preflight["ok"], "warning": preflight["warning"]}
		}
	}
	if failures, ok := src["errors"].([]string); ok && len(failures) > 0 {
		body["errors"] = []string{"部分代理入口未能重连，请检查看台中的连接状态"}
	}
	switch src["error"] {
	case nil:
	case "profile_changed", "system_network_required", "activation_exited", "invalid_payload", "app_single_instance", "app_not_found", "app_ambiguous", "preflight_failed", "instance_not_running", "strict_restart_unsupported", "restart_policy_unverified", "app_not_proxied", "proxy_entries_unavailable":
		if text, ok := src["message"].(string); ok {
			body["message"] = text
		}
	case "guard_unverified":
		body["message"] = "应用已发起启动，但严格隔离未确认，请检查看台"
	case "guard_unavailable":
		body["message"] = "当前应用或系统不支持所选的严格隔离策略"
	case "proxy_entry_failed", "renew_failed":
		body["message"] = "代理入口不可用，请检查节点及本机代理状态"
	case "record_failed":
		body["message"] = "应用已发起启动，但未能登记实例，请核对运行状态，勿重复提交"
	default:
		body["message"] = "操作未完成，请刷新看台核对状态"
	}
	return commandResult{result.status, body}
}

func proxyOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

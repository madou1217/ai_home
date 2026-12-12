package webuiappsapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
	"github.com/madou1217/ai_home/internal/runtime/proxyendpoints"
)

// renew manually reconnects the selected app proxies.
//
// Temporary node/region entries are restarted on the port the already-running
// app was launched with; the resident 6152 entry is renewed through its control
// API. Custom URL proxies cannot be renewed by AIH and report a clear error.
func (handler *Handler) renew(ctx context.Context, ids []string) commandResult {
	store := appsessions.New(handler.aiHomeDir)
	instances, err := store.List(ctx)
	if err != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "desk_failed", "message": err.Error()}}
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		wanted[strings.TrimSpace(id)] = struct{}{}
	}
	selected := make([]appsessions.Instance, 0, len(instances))
	for _, instance := range instances {
		if !instance.Proxied || !instance.Live {
			continue
		}
		if len(wanted) > 0 {
			if _, ok := wanted[instance.ID]; !ok {
				continue
			}
		}
		selected = append(selected, instance)
	}
	if len(selected) == 0 {
		return commandResult{http.StatusConflict, map[string]any{"ok": false, "error": "app_not_proxied", "message": "选中的应用没有使用代理"}}
	}

	client, _ := proxycontrol.Load(handler.aiHomeDir)
	residentStatus := proxycontrol.Status{}
	residentChecked := false
	residentMatches := func(proxyURL string) bool {
		if client == nil {
			return false
		}
		if !residentChecked {
			residentStatus, _ = client.Status(ctx)
			residentChecked = true
		}
		return sameProxyEndpoint(residentStatus.HTTPURL, proxyURL)
	}

	type selectorGroup struct {
		selector  string
		port      int
		instances []appsessions.Instance
	}
	selectors := make(map[string]*selectorGroup)
	residentSelected := false
	errorsList := make([]string, 0)
	if len(wanted) > len(selected) {
		errorsList = append(errorsList, "部分选中实例不在运行或未使用代理")
	}
	for _, instance := range selected {
		selector := strings.TrimSpace(instance.ProxySelector)
		if selector == "" {
			// Legacy entries launched with --proxy-url: the published endpoint
			// metadata now carries the selector the serve process was started
			// with, so the same port can be restored without guessing.
			if info, ok := proxyendpoints.Lookup(handler.aiHomeDir, instance.ProxyURL); ok {
				selector = strings.TrimSpace(info.Selector)
			}
		}
		switch strings.ToLower(selector) {
		case "", "auto", "pool":
			selector = ""
		}
		if selector != "" {
			port := proxyPort(instance.ProxyURL)
			if port <= 0 {
				errorsList = append(errorsList, instance.Name+"：代理地址缺少端口，请重新启动应用")
				continue
			}
			key := selector + "|" + strconv.Itoa(port)
			group := selectors[key]
			if group == nil {
				group = &selectorGroup{selector: selector, port: port}
				selectors[key] = group
			}
			group.instances = append(group.instances, instance)
			continue
		}
		if residentMatches(instance.ProxyURL) {
			residentSelected = true
			continue
		}
		errorsList = append(errorsList, instance.Name+"：自定义代理 URL 无法由 AIH 重连，请重新启动应用")
	}

	renewed := 0
	for _, group := range selectors {
		if handler.proxyEntries == nil {
			errorsList = append(errorsList, "临时节点/地区入口不可用")
			break
		}
		entry, ensureErr := handler.proxyEntries.RestartOnPort(ctx, group.selector, group.port)
		if ensureErr != nil {
			errorsList = append(errorsList, group.selector+":"+strconv.Itoa(group.port)+"："+ensureErr.Error())
			continue
		}
		for _, instance := range group.instances {
			if updateErr := store.SetProxyEntry(ctx, instance.ID, appsessions.ProxyEntry{
				URL:      entry.URL,
				Selector: group.selector,
				Country:  entry.Country,
				City:     entry.CityCode,
				Region:   entry.Region,
				PID:      entry.PID,
			}); updateErr != nil {
				errorsList = append(errorsList, instance.Name+"："+updateErr.Error())
				continue
			}
			renewed++
		}
	}
	if residentSelected {
		if client == nil {
			errorsList = append(errorsList, "本机代理入口未运行")
		} else {
			status, renewErr := client.Renew(ctx)
			if renewErr != nil {
				errorsList = append(errorsList, "本机代理入口："+renewErr.Error())
			} else {
				residentStatus = status
				renewed++
			}
		}
	}
	if renewed == 0 {
		return commandResult{http.StatusBadGateway, map[string]any{"ok": false, "error": "renew_failed", "message": strings.Join(errorsList, "；"), "errors": errorsList}}
	}
	result := map[string]any{"ok": true, "proxy": residentStatus, "renewed": renewed}
	if len(errorsList) > 0 {
		result["errors"] = errorsList
	}
	return commandResult{http.StatusOK, result}
}

func sameProxyEndpoint(left, right string) bool {
	a, err := url.Parse(strings.TrimSpace(left))
	if err != nil || a == nil || a.Host == "" {
		return false
	}
	b, err := url.Parse(strings.TrimSpace(right))
	if err != nil || b == nil || b.Host == "" {
		return false
	}
	return strings.EqualFold(a.Host, b.Host)
}

func proxyPort(raw string) int {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || endpoint == nil || endpoint.Port() == "" {
		return 0
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}
	return port
}

package webuiappsapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/appproxyserve"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
)

// renew manually reconnects the selected app proxies.
//
// Renew authenticated entries in place, including surviving CLI children.
// Only rebuild when the original child is no longer running.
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
	isSelected := func(instance appsessions.Instance) bool {
		_, requested := wanted[instance.ID]
		return instance.Proxied && instance.Live && (len(wanted) == 0 || requested)
	}
	selected := make([]appsessions.Instance, 0, len(instances))
	for _, instance := range instances {
		if isSelected(instance) {
			selected = append(selected, instance)
		}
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

	selectors := make(map[appproxyserve.EntryKey][]appsessions.Instance)
	residentSelected := false
	errorsList := make([]string, 0)
	if len(wanted) > len(selected) {
		errorsList = append(errorsList, "部分选中实例不在运行或未使用代理")
	}
	for _, instance := range selected {
		if strings.TrimSpace(instance.ProxySelector) == "" && residentMatches(instance.ProxyURL) {
			residentSelected = true
			continue
		}
		key := appproxyserve.TemporaryKey(handler.aiHomeDir, instance)
		if key.Selector != "" {
			if key.Port == 0 {
				errorsList = append(errorsList, instance.Name+"：代理地址缺少端口，请重新启动应用")
				continue
			}
			selectors[key] = append(selectors[key], instance)
			continue
		}
		errorsList = append(errorsList, instance.Name+"：自定义代理 URL 无法由 AIH 重连，请重新启动应用")
	}

	// Selection controls which entries restart, not which consumers need the
	// replacement PID. Resolve peers before the restart publishes new metadata.
	for _, peer := range instances {
		if !peer.Proxied || !peer.ActiveNow() || isSelected(peer) {
			continue
		}
		key := appproxyserve.TemporaryKey(handler.aiHomeDir, peer)
		if group, ok := selectors[key]; ok {
			selectors[key] = append(group, peer)
		}
	}

	renewed := 0
	for key, group := range selectors {
		if handler.proxyEntries == nil {
			errorsList = append(errorsList, "临时节点/地区入口不可用")
			break
		}
		entry, ensureErr := handler.renewEntry(ctx, key, group[0])
		if ensureErr != nil {
			errorsList = append(errorsList, key.Selector+":"+strconv.Itoa(key.Port)+"："+ensureErr.Error())
			continue
		}
		updated, updateErr := store.ReplaceProxyEntries(group, entry.SessionEntry())
		if updateErr != nil {
			errorsList = append(errorsList, updateErr.Error())
			continue
		}
		for _, instance := range group {
			if !updated[instance.ID] {
				errorsList = append(errorsList, instance.Name+"：实例已变更，请刷新看台")
				continue
			}
			if isSelected(instance) {
				renewed++
			}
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

func (handler *Handler) renewEntry(ctx context.Context, key appproxyserve.EntryKey, row appsessions.Instance) (appproxyserve.Entry, error) {
	if client, err := row.ProxyControl(ctx, handler.aiHomeDir); err == nil {
		status, err := client.Renew(ctx)
		if err != nil {
			return appproxyserve.Entry{}, err
		}
		return appproxyserve.Entry{URL: row.ProxyURL, PID: row.ProxyPID, Selector: key.Selector, Name: status.LeaseName, Region: status.Region, Country: row.ProxyCountry, CityCode: row.ProxyCity}, nil
	}
	if row.ProxyPID > 1 && !row.ProxyGone() {
		return appproxyserve.Entry{}, errors.New("无法核实原代理控制通道，未停止原进程")
	}
	return handler.proxyEntries.RestartOnPort(ctx, key.Selector, key.Port)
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

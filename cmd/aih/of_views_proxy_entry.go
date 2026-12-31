package main

import (
	"fmt"

	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

func renderProxyEntryHUD(runtime commandRuntime, options proxyServeOptions, lease *serveLease) bool {
	lease.mu.Lock()
	name, id, httpURL, socksURL := lease.name, lease.id, lease.httpURL, lease.socksURL
	lease.mu.Unlock()
	state := "已取得租约"
	if id == "" {
		state = "按需懒加载 · 首次请求激活"
	}
	country, city := proxyregion.ParseNodeLabel(name)
	region := proxyregion.RegionLabel(country, city)
	if region == "" {
		region = "未报告"
	}
	if name == "" {
		name = "尚未激活出口"
	}
	h, ok := newCLIHUD(runtime, "代理入口", state)
	if !ok {
		return false
	}
	h.Section("本机入口", "")
	h.ReportFields([]cliKV{{"HTTP", httpURL}, {"SOCKS5", socksURL}})
	h.Section("出口与租约", "")
	h.ReportFields([]cliKV{{"选择器", options.selector}, {"出口节点", name}, {"地区", region}, {"租约", id}, {"状态", state}})
	h.ReportText("按 Ctrl+C 结束并释放租约。")
	if socksURL != "" {
		h.ReportText("curl 遇到本机 Fake-IP 时可改用 socks5h://，由出口解析域名。")
	}
	h.WriteTo(runtime.stdout)
	allProxy := httpURL
	if socksURL != "" {
		allProxy = socksURL
	}
	// Keep the actual shell command intact and copyable outside the width-limited card.
	fmt.Fprintf(runtime.stdout, "export HTTP_PROXY='%s' HTTPS_PROXY='%s' ALL_PROXY='%s'\n", httpURL, httpURL, allProxy)
	return true
}

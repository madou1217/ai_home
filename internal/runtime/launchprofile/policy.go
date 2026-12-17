package launchprofile

import (
	"errors"
	"net/netip"
	"net/url"
	"runtime"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/netguard"
)

// DesktopSettings distinguishes an omitted proxy choice (restore the saved
// policy) from an explicit local proxy or explicit direct launch.
type DesktopSettings struct {
	Mode     string
	DNS      string
	Proxy    *bool
	Selector string
	URL      string
}

// ResolveDesktop is shared by CLI and HTTP launches. A read error must not
// silently replace a strict profile with the default direct policy.
func (store *Store) ResolveDesktop(target netguard.Target, input DesktopSettings, expected *int64) (netguard.Policy, int64, error) {
	var saved Profile
	if store != nil {
		var err error
		saved, _, err = store.Get(target)
		if err != nil {
			return netguard.Policy{}, 0, errors.New("无法读取启动配置，请检查或重置后再启动")
		}
	}
	if expected != nil && saved.UpdatedAt != *expected {
		return netguard.Policy{}, 0, ErrChanged
	}
	policy, err := input.Apply(saved.Policy)
	return policy, saved.UpdatedAt, err
}

// Apply merges partial edits. Changing the selector keeps strict mode and
// DNS; changing only the mode keeps the selected endpoint, except for direct.
func (input DesktopSettings) Apply(previous netguard.Policy) (netguard.Policy, error) {
	mode, dns := strings.TrimSpace(input.Mode), strings.TrimSpace(input.DNS)
	selector, endpoint := strings.TrimSpace(input.Selector), strings.TrimSpace(input.URL)
	if input.Proxy != nil && !*input.Proxy {
		if selector != "" || endpoint != "" || (mode != "" && mode != string(netguard.ModeDirect)) {
			return netguard.Policy{}, errors.New("直连与代理设置冲突")
		}
		if mode == "" && previous.Mode == netguard.ModeStrict {
			return netguard.Policy{}, errors.New("已记住严格隔离，请显式指定网络模式")
		}
		mode = string(netguard.ModeDirect)
	}
	if mode == "" && input.Proxy == nil && selector == "" && endpoint == "" && (previous.Mode != "" || previous.Proxy.Kind != "") {
		if dns != "" {
			previous.DNS = netguard.DNSMode(dns)
		}
		return previous, ValidateDesktopPolicy(previous)
	}
	if mode == "" && previous.Mode == netguard.ModeStrict {
		mode = string(netguard.ModeStrict)
	}
	if dns == "" && mode == string(netguard.ModeStrict) && previous.Mode == netguard.ModeStrict {
		dns = string(previous.DNS)
	}
	if input.Proxy == nil && selector == "" && endpoint == "" && mode != string(netguard.ModeDirect) && previous.Proxy.Kind != "" {
		if previous.Proxy.Kind != netguard.ProxyDirect {
			if dns == "" {
				dns = string(previous.DNS)
				if mode != string(netguard.ModeStrict) && previous.DNS == netguard.DNSBridge {
					dns = string(netguard.DNSProxy)
				}
			}
			previous.Mode, previous.DNS = netguard.Mode(mode), netguard.DNSMode(dns)
			return previous, ValidateDesktopPolicy(previous)
		}
	}
	return DesktopPolicy(mode, dns, input.Proxy != nil && *input.Proxy, selector, endpoint)
}

// DesktopPolicy translates the CLI and desk controls to one durable policy.
// A proxy mode without a selector or custom URL means the local entry.
func DesktopPolicy(mode, dns string, proxy bool, selector, endpoint string) (netguard.Policy, error) {
	selector, endpoint = strings.TrimSpace(selector), strings.TrimSpace(endpoint)
	policy := netguard.Policy{Mode: netguard.Mode(strings.TrimSpace(mode)), DNS: netguard.DNSMode(strings.TrimSpace(dns))}
	switch {
	case selector != "" && endpoint != "":
		return netguard.Policy{}, errors.New("代理选择器与代理 URL 只能指定一个")
	case selector != "":
		policy.Proxy = netguard.ProxySpec{Kind: netguard.ProxySelector, Selector: selector}
	case endpoint != "":
		policy.Proxy = netguard.ProxySpec{Kind: netguard.ProxyURL, URL: endpoint}
	case proxy || policy.Mode == netguard.ModeCooperative || policy.Mode == netguard.ModeStrict:
		policy.Proxy.Kind = netguard.ProxyLocal
	default:
		policy.Proxy.Kind = netguard.ProxyDirect
	}
	if policy.Mode == "" {
		policy.Mode = netguard.ModeDirect
		if policy.Proxy.Kind != netguard.ProxyDirect {
			policy.Mode = netguard.ModeCooperative
		}
	}
	if policy.DNS == "" {
		policy.DNS = netguard.DNSProxy
	}
	return policy, ValidateDesktopPolicy(policy)
}

// ValidateDesktopPolicy also checks old profiles before restoring them. Never
// interpret a corrupt or incomplete proxy policy as permission to go direct.
func ValidateDesktopPolicy(policy netguard.Policy) error {
	spec, err := policy.Proxy.Normalize()
	if err != nil {
		return err
	}
	if (spec.Kind == netguard.ProxySelector) != (spec.Selector != "") || (spec.Kind == netguard.ProxyURL) != (spec.URL != "") {
		return errors.New("代理类型与保存的参数不匹配，请重置启动配置")
	}
	if (policy.Mode == netguard.ModeDirect) != (spec.Kind == netguard.ProxyDirect) {
		return errors.New("直连与代理设置冲突，请检查或重置启动配置")
	}
	if policy.Mode != netguard.ModeDirect && policy.Mode != netguard.ModeCooperative && policy.Mode != netguard.ModeStrict {
		return errors.New("网络策略必须是 direct / cooperative / strict_proxy")
	}
	if policy.DNS != netguard.DNSProxy && policy.DNS != netguard.DNSBridge && !(policy.DNS == netguard.DNSLocal && policy.Mode != netguard.ModeStrict) {
		return errors.New("DNS 策略无效，严格隔离只支持 proxy / doh_bridge")
	}
	if policy.DNS == netguard.DNSBridge && (policy.Mode != netguard.ModeStrict || runtime.GOOS != "linux") {
		return errors.New("按实例 DoH 桥仅支持 Linux 严格隔离，请明确选择代理 DNS")
	}
	if err := safeProxy(spec, ""); err != nil {
		return err
	}
	if policy.Mode == netguard.ModeStrict && spec.Kind == netguard.ProxyURL {
		return strictEndpoint(spec.URL)
	}
	return nil
}

// ValidateResolved checks the actual endpoint, including local entry files
// and selector leases, before preflight, spawning, logging or killing an app.
func ValidateResolved(policy netguard.Policy, endpoint string) error {
	if (policy.Proxy.Kind == netguard.ProxyDirect) != (strings.TrimSpace(endpoint) == "") {
		return errors.New("未能确认应用代理入口，已取消启动")
	}
	if err := safeProxy(policy.Proxy, endpoint); err != nil {
		return err
	}
	if policy.Mode == netguard.ModeStrict {
		return strictEndpoint(endpoint)
	}
	return nil
}

// The transparent relays speak HTTP CONNECT, not TLS or SOCKS. A remote
// endpoint would also be blocked by the guard itself. Check before spawning.
func strictEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Port() == "" || u.Scheme != "http" {
		return errors.New("严格隔离需要带端口的本机 HTTP 入口，可改选节点或地区")
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && !(host == "::1" && runtime.GOOS != "windows") {
		return errors.New("严格隔离请使用本机 127.0.0.1 或 localhost 入口")
	}
	return nil
}

// Endpoints can be copied into the session ledger, argv and profile. Accept
// only bare proxy origins; never include the rejected input in the error.
func safeProxy(spec netguard.ProxySpec, last string) error {
	if strings.Contains(spec.Selector, "://") || strings.ContainsAny(spec.Selector, "@?#\r\n\x00") {
		return errors.New("请填写无凭据的节点或地区选择器，代理地址请使用自定义 URL")
	}
	for _, raw := range []string{spec.URL, last} {
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || u.Hostname() == "" || strings.ContainsAny(raw, "?#@%\\") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
			return errors.New("代理地址只允许协议、主机和端口，不得包含凭据、路径或查询参数")
		}
		// net/url accepts a trailing colon, port zero, overflow and even
		// unbracketed IPv6 with a numeric last component. Do not persist them.
		if strings.ContainsAny(u.Hostname(), "[]:") || strings.HasPrefix(u.Host, "[") {
			ip, err := netip.ParseAddr(u.Hostname())
			if err != nil || !ip.Is6() || !strings.HasPrefix(u.Host, "[") {
				return errors.New("代理 IPv6 地址无效，请用方括号包裹")
			}
		}
		if u.Port() != "" || strings.HasSuffix(u.Host, ":") {
			if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
				return errors.New("代理端口必须在 1 到 65535 之间")
			}
		}
		switch u.Scheme {
		case "http", "https", "socks", "socks5", "socks5h":
		default:
			return errors.New("代理协议只支持 http / https / socks / socks5 / socks5h")
		}
	}
	return nil
}

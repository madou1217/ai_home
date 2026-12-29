package egress

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/sysbin"
)

// 本文件对应 Node 的两个探测实现：
//
//   - lib/cli/services/toolkit/proxy-manager.js + system-proxy-plugins/macos.js
//     的 detectProxy：scutil --proxy 的汇总视图；未启用时回退 networksetup
//     按网络服务逐项读（TUN/网络扩展接管时汇总视图可能为空，但服务上配着代理）；
//   - lib/cli/services/toolkit/system-network-manager.js 的 detectTun：
//     根据实际选中的路由判断，不能从 utun 名称或进程存在推断全局接管。
//
// 命令超时与输出上限沿用 Node 的 4s / 256KB；读路径失败一律降级成「探测不到」，
// 由调用方 fail-closed，不抛到 OAuth 刷新链以外。

const (
	detectionCommandTimeout = 4 * time.Second
	detectionOutputLimit    = 256 * 1024
)

// SystemProxyStatus 是系统代理探测结果（只保留出口解析需要的字段）。
type SystemProxyStatus struct {
	Enabled     bool
	HTTPProxy   string
	HTTPSProxy  string
	SOCKSProxy  string
	ProbeStatus string
	Source      string
}

// TUNStatus 是外部 TUN 探测结果，State 取值 active / inactive / unknown。
type TUNStatus struct {
	State string
	Owner string
}

// SystemProxyDetector 探测当前系统代理；注入点用于测试与宿主替换。
type SystemProxyDetector func(ctx context.Context) (SystemProxyStatus, error)

// TUNDetector 探测外部 TUN 状态；注入点用于测试与宿主替换。
type TUNDetector func(ctx context.Context) (TUNStatus, error)

var (
	scutilHTTPEnabledPattern  = regexp.MustCompile("(?i)HTTPEnable\\s*:\\s*1")
	scutilHTTPSEnabledPattern = regexp.MustCompile("(?i)HTTPSEnable\\s*:\\s*1")
	scutilSOCKSEnabledPattern = regexp.MustCompile("(?i)SOCKSEnable\\s*:\\s*1")
	scutilHTTPHostPattern     = regexp.MustCompile("(?i)HTTPProxy\\s*:\\s*([^\\s]+)")
	scutilHTTPPortPattern     = regexp.MustCompile("(?i)HTTPPort\\s*:\\s*([0-9]+)")
	scutilHTTPSHostPattern    = regexp.MustCompile("(?i)HTTPSProxy\\s*:\\s*([^\\s]+)")
	scutilHTTPSPortPattern    = regexp.MustCompile("(?i)HTTPSPort\\s*:\\s*([0-9]+)")
	scutilSOCKSHostPattern    = regexp.MustCompile("(?i)SOCKSProxy\\s*:\\s*([^\\s]+)")
	scutilSOCKSPortPattern    = regexp.MustCompile("(?i)SOCKSPort\\s*:\\s*([0-9]+)")
	serviceOrderPattern       = regexp.MustCompile("^\\([0-9]+\\)\\s+(.+?)\\s*$")
	serviceDisabledPattern    = regexp.MustCompile("^\\s*\\(\\*\\)")
	serviceDevicePattern      = regexp.MustCompile("(?i)Device:\\s*([^\\s,\\)]+)")
	serviceEnabledPattern     = regexp.MustCompile("(?i)Enabled:\\s*Yes")
	serviceServerPattern      = regexp.MustCompile("(?i)Server:\\s*([^\\s]+)")
	servicePortPattern        = regexp.MustCompile("(?i)Port:\\s*([0-9]+)")
	tunInterfacePattern       = regexp.MustCompile("(?m)^utun[0-9]+(:|$)")
	tunRoutePattern           = regexp.MustCompile("(?i)utun[0-9]+")
	tunClashVergePattern      = regexp.MustCompile("clash[- ]?verge|verge[- ]mihomo")
	tunMonoCloudPattern       = regexp.MustCompile("monoproxy|monocloud")
	tunSurgePattern           = regexp.MustCompile("(?i)\\bsurge\\b|com\\.nssurge\\.surge")
	tunShadowrocketPattern    = regexp.MustCompile("shadowrocket")
	tunStashPattern           = regexp.MustCompile("(?i)\\bstash\\b|ws\\.stash")
	tunLoonPattern            = regexp.MustCompile("(?i)\\bloon\\b|com\\.loon")
	tunFlClashPattern         = regexp.MustCompile("flclash")
	tunHiddifyPattern         = regexp.MustCompile("hiddify")
)

// DetectSystemProxy probes the host system proxy settings (macOS implementation).
func DetectSystemProxy(ctx context.Context) (SystemProxyStatus, error) {
	return detectMacOSSystemProxy(ctx)
}

// DetectTUN probes external TUN / fake-IP VPN state (macOS implementation).
func DetectTUN(ctx context.Context) (TUNStatus, error) {
	return detectMacOSTUN(ctx)
}

// detectMacOSSystemProxy 是 SystemProxyDetector 的默认实现。
func detectMacOSSystemProxy(ctx context.Context) (SystemProxyStatus, error) {
	status := SystemProxyStatus{ProbeStatus: "unsupported", Source: "scutil --proxy"}
	if runtime.GOOS != "darwin" {
		return status, nil
	}
	output, err := runProbeCommand(ctx, "scutil", "--proxy")
	if err != nil {
		return status, err
	}
	applyScutilProxyOutput(output, &status)
	// Node 只在 scutil 成功且有输出、但汇总视图未启用时回退到按网络服务读。
	if !status.Enabled && output != "" {
		if service, ok := detectServiceProxy(ctx); ok {
			status.Source = "networksetup -getwebproxy"
			status.Enabled = true
			status.ProbeStatus = "available"
			status.HTTPProxy = service.HTTPProxy
			status.HTTPSProxy = service.HTTPSProxy
			status.SOCKSProxy = service.SOCKSProxy
		}
	}
	return status, nil
}

// applyScutilProxyOutput 解析 scutil --proxy 的汇总视图。
func applyScutilProxyOutput(output string, status *SystemProxyStatus) {
	status.Enabled = scutilHTTPEnabledPattern.MatchString(output) ||
		scutilHTTPSEnabledPattern.MatchString(output) ||
		scutilSOCKSEnabledPattern.MatchString(output)
	if status.Enabled {
		status.ProbeStatus = "available"
	} else {
		status.ProbeStatus = "unset"
	}
	if scutilHTTPEnabledPattern.MatchString(output) {
		status.HTTPProxy = proxyAddress(
			firstGroup(scutilHTTPHostPattern, output),
			firstGroup(scutilHTTPPortPattern, output),
			false,
		)
	}
	if scutilHTTPSEnabledPattern.MatchString(output) {
		// Node 对 HTTPS 代理同样写 http://：macOS 的 HTTPSProxy 是 HTTP CONNECT。
		status.HTTPSProxy = proxyAddress(
			firstGroup(scutilHTTPSHostPattern, output),
			firstGroup(scutilHTTPSPortPattern, output),
			false,
		)
	}
	if scutilSOCKSEnabledPattern.MatchString(output) {
		status.SOCKSProxy = proxyAddress(
			firstGroup(scutilSOCKSHostPattern, output),
			firstGroup(scutilSOCKSPortPattern, output),
			true,
		)
	}
}

// proxyService 是 networksetup 里的一个网络服务。
type proxyService struct {
	Name       string
	Device     string
	HTTPProxy  string
	HTTPSProxy string
	SOCKSProxy string
}

// detectServiceProxy 对应 macos.js 的 detectServiceProxy()：按服务顺序逐项读，
// 汇总第一个非空代理。任一命令失败只跳过该项（Node 同样安静降级）。
func detectServiceProxy(ctx context.Context) (proxyService, bool) {
	orderOutput, err := runProbeCommand(ctx, "networksetup", "-listnetworkserviceorder")
	if err != nil || orderOutput == "" {
		return proxyService{}, false
	}
	services := parseServiceOrder(orderOutput)
	if len(services) == 0 {
		return proxyService{}, false
	}
	combined := proxyService{}
	for _, service := range services {
		if service.Device != "" && !isActiveNetworkDevice(service.Device) {
			continue
		}
		probes := map[string]string{}
		for _, command := range []string{"-getwebproxy", "-getsecurewebproxy", "-getsocksfirewallproxy"} {
			probes[command], _ = runProbeCommand(ctx, "networksetup", command, service.Name)
		}
		if combined.HTTPProxy == "" {
			combined.HTTPProxy = enabledProxyAddress(probes["-getwebproxy"], false)
		}
		if combined.HTTPSProxy == "" {
			combined.HTTPSProxy = enabledProxyAddress(probes["-getsecurewebproxy"], false)
		}
		if combined.SOCKSProxy == "" {
			combined.SOCKSProxy = enabledProxyAddress(probes["-getsocksfirewallproxy"], true)
		}
	}
	if combined.HTTPProxy == "" && combined.HTTPSProxy == "" && combined.SOCKSProxy == "" {
		return proxyService{}, false
	}
	return combined, true
}

// parseServiceOrder 对应 Node parseServiceOrder()，含它对星号行的处理：
// 标记上一条服务为停用，停用的服务不参与探测。
func parseServiceOrder(output string) []proxyService {
	services := make([]proxyService, 0, 4)
	for _, line := range strings.Split(output, "\n") {
		if match := serviceOrderPattern.FindStringSubmatch(line); match != nil {
			name := strings.TrimSpace(match[1])
			if name != "" {
				services = append(services, proxyService{Name: name})
			}
			continue
		}
		if serviceDisabledPattern.MatchString(line) && len(services) > 0 {
			services = services[:len(services)-1]
			continue
		}
		if len(services) > 0 && services[len(services)-1].Device == "" {
			if match := serviceDevicePattern.FindStringSubmatch(line); len(match) >= 2 {
				services[len(services)-1].Device = strings.TrimSpace(match[1])
			}
		}
	}
	return services
}

func isActiveNetworkDevice(dev string) bool {
	dev = strings.TrimSpace(dev)
	if dev == "" {
		return true
	}
	iface, err := net.InterfaceByName(dev)
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return false
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		var ip net.IP
		switch typed := addr.(type) {
		case *net.IPNet:
			ip = typed.IP
		case *net.IPAddr:
			ip = typed.IP
		}
		if ip != nil && ip.IsGlobalUnicast() {
			return true
		}
	}
	return false
}

// enabledProxyAddress 解析 networksetup -get*xproxy 的输出；未启用或缺字段返回 ”。
func enabledProxyAddress(output string, socks bool) string {
	if !serviceEnabledPattern.MatchString(output) {
		return ""
	}
	return proxyAddress(
		firstGroup(serviceServerPattern, output),
		firstGroup(servicePortPattern, output),
		socks,
	)
}

// proxyAddress 拼出代理地址；host/port 缺失返回 ”。
func proxyAddress(host string, port string, socks bool) string {
	if host == "" || port == "" {
		return ""
	}
	if socks {
		return "socks5://" + host + ":" + port
	}
	return "http://" + host + ":" + port
}

// firstGroup 返回第一个捕获组，未命中返回 ”。
func firstGroup(pattern *regexp.Regexp, value string) string {
	match := pattern.FindStringSubmatch(value)
	if len(match) < 2 {
		return ""
	}
	return match[1]
}

// A running proxy core and idle utun interfaces do not prove traffic uses
// a tunnel. Require the effective IPv4 routes in both /1s to agree. A usable
// IPv6 default that exits elsewhere also prevents claiming tunnel coverage.
// On macOS, NetworkExtension / fake-IP VPNs (MonoCloud, Surge, Clash fake-IP,
// Shadowrocket, Stash, Loon) route 198.18.0.0/15 into utun while leaving
// raw IP routes on en0/en1; verify route + interface subnet + live owner process.
func detectMacOSTUN(ctx context.Context) (TUNStatus, error) {
	if runtime.GOOS != "darwin" {
		return TUNStatus{State: "unknown"}, nil
	}
	var routes []string
	for _, target := range []string{"1.1.1.1", "129.6.15.28", "2606:4700:4700::1111"} {
		family := "-inet"
		if strings.Contains(target, ":") {
			family = "-inet6"
		}
		out, err := runProbeCommand(ctx, "/sbin/route", "-n", "get", family, target)
		if err != nil {
			var exit *exec.ExitError
			if family == "-inet6" && errors.As(err, &exit) && strings.Contains(string(exit.Stderr), "not in table") {
				break // No IPv6 route; command failures and timeouts remain unknown.
			}
			return TUNStatus{State: "unknown"}, err
		}
		iface := parseRouteInterface(out)
		if iface == "" {
			return TUNStatus{State: "unknown"}, nil
		}
		routes = append(routes, iface)
	}
	for _, iface := range routes[1:] {
		if iface != routes[0] {
			return TUNStatus{State: "unknown"}, nil
		}
	}
	iface, err := net.InterfaceByName(routes[0])
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return TUNStatus{State: "unknown"}, err
	}
	if tunInterfacePattern.MatchString(iface.Name) {
		return TUNStatus{State: "active", Owner: detectMacOSTUNOwner(ctx)}, nil
	}
	if fakeStatus, ok := detectMacOSFakeIPTUN(ctx); ok {
		return fakeStatus, nil
	}
	return TUNStatus{State: "inactive"}, nil
}

func parseRouteInterface(out string) string {
	for _, line := range strings.Split(out, "\n") {
		key, value, _ := strings.Cut(line, ":")
		if strings.TrimSpace(key) == "interface" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// detectMacOSFakeIPTUN detects RFC 2544 fake-IP (198.18.0.0/15) NetworkExtension
// / tunnel clients whose DNS resolves domains into 198.18.x.x routed via utunN.
func detectMacOSFakeIPTUN(ctx context.Context) (TUNStatus, bool) {
	out, err := runProbeCommand(ctx, "/sbin/route", "-n", "get", "-inet", "198.18.0.1")
	if err != nil {
		return TUNStatus{}, false
	}
	ifaceName := parseRouteInterface(out)
	if !tunInterfacePattern.MatchString(ifaceName) {
		return TUNStatus{}, false
	}
	iface, err := net.InterfaceByName(ifaceName)
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return TUNStatus{}, false
	}
	if !ifaceHasFakeIPv4(iface) {
		return TUNStatus{}, false
	}
	owner := detectMacOSTUNOwner(ctx)
	if owner == "" {
		return TUNStatus{}, false
	}
	return TUNStatus{State: "active", Owner: owner}, true
}

var fakeIPNet = func() *net.IPNet {
	_, ipNet, _ := net.ParseCIDR("198.18.0.0/15")
	return ipNet
}()

func ifaceHasFakeIPv4(iface *net.Interface) bool {
	if iface == nil || fakeIPNet == nil {
		return false
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		var ip net.IP
		switch typed := addr.(type) {
		case *net.IPNet:
			ip = typed.IP
		case *net.IPAddr:
			ip = typed.IP
		}
		if ip4 := ip.To4(); ip4 != nil && fakeIPNet.Contains(ip4) {
			return true
		}
	}
	return false
}

// detectMacOSTUNOwner identifies the running non-AIH VPN/TUN process on macOS.
func detectMacOSTUNOwner(ctx context.Context) string {
	out, err := runProbeCommand(ctx, "ps", "-axo", "command=")
	if err != nil || out == "" {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		lower := strings.ToLower(strings.TrimSpace(line))
		if lower == "" || strings.Contains(lower, "egress-pool") {
			continue
		}
		if owner := classifyExternalTUNCommand(lower); owner != "" {
			return owner
		}
	}
	return ""
}

func classifyExternalTUNCommand(lower string) string {
	switch {
	case tunMonoCloudPattern.MatchString(lower):
		return "monocloud"
	case tunSurgePattern.MatchString(lower):
		return "surge"
	case tunClashVergePattern.MatchString(lower):
		return "clash-verge"
	case tunFlClashPattern.MatchString(lower):
		return "flclash"
	case tunHiddifyPattern.MatchString(lower):
		return "hiddify"
	case tunShadowrocketPattern.MatchString(lower):
		return "shadowrocket"
	case tunStashPattern.MatchString(lower):
		return "stash"
	case tunLoonPattern.MatchString(lower):
		return "loon"
	case strings.Contains(lower, "mihomo") || strings.Contains(lower, "clash-meta"):
		return "mihomo"
	case strings.Contains(lower, "sing-box") || strings.Contains(lower, "singbox"):
		return "sing-box"
	default:
		return ""
	}
}

// Decode legacy diagnostic snapshots; live detection above uses route selection,
// never process presence (which would also include AIH's own pool).
func parseTUNOutputs(interfaceOutput string, routeOutput string, processOutput string) TUNStatus {
	interfaceDetected := tunInterfacePattern.MatchString(interfaceOutput)
	routeDetected := tunRoutePattern.MatchString(routeOutput)
	processActive, owner := parseTUNProcesses(processOutput)
	active := interfaceDetected && (routeDetected || processActive)
	if active {
		return TUNStatus{State: "active", Owner: owner}
	}
	if interfaceDetected || routeDetected {
		return TUNStatus{State: "unknown"}
	}
	return TUNStatus{State: "inactive"}
}

// parseTUNProcesses 对应 Node parseTunProcesses()：先认已知内核，再给 external。
func parseTUNProcesses(output string) (bool, string) {
	lower := strings.ToLower(strings.TrimSpace(output))
	if lower == "" {
		return false, ""
	}
	if owner := classifyExternalTUNCommand(lower); owner != "" {
		return true, owner
	}
	return true, "external"
}

// runProbeCommand 执行一条探测命令，返回 trim 后的 stdout。
//
// 超时与输出上限与 Node execCommand 一致（4s / 256KB），避免 TUN 探测把刷新链
// 卡在子进程上。
func runProbeCommand(ctx context.Context, name string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	commandContext, cancel := context.WithTimeout(ctx, detectionCommandTimeout)
	defer cancel()
	output, err := exec.CommandContext(commandContext, sysbin.ResolveSystemCommand(name), args...).Output()
	if err != nil {
		return "", err
	}
	if len(output) > detectionOutputLimit {
		output = output[:detectionOutputLimit]
	}
	return strings.TrimSpace(string(output)), nil
}

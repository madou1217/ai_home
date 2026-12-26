//go:build windows

package netcompat

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/wintext"
)

const (
	watchInterval      = 20 * time.Second
	autoRepairCooldown = 10 * time.Minute
	logFreshWindow     = 3 * time.Minute
	logTailBytes       = 256 << 10
	// 修复成功后留出的稳定期：适配器必须持续在线，避免“报了 repaired 又掉线”。
	stableWindow      = 10 * time.Second
	stableSampleStep  = 2500 * time.Millisecond
	scriptMarkerBegin = "/* AIH-WINDOWS-TUN-BEGIN */"
	scriptMarkerEnd   = "/* AIH-WINDOWS-TUN-END */"
)

var (
	repairMu                sync.Mutex
	lastAutoRepair          atomicUnix
	consecutiveProbeFailure int
)

type atomicUnix struct {
	mu    sync.Mutex
	value int64
}

func (value *atomicUnix) Load() int64 {
	value.mu.Lock()
	defer value.mu.Unlock()
	return value.value
}

func (value *atomicUnix) Store(next int64) {
	value.mu.Lock()
	value.value = next
	value.mu.Unlock()
}

// Start 启动 Windows TUN 守护。aiHomeDir 用于写状态文件。
func Start(ctx context.Context, aiHomeDir string) {
	aiHomeDir = strings.TrimSpace(aiHomeDir)
	if aiHomeDir == "" {
		aiHomeDir = filepath.Join(userHomeDir(), ".ai_home")
	}
	log.Printf("[netcompat] Windows TUN watchdog started (interval=%s, cooldown=%s)", watchInterval, autoRepairCooldown)
	cleanupAIHNetworkArtifacts()
	initial := inspect(aiHomeDir)
	writeStatus(aiHomeDir, initial)
	go func() {
		time.Sleep(45 * time.Second)
		ticker := time.NewTicker(watchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check(aiHomeDir, false)
			}
		}
	}()
}

// Repair 手动触发一次完整修复（WebUI「立即修复」）。
func Repair(ctx context.Context, aiHomeDir string) Status {
	if err := ctx.Err(); err != nil {
		status := ReadStatus(aiHomeDir)
		status.State = "failed"
		status.Message = "修复已取消"
		return status
	}
	return repair(aiHomeDir)
}

func check(aiHomeDir string, manual bool) Status {
	status := inspect(aiHomeDir)
	// 日志目录通常只有 SYSTEM/Administrators 可读；用户会话的 server 读不到
	// Clash core 日志。因此以真实连通性作为主判据：TUN 启用时连续两次探测失败
	// 就进入修复。日志标记仍保留给有权限的场景做提前发现。
	if status.State == "healthy" && status.TUNEnabled {
		switch {
		case !clashTunAdapterUp():
			status.State = "detected"
			status.Message = "Clash TUN 适配器未运行，准备自动修复"
			status.Attempt = 1
		case probeInternet():
			consecutiveProbeFailure = 0
		default:
			consecutiveProbeFailure++
			if consecutiveProbeFailure >= 2 {
				status.State = "detected"
				status.Message = "TUN 连通性探测连续失败，准备自动修复"
				status.Attempt = consecutiveProbeFailure
			}
		}
	} else if !status.TUNEnabled {
		consecutiveProbeFailure = 0
	}
	writeStatus(aiHomeDir, status)
	if status.State != "detected" {
		return status
	}
	if !manual {
		previous := lastAutoRepair.Load()
		if previous != 0 && time.Now().UnixNano()-previous < int64(autoRepairCooldown) {
			return status
		}
		lastAutoRepair.Store(time.Now().UnixNano())
	}
	return repair(aiHomeDir)
}

func inspect(aiHomeDir string) Status {
	configDir := clashVergeConfigDir()
	verge := filepath.Join(configDir, "verge.yaml")
	tunEnabled := yamlHasTrue(verge, "enable_tun_mode")
	previous := ReadStatus(aiHomeDir)
	status := Status{Supported: true, Platform: "windows", State: "healthy", TUNEnabled: tunEnabled, LastCheckAt: nowMillis()}
	if previous.LastAction != "" {
		status.LastAction = previous.LastAction
		status.LastActionAt = previous.LastActionAt
	}
	if !tunEnabled {
		status.Message = "TUN 未启用，使用系统代理"
		status.InterfaceName = currentInterfaceName()
		return status
	}
	status.InterfaceName = currentInterfaceName()
	logPath, modified := latestClashCoreLog()
	if logPath == "" || time.Since(modified) > logFreshWindow {
		return status
	}
	tail := readTail(logPath, logTailBytes)
	if bytesContains(tail, "reject loopback connection") || bytesContains(tail, "Start TUN listening error") {
		status.State = "detected"
		status.Message = "检测到 TUN 回环，准备自动修复"
		status.Attempt = 1
	}
	return status
}

func repair(aiHomeDir string) Status {
	repairMu.Lock()
	defer repairMu.Unlock()
	configDir := clashVergeConfigDir()
	verge := filepath.Join(configDir, "verge.yaml")
	status := Status{
		Supported:   true,
		Platform:    "windows",
		State:       "repairing",
		Message:     "正在修复 TUN 配置并重启 Clash 核心",
		TUNEnabled:  true,
		LastCheckAt: nowMillis(),
	}
	writeStatus(aiHomeDir, status)
	interfaceName := physicalInterfaceName()
	status.InterfaceName = interfaceName
	if interfaceName == "" {
		return repairFailed(aiHomeDir, status, "未找到物理网卡，未能修复；未改动 TUN 设置")
	}
	if err := ensureClashTunScript(configDir, interfaceName); err != nil {
		log.Printf("[netcompat] write Clash TUN script failed: %v", err)
		return repairFailed(aiHomeDir, status, "写入 Clash TUN 配置失败；未改动 TUN 设置")
	}
	_ = setYAMLBoolean(verge, "enable_tun_mode", true)
	_ = setYAMLBoolean(verge, "enable_system_proxy", true)
	status.TUNEnabled = true
	status.Message = "已应用网卡绑定与 IP DNS，正在启用 TUN 适配器"
	writeStatus(aiHomeDir, status)
	// Windows 上被禁用的 Wintun 适配器不会因为核心重启而恢复，必须显式 Enable。
	enableClashTunAdapter()
	status.Message = "正在重启 Clash"
	status.LastCheckAt = nowMillis()
	writeStatus(aiHomeDir, status)
	restartClashVerge()
	status.Message = "Clash 已启动，正在等待 TUN 就绪"
	status.LastCheckAt = nowMillis()
	writeStatus(aiHomeDir, status)
	if waitHealthy(18*time.Second) && stableTun(aiHomeDir, &status) {
		status.State = "repaired"
		status.Message = "已自动修复 TUN（网卡绑定 + IP DNS + 重启 Clash）"
		status.LastAction = "repaired"
		status.LastActionAt = nowMillis()
		status.LastCheckAt = nowMillis()
		consecutiveProbeFailure = 0
		log.Printf("[netcompat] %s", status.Message)
		writeStatus(aiHomeDir, status)
		return status
	}
	status.State = "repairing"
	status.Message = "TUN 恢复后不稳定，正在启用/重启物理网卡"
	writeStatus(aiHomeDir, status)
	restartPhysicalAdapter(interfaceName)
	if waitHealthy(18*time.Second) && stableTun(aiHomeDir, &status) {
		status.State = "repaired"
		status.Message = "已自动修复 TUN（重启物理网卡后恢复）"
		status.LastAction = "repaired"
		status.LastActionAt = nowMillis()
		status.LastCheckAt = nowMillis()
		consecutiveProbeFailure = 0
		log.Printf("[netcompat] %s", status.Message)
		writeStatus(aiHomeDir, status)
		return status
	}
	return repairFailed(aiHomeDir, status, "TUN 仍不可用；未改动你的 TUN 设置，请检查 Clash 或点「立即修复」重试")
}

// repairFailed 只记录失败状态，不降级、不改用户的 TUN/代理开关。
func repairFailed(aiHomeDir string, status Status, message string) Status {
	status.State = "failed"
	status.Message = message
	status.LastAction = "failed"
	status.LastActionAt = nowMillis()
	status.LastCheckAt = nowMillis()
	consecutiveProbeFailure = 0
	writeStatus(aiHomeDir, status)
	log.Printf("[netcompat] %s", message)
	return status
}

// ensureClashTunScript 在 Clash Verge 全局 Script 中注入/更新 AIH 的 TUN 覆盖。
// Script 在 profile/merge 之后执行，能覆盖 DNS、interface-name、tun 栈参数，
// 且不会随 profile 更新丢失。
func ensureClashTunScript(configDir string, interfaceName string) error {
	scriptPath := filepath.Join(configDir, "profiles", "Script.js")
	content, err := os.ReadFile(scriptPath)
	text := string(content)
	if err != nil || !strings.Contains(text, "function main") {
		text = "function main(config, profileName) {\n  return config;\n}\n"
	}
	block := clashTunScriptBlock(interfaceName)
	if start := strings.Index(text, scriptMarkerBegin); start >= 0 {
		end := strings.Index(text, scriptMarkerEnd)
		if end >= start {
			text = text[:start] + block + text[end+len(scriptMarkerEnd):]
		} else {
			text = text[:start] + block + text[start:]
		}
	} else {
		anchor := "function main(config, profileName) {"
		index := strings.Index(text, anchor)
		if index < 0 {
			text = "function main(config, profileName) {\n" + block + "\n  return config;\n}\n"
		} else {
			insert := index + len(anchor)
			text = text[:insert] + "\n" + block + text[insert:]
		}
	}
	if err := os.WriteFile(scriptPath, []byte(text), 0o600); err != nil {
		return err
	}
	profiles, _ := os.ReadFile(filepath.Join(configDir, "profiles.yaml"))
	if !strings.Contains(string(profiles), "file: Script.js") {
		log.Printf("[netcompat] Script.js exists but profiles.yaml has no Script entry; TUN overrides may not run")
	}
	return nil
}

func clashTunScriptBlock(interfaceName string) string {
	quoted := strconv.Quote(interfaceName)
	return scriptMarkerBegin + `
  var __aihTunIface = ` + quoted + `;
  var __aihTunDns = Object.assign({}, config.dns || {});
  __aihTunDns["default-nameserver"] = ["223.5.5.5", "119.29.29.29"];
  __aihTunDns["direct-nameserver"] = ["223.5.5.5", "119.29.29.29"];
  __aihTunDns["proxy-server-nameserver"] = ["223.5.5.5", "119.29.29.29"];
  __aihTunDns["nameserver"] = ["223.5.5.5", "119.29.29.29"];
  var __aihTunFilter = new Set(__aihTunDns["fake-ip-filter"] || []);
  __aihTunFilter.add("doh.pub");
  __aihTunFilter.add("dns.alidns.com");
  (config.proxies || []).forEach(function (__aihProxy) {
    var __aihServer = __aihProxy && __aihProxy.server;
    if (__aihServer && !/^[0-9a-fA-F:.]+$/.test(__aihServer)) {
      __aihTunFilter.add("+." + __aihServer);
    }
  });
  __aihTunDns["fake-ip-filter"] = Array.from(__aihTunFilter);
  config.dns = __aihTunDns;
  config["interface-name"] = __aihTunIface;
  config.tun = Object.assign({}, config.tun || {}, {
    "stack": "mixed",
    "strict-route": true,
    "auto-route": true,
    "route-exclude-address": []
  });
` + scriptMarkerEnd
}

func physicalInterfaceName() string {
	// 优先选默认路由所在的物理网卡：TUN 开启后 0.0.0.0/0 会经由 Wintun，
	// 必须排除隧道类适配器；仅按 ifIndex 取第一块 Up 网卡会错绑 Wi-Fi。
	script := `$best = $null; $bestMetric = [int]::MaxValue; ` +
		`$routes = Get-NetRoute -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue; ` +
		`foreach ($r in $routes) { ` +
		`$ad = Get-NetAdapter -InterfaceIndex $r.ifIndex -ErrorAction SilentlyContinue; ` +
		`if (-not $ad -or $ad.Status -ne 'Up') { continue }; ` +
		`if ($ad.InterfaceDescription -match 'Tailscale|WireGuard|Wintun|Hyper-V|Meta') { continue }; ` +
		`$ip = Get-NetIPInterface -InterfaceIndex $r.ifIndex -AddressFamily IPv4 -ErrorAction SilentlyContinue; ` +
		`$m = [int]$r.RouteMetric + $(if ($ip) { [int]$ip.InterfaceMetric } else { 0 }); ` +
		`if ($m -lt $bestMetric) { $bestMetric = $m; $best = $ad } ` +
		`}; ` +
		`if ($best) { Write-Output $best.Name; exit }; ` +
		`$ad = Get-NetAdapter -Physical -ErrorAction SilentlyContinue | Where-Object { $_.Status -eq 'Up' -and $_.InterfaceDescription -notmatch 'Tailscale|WireGuard|Wintun|Hyper-V|Meta' } | Sort-Object ifIndex | Select-Object -First 1; if ($ad) { Write-Output $ad.Name }`
	output, err := runPowerShell(script)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(output)
}

func currentInterfaceName() string {
	configDir := clashVergeConfigDir()
	config, _ := os.ReadFile(filepath.Join(configDir, "config.yaml"))
	pattern := regexp.MustCompile(`(?m)^\s*interface-name:\s*(\S.*)$`)
	if match := pattern.FindSubmatch(config); len(match) == 2 {
		return strings.Trim(strings.TrimSpace(string(match[1])), `"'`)
	}
	return physicalInterfaceName()
}

func waitHealthy(limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if probeInternet() {
			return true
		}
		time.Sleep(3 * time.Second)
	}
	return probeInternet()
}

// stableTun 在探测通过后继续观察一段稳定期：TUN 适配器必须持续在线，
// 期间每次采样都刷新状态（UI 不会显示卡住），结束时再确认一次连通性。
func stableTun(aiHomeDir string, status *Status) bool {
	status.Message = "TUN 已恢复，正在确认稳定"
	status.LastCheckAt = nowMillis()
	writeStatus(aiHomeDir, *status)
	deadline := time.Now().Add(stableWindow)
	for time.Now().Before(deadline) {
		time.Sleep(stableSampleStep)
		status.LastCheckAt = nowMillis()
		writeStatus(aiHomeDir, *status)
		if !clashTunAdapterUp() {
			log.Printf("[netcompat] TUN adapter dropped during stabilization")
			return false
		}
	}
	return probeInternet()
}

func clashTunAdapterUp() bool {
	output, err := runPowerShell(`$a = Get-NetAdapter -ErrorAction SilentlyContinue | Where-Object { $_.InterfaceDescription -match 'Meta Tunnel' -and $_.Status -eq 'Up' } | Select-Object -First 1; if ($a) { Write-Output 'UP' } else { Write-Output 'DOWN' }`)
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToUpper(strings.TrimSpace(output)), "UP")
}

func probeInternet() bool {
	client := &http.Client{
		Timeout: 6 * time.Second,
		Transport: &http.Transport{
			Proxy:             nil,
			DisableKeepAlives: true,
			DialContext: (&net.Dialer{
				Timeout:   4 * time.Second,
				KeepAlive: -1,
			}).DialContext,
		},
	}
	request, err := http.NewRequest(http.MethodGet, "http://www.baidu.com/", nil)
	if err != nil {
		return false
	}
	request.Header.Set("User-Agent", "aih-netcompat/1")
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode < 500
}

func restartClashVerge() {
	command := exec.Command("taskkill.exe", "/IM", "clash-verge.exe", "/F")
	command.SysProcAttr = hiddenWindowAttr()
	_ = command.Run()
	time.Sleep(2 * time.Second)
	launchClashVerge()
}

// launchClashVerge 直接启动 GUI 且不等待。此前用 `cmd /c start` 启动，
// cmd 的引号解析与 Go 的参数转义不一致，导致 start 一直挂住，修复流程停死。
func launchClashVerge() {
	exe := filepath.Join(programFilesDir(), "Clash Verge", "clash-verge.exe")
	if _, err := os.Stat(exe); err != nil {
		log.Printf("[netcompat] Clash Verge executable not found: %s", exe)
		return
	}
	launch := exec.Command(exe)
	launch.Dir = filepath.Dir(exe)
	if err := launch.Start(); err != nil {
		log.Printf("[netcompat] restart Clash Verge failed: %v", err)
		return
	}
	_ = launch.Process.Release()
	log.Printf("[netcompat] Clash Verge launched")
}

// enableClashTunAdapter 启用（或重建）Wintun TUN 适配器。适配器被禁用时
// 整个系统网络会断（DNS 都无法解析），而且核心重启不会自动恢复该状态。
func enableClashTunAdapter() {
	script := `$a = Get-NetAdapter -ErrorAction SilentlyContinue | Where-Object { $_.InterfaceDescription -match 'Meta Tunnel|Wintun' } | Select-Object -First 1; ` +
		`if ($a) { if ($a.Status -eq 'Disabled') { Enable-NetAdapter -Name $a.Name -Confirm:$false -ErrorAction SilentlyContinue }; Write-Output ($a.Name + ':' + $a.Status) } else { Write-Output 'MISSING' }`
	output, err := runPowerShell(script)
	if err != nil {
		log.Printf("[netcompat] enable TUN adapter failed: %v (%s)", err, output)
		return
	}
	log.Printf("[netcompat] TUN adapter state: %s", output)
}

func restartPhysicalAdapter(interfaceName string) {
	// 适配器可能被恢复流程留在 Disabled；Restart-NetAdapter 对禁用网卡会阻塞。
	// 先 Enable 再 Restart，并依赖 runPowerShell 的超时兜底。
	// 真机观察到 Restart-NetAdapter 会偶发失败（PowerShell 退出码 1），失败后重试一次。
	quoted := powershellQuote(interfaceName)
	script := "Enable-NetAdapter -Name " + quoted + " -Confirm:$false -ErrorAction SilentlyContinue; " +
		"Start-Sleep -Milliseconds 500; " +
		"Restart-NetAdapter -Name " + quoted + " -Confirm:$false -ErrorAction SilentlyContinue"
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := runPowerShell(script); err == nil {
			break
		} else if attempt == 2 {
			log.Printf("[netcompat] restart adapter %q failed after retry: %v", interfaceName, err)
		} else {
			log.Printf("[netcompat] restart adapter %q failed, retrying: %v", interfaceName, err)
			time.Sleep(2 * time.Second)
		}
	}
	time.Sleep(5 * time.Second)
}

func cleanupAIHNetworkArtifacts() {
	for _, args := range [][]string{{"stop", "aihnetguard"}, {"delete", "aihnetguard"}} {
		command := exec.Command("sc.exe", args...)
		command.SysProcAttr = hiddenWindowAttr()
		if output, err := command.CombinedOutput(); err == nil {
			log.Printf("[netcompat] cleaned AIH network service: sc %s (%s)", strings.Join(args, " "), strings.TrimSpace(string(output)))
		}
	}
}

func runPowerShell(script string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", wintext.PowerShell(script))
	command.SysProcAttr = hiddenWindowAttr()
	output, err := command.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return strings.TrimSpace(wintext.Decode(output)), fmt.Errorf("powershell timeout")
	}
	return strings.TrimSpace(wintext.Decode(output)), err
}

func powershellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func programFilesDir() string {
	if value := strings.TrimSpace(os.Getenv("ProgramFiles")); value != "" {
		return value
	}
	return `C:\Program Files`
}

func clashVergeConfigDir() string {
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	if appData == "" {
		appData = filepath.Join(userHomeDir(), "AppData", "Roaming")
	}
	return filepath.Join(appData, "io.github.clash-verge-rev.clash-verge-rev")
}

func userHomeDir() string {
	if home := strings.TrimSpace(os.Getenv("USERPROFILE")); home != "" {
		return home
	}
	home, _ := os.UserHomeDir()
	return home
}

func latestClashCoreLog() (string, time.Time) {
	programData := strings.TrimSpace(os.Getenv("ProgramData"))
	if programData == "" {
		programData = `C:\ProgramData`
	}
	pattern := filepath.Join(programData, "clash-verge-service", "users", "*", "logs", "service_latest.log")
	matches, _ := filepath.Glob(pattern)
	var newest string
	var newestTime time.Time
	for _, candidate := range matches {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if info.ModTime().After(newestTime) {
			newest = candidate
			newestTime = info.ModTime()
		}
	}
	return newest, newestTime
}

func yamlHasTrue(path string, key string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	pattern := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(key) + `:\s*true\s*$`)
	return pattern.Match(raw)
}

func setYAMLBoolean(path string, key string, value bool) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	target := "false"
	if value {
		target = "true"
	}
	pattern := regexp.MustCompile(`(?m)^(\s*` + regexp.QuoteMeta(key) + `:\s*)(true|false)\s*$`)
	updated := pattern.ReplaceAllString(string(raw), "${1}"+target)
	if !strings.Contains(string(raw), key+":") {
		updated += "\n" + key + ": " + target + "\n"
	}
	if updated == string(raw) {
		return nil
	}
	return os.WriteFile(path, []byte(updated), 0o600)
}

func readTail(path string, limit int64) []byte {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil
	}
	size := info.Size()
	offset := size - limit
	if offset < 0 {
		offset = 0
	}
	if _, err := file.Seek(offset, 0); err != nil {
		return nil
	}
	buffer := make([]byte, size-offset)
	_, _ = file.Read(buffer)
	return buffer
}

func bytesContains(raw []byte, needle string) bool {
	return strings.Contains(string(raw), needle)
}

func hiddenWindowAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true}
}

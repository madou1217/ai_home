//go:build windows

package main

import (
	"bytes"
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Windows TUN 兼容守护。
//
// 背景：mihomo 在 Windows 上启用 TUN 后，历史 VPN/加速器残留的网络栈状态
// （Winsock/WFP/路由）会让它自己的 DIRECT/DNS 流量重新进入 TUN，日志出现
// "reject loopback connection" / "couldn't find ip"，随后系统断网。该状态
// 无法由用户态进程在不重启系统的前提下重载，但 AIH 可以：
//   - 启动时清理自己留下的 aihnetguard 服务，避免继续制造同类状态；
//   - 检测到已有 TUN 回环时，自动关闭 Clash TUN 并恢复系统代理，保证不断网。
//
// 不执行 netsh winsock/int ip reset，不重启系统，也不需要用户操作。
const (
	tunWatchdogInterval = 20 * time.Second
	tunWatchdogCooldown = 10 * time.Minute
	tunLogFreshWindow   = 3 * time.Minute
	tunLogTailBytes     = 256 << 10
)

var lastTunFallbackAt atomic.Int64

func startWindowsTunWatchdog(ctx context.Context) {
	log.Printf("[netcompat] Windows TUN watchdog started (interval=%s, cooldown=%s)", tunWatchdogInterval, tunWatchdogCooldown)
	cleanupAIHNetworkArtifacts()
	go func() {
		// 给 Clash/网络栈一点启动时间，避免开机竞争时误判。
		time.Sleep(45 * time.Second)
		ticker := time.NewTicker(tunWatchdogInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkClashTunLoop()
			}
		}
	}()
}

// cleanupAIHNetworkArtifacts 停用/删除 AIH 自己的旧网络服务，避免历史 WFP
// 状态继续影响第三方 TUN。只处理 aihnetguard，不碰其它 VPN/系统的驱动。
func cleanupAIHNetworkArtifacts() {
	for _, args := range [][]string{
		{"stop", "aihnetguard"},
		{"delete", "aihnetguard"},
	} {
		command := exec.Command("sc.exe", args...)
		command.SysProcAttr = hiddenWindowAttr()
		if output, err := command.CombinedOutput(); err == nil {
			log.Printf("[netcompat] cleaned AIH network service: sc %s (%s)", strings.Join(args, " "), strings.TrimSpace(string(output)))
		}
	}
}

func checkClashTunLoop() {
	configDir := clashVergeConfigDir()
	if configDir == "" {
		return
	}
	vergePath := filepath.Join(configDir, "verge.yaml")
	if !yamlHasTrue(vergePath, "enable_tun_mode") {
		return
	}
	logPath, modified := latestClashCoreLog()
	if logPath == "" || time.Since(modified) > tunLogFreshWindow {
		return
	}
	tail := readTail(logPath, tunLogTailBytes)
	if !bytes.Contains(tail, []byte("reject loopback connection")) &&
		!bytes.Contains(tail, []byte("Start TUN listening error")) {
		return
	}
	now := time.Now().UnixNano()
	previous := lastTunFallbackAt.Load()
	if previous != 0 && now-previous < int64(tunWatchdogCooldown) {
		return
	}
	lastTunFallbackAt.Store(now)
	log.Printf("[netcompat] Clash TUN loop detected in %s; disabling TUN and keeping system proxy", logPath)
	if err := setYAMLBoolean(vergePath, "enable_tun_mode", false); err != nil {
		log.Printf("[netcompat] disable TUN failed: %v", err)
		return
	}
	_ = setYAMLBoolean(vergePath, "enable_system_proxy", true)
	restartClashVerge()
}

func clashVergeConfigDir() string {
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	if appData == "" {
		appData = filepath.Join(userHomeDir(), "AppData", "Roaming")
	}
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "io.github.clash-verge-rev.clash-verge-rev")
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

func restartClashVerge() {
	command := exec.Command("taskkill.exe", "/IM", "clash-verge.exe", "/F")
	command.SysProcAttr = hiddenWindowAttr()
	_ = command.Run()
	time.Sleep(2 * time.Second)
	programFiles := strings.TrimSpace(os.Getenv("ProgramFiles"))
	if programFiles == "" {
		programFiles = `C:\Program Files`
	}
	exe := filepath.Join(programFiles, "Clash Verge", "clash-verge.exe")
	if _, err := os.Stat(exe); err != nil {
		log.Printf("[netcompat] Clash Verge executable not found: %s", exe)
		return
	}
	launch := exec.Command("cmd.exe", "/d", "/s", "/c", `start "" "`+exe+`"`)
	launch.SysProcAttr = hiddenWindowAttr()
	if err := launch.Run(); err != nil {
		log.Printf("[netcompat] restart Clash Verge failed: %v", err)
	}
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

func userHomeDir() string {
	if home := strings.TrimSpace(os.Getenv("USERPROFILE")); home != "" {
		return home
	}
	home, _ := os.UserHomeDir()
	return home
}

func hiddenWindowAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true}
}

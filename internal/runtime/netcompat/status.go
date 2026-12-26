// Package netcompat 维护 AIH 与宿主网络组件的兼容性守护。
//
// 当前只在 Windows 上提供 Clash/mihomo TUN 守护：检测到 mihomo 的 TUN 回环
// （reject loopback connection）时，自动修正 Clash 配置、重启核心，必要时重启
// 物理网卡。修复失败时只报告状态，不降级、不改用户的 TUN 设置；
// 全过程不重启系统、不需要用户执行命令。
package netcompat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const statusFileName = "windows-tun.json"

// Status 是 Windows TUN 守护的稳定状态契约（WebUI 与日志共用）。
type Status struct {
	Supported     bool   `json:"supported"`
	Platform      string `json:"platform"`
	State         string `json:"state"`
	Message       string `json:"message,omitempty"`
	InterfaceName string `json:"interfaceName,omitempty"`
	TUNEnabled    bool   `json:"tunEnabled"`
	Attempt       int    `json:"attempt,omitempty"`
	LastAction    string `json:"lastAction,omitempty"`
	LastActionAt  int64  `json:"lastActionAt,omitempty"`
	LastCheckAt   int64  `json:"lastCheckAt,omitempty"`
	UpdatedAt     int64  `json:"updatedAt,omitempty"`
}

// State 取值：
//
//	unknown     尚未探测（非 Windows 或守护未启动）
//	healthy     TUN 正常
//	detected    检测到回环，准备修复
//	repairing   正在修复（改配置/重启核心/重启网卡）
//	repaired    自动修复成功
//	failed      修复失败；保留用户的 TUN 设置，可通过「立即修复」重试
//	unsupported 当前平台不支持
func newUnsupportedStatus() Status {
	return Status{Supported: false, Platform: runtime.GOOS, State: "unsupported", Message: "当前平台没有 Windows TUN 兼容问题"}
}

// ReadStatus 读取最近一次写入的状态；文件缺失时返回 unknown。
func ReadStatus(aiHomeDir string) Status {
	if runtime.GOOS != "windows" {
		return newUnsupportedStatus()
	}
	fallback := Status{Supported: true, Platform: "windows", State: "unknown"}
	raw, err := os.ReadFile(statusPath(aiHomeDir))
	if err != nil || len(raw) == 0 {
		return fallback
	}
	var status Status
	if err := json.Unmarshal(raw, &status); err != nil {
		return fallback
	}
	status.Supported = true
	if status.Platform == "" {
		status.Platform = "windows"
	}
	if status.State == "" {
		status.State = "unknown"
	}
	return status
}

func writeStatus(aiHomeDir string, status Status) {
	if aiHomeDir == "" || runtime.GOOS != "windows" {
		return
	}
	directory := filepath.Join(aiHomeDir, "run", "netcompat")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return
	}
	status.Supported = true
	status.Platform = "windows"
	status.UpdatedAt = nowMillis()
	encoded, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		return
	}
	temporary := filepath.Join(directory, statusFileName+".tmp")
	if err := os.WriteFile(temporary, encoded, 0o600); err != nil {
		return
	}
	_ = os.Rename(temporary, statusPath(aiHomeDir))
}

func nowMillis() int64 {
	return time.Now().UnixMilli()
}

func statusPath(aiHomeDir string) string {
	return filepath.Join(aiHomeDir, "run", "netcompat", statusFileName)
}

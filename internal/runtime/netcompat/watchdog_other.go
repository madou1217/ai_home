//go:build !windows

package netcompat

import "context"

// Start 在非 Windows 平台没有需要处理的 Clash TUN 兼容问题。
func Start(context.Context, string) {}

// Repair 在非 Windows 平台直接返回 unsupported 状态。
func Repair(_ context.Context, aiHomeDir string) Status {
	status := newUnsupportedStatus()
	writeStatus(aiHomeDir, status)
	return status
}

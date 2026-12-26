//go:build !windows

package main

import "context"

// startWindowsTunWatchdog 只在 Windows 上启用；其它平台没有 Clash TUN/WFP
// 兼容问题，保持空实现。
func startWindowsTunWatchdog(context.Context) {}

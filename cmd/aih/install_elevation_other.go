//go:build !windows

package main

import "io"

// relaunchInstallElevated 只在 Windows 上需要提权安装；其它平台由安装脚本自行处理权限。
func relaunchInstallElevated(io.Writer) (handled bool, code int, err error) {
	return false, 0, nil
}

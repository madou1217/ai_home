//go:build !windows

package wintext

// ConfigureConsoleUTF8 在非 Windows 平台无需处理控制台代码页。
func ConfigureConsoleUTF8() {}

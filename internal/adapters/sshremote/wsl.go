package sshremote

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/sshhost"
)

const wslHostPrefix = "wsl://"

type remoteCommandFunc func(context.Context, string, int) (Result, error)

// parseWSLDistribution recognizes a logical WSL target. Its stable logical
// hostname is used for host-key pinning; the distro's current NAT address is
// resolved on the Windows jump host for each new SSH connection.
func parseWSLDistribution(host string) (string, bool, error) {
	trimmed := strings.TrimSpace(host)
	if len(trimmed) < len(wslHostPrefix) || !strings.EqualFold(trimmed[:len(wslHostPrefix)], wslHostPrefix) {
		return "", false, nil
	}
	distribution := strings.TrimSpace(trimmed[len(wslHostPrefix):])
	if distribution == "" || strings.ContainsAny(distribution, "\r\n\x00") {
		return "", true, newError(CodeInvalidConfig, "WSL 分发版名称无效", nil)
	}
	return distribution, true, nil
}

func wslAddressScript(distribution string) string {
	return "$ErrorActionPreference = 'Stop'\n" +
		"$aihDistribution = " + sshhost.PSQuote(distribution) + "\n" +
		"$aihAddresses = & wsl.exe -d $aihDistribution -e sh -lc 'hostname -I'\n" +
		"$aihWSLExitCode = $LASTEXITCODE\n" +
		"if ($null -ne $aihWSLExitCode -and $aihWSLExitCode -ne 0) { exit $aihWSLExitCode }\n" +
		"[Console]::Out.WriteLine(($aihAddresses -join ' '))\n" +
		"exit 0\n"
}

func resolveWSLAddress(ctx context.Context, run remoteCommandFunc, distribution string, port int) (string, error) {
	if strings.TrimSpace(distribution) == "" {
		return "", newError(CodeInvalidConfig, "WSL 分发版名称不能为空", nil)
	}
	command := sshhost.EncodePowerShellScript(wslAddressScript(distribution))
	result, err := run(ctx, command, 4096)
	if err != nil {
		return "", newError(CodeDialFailed, "无法通过 Windows 跳板解析 WSL 分发版地址", err)
	}
	if result.Code != 0 {
		message := strings.TrimSpace(string(result.Stderr))
		if message == "" {
			message = strings.TrimSpace(string(result.Stdout))
		}
		return "", newError(CodeDialFailed, fmt.Sprintf("Windows 无法启动 WSL 分发版 %q（退出码 %d）", distribution, result.Code), fmt.Errorf("%s", message))
	}
	addresses := strings.Fields(string(result.Stdout))
	// Prefer IPv4 in WSL NAT mode; mirrored networking may expose IPv6 only.
	for _, wantIPv4 := range []bool{true, false} {
		for _, candidate := range addresses {
			ip := net.ParseIP(strings.TrimSpace(candidate))
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if wantIPv4 && ip.To4() == nil {
				continue
			}
			if !wantIPv4 && ip.To4() != nil {
				continue
			}
			return net.JoinHostPort(ip.String(), strconv.Itoa(port)), nil
		}
	}
	return "", newError(CodeDialFailed, fmt.Sprintf("WSL 分发版 %q 未返回可用的非回环 IP 地址", distribution), nil)
}

package tuningress

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/madou1217/ai_home/internal/wintext"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// All destinations are fixed numeric literals. Ask the kernel which route
// wins (including policy / split routes); never ping, dial or resolve a name.
func selectedInterface(ctx context.Context, ip string, beforeStart bool) (*net.Interface, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		family := "-inet"
		if strings.Contains(ip, ":") {
			family = "-inet6"
		}
		out, err := exec.CommandContext(ctx, "/sbin/route", "-n", "get", family, ip).Output()
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(out), "\n") {
			key, value, _ := strings.Cut(line, ":")
			if strings.TrimSpace(key) == "interface" {
				return net.InterfaceByName(strings.TrimSpace(value))
			}
		}
	case "linux":
		out, err := exec.CommandContext(ctx, "ip", "-j", "route", "get", ip).Output()
		if err != nil {
			return nil, err
		}
		var routes []struct{ Dev string }
		if json.Unmarshal(out, &routes) == nil && len(routes) == 1 && routes[0].Dev != "" {
			return net.InterfaceByName(routes[0].Dev)
		}
	case "windows":
		// Windows tunnel interfaces need not have FlagPointToPoint. A virtual
		// adapter alone is not proof of a VPN; report it as unconfirmed.
		script := `$ErrorActionPreference='Stop'; $r=Find-NetRoute -RemoteIPAddress '` + ip + `' | Where-Object DestinationPrefix; ` +
			`$a=Get-NetAdapter -IncludeHidden -InterfaceIndex $r.InterfaceIndex; ` +
			`$a | Select-Object InterfaceIndex,HardwareInterface | ConvertTo-Json -Compress`
		out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", wintext.PowerShell(script)).Output()
		if err != nil {
			return nil, err
		}
		var adapter struct {
			InterfaceIndex    int
			HardwareInterface bool
		}
		if json.Unmarshal([]byte(wintext.Decode(out)), &adapter) == nil && adapter.InterfaceIndex > 0 {
			if beforeStart && !adapter.HardwareInterface {
				return nil, errors.New("当前出口不是已确认的硬件适配器")
			}
			return net.InterfaceByIndex(adapter.InterfaceIndex)
		}
	default:
		return nil, ErrUnsupportedPlatform
	}
	return nil, errors.New("系统未返回唯一有效的路由接口")
}

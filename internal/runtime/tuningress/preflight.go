package tuningress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"time"
)

// RouteSample is a local route lookup, not a connection or an exit-IP probe.
type RouteSample struct {
	Destination string `json:"destination"`
	Interface   string `json:"interface"`
}

// Preflight does not require privilege, create sockets to remote hosts or
// mutate routes. Inspect only the requested address families. A scoped default
// or an unrelated utun is not, by itself, evidence of a routing conflict.
func Preflight(ctx context.Context, options Options) ([]RouteSample, error) {
	s, err := options.settings()
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return preflight(ctx, s)
}

func preflight(ctx context.Context, s *settings) ([]RouteSample, error) {
	if !platformSupported() {
		return nil, ErrUnsupportedPlatform
	}
	if _, err := inspectInterfaces(s, false); err != nil {
		return nil, err
	}
	return inspectRoutes(ctx, s, "")
}

// inspectInterfaces checks the requested resources before launch. After launch
// require all requested addresses on one up interface, not merely a live PID.
func inspectInterfaces(s *settings, started bool) (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", fmt.Errorf("无法确认 TUN 接口状态: %w", err)
	}
	for _, iface := range interfaces {
		if s.interfaceName != "" {
			same := iface.Name == s.interfaceName || runtime.GOOS == "windows" && strings.EqualFold(iface.Name, s.interfaceName)
			if !started && same {
				return "", fmt.Errorf("TUN 接口名 %s 已占用；不会替换现有接口", iface.Name)
			}
			if started && !same {
				continue
			}
		}
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			return "", fmt.Errorf("无法确认接口 %s 地址: %w", iface.Name, err)
		}
		matched := 0
		for _, cidr := range s.addresses {
			want := netip.MustParsePrefix(cidr) // normalized by settings
			for _, addr := range addresses {
				live, err := netip.ParsePrefix(addr.String())
				if err != nil {
					return "", fmt.Errorf("无法判断接口 %s 的地址范围", iface.Name)
				}
				if !started && live.Overlaps(want) {
					return "", fmt.Errorf("TUN 地址 %s 与接口 %s 的地址范围重叠；请另选 --tun-address", cidr, iface.Name)
				}
				if live.Addr() == want.Addr() {
					matched++
					break
				}
			}
		}
		if started && matched == len(s.addresses) {
			return iface.Name, nil
		}
	}
	if started {
		return "", errors.New("尚未观察到同一活动接口持有全部 TUN 地址")
	}
	return "", nil
}

func inspectRoutes(ctx context.Context, s *settings, expected string) ([]RouteSample, error) {
	if !s.autoRoute {
		return nil, nil
	}
	var ipv4, ipv6 bool
	for _, cidr := range s.addresses {
		if netip.MustParsePrefix(cidr).Addr().Is4() {
			ipv4 = true
		} else {
			ipv6 = true
		}
	}
	var samples []string
	if ipv4 {
		// Cover both halves of a split IPv4 default.
		samples = append(samples, "1.1.1.1", "129.6.15.28")
	}
	if ipv6 {
		samples = append(samples, "2001:4860:4860::8888", "2606:4700:4700::1111")
	}
	var result []RouteSample
	for _, ip := range samples {
		iface, err := selectedInterface(ctx, ip, expected == "")
		if err != nil {
			return result, fmt.Errorf("无法确认 %s 的有效路由，未判定第三方接管: %w", ip, err)
		}
		result = append(result, RouteSample{Destination: ip, Interface: iface.Name})
		switch {
		case iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0:
			return result, fmt.Errorf("无法确认 %s 经 %s 的外部路由", ip, iface.Name)
		case expected != "" && expected != iface.Name:
			return result, fmt.Errorf("路由 %s 仍选用 %s，未选用 %s", ip, iface.Name, expected)
		case expected == "" && iface.Flags&net.FlagPointToPoint != 0:
			return result, fmt.Errorf("%s 当前选用点对点接口 %s，无法确认自动路由能否共存；不判定第三方归属，不覆盖已有路由。可用 --tun-no-auto-route 仅创建接口", ip, iface.Name)
		}
	}
	return result, nil
}

func (r *Runtime) awaitReady(ctx context.Context, s *settings) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var lastErr error
	for {
		select {
		case <-r.Done():
			return errors.Join(errors.New("TUN 内核在接口就绪前已退出，请检查内核日志"), r.Wait())
		case <-ctx.Done():
			return fmt.Errorf("TUN 启动未确认，将停止本次内核: %w", errors.Join(ctx.Err(), lastErr))
		case <-ticker.C:
			name, err := inspectInterfaces(s, true)
			if err == nil {
				_, err = inspectRoutes(ctx, s, name)
			}
			if err == nil && r.Running() && ctx.Err() == nil {
				return nil
			}
			lastErr = err
		}
	}
}

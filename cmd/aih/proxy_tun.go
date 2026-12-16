package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/systemproxy"
	"github.com/madou1217/ai_home/internal/runtime/tuningress"
)

func tunScope(autoRoute bool) string {
	const limits = "DNS 直连，HTTP 上游不承载非 DNS UDP。未验证流量或出口。"
	if !autoRoute {
		return "仅创建接口，不配置自动路由，不检查路由样本。" + limits
	}
	return "路由检查仅覆盖所选地址族的样本。" + limits
}

// preflight runs before SSH, management-key-file, lease acquisition,
// listeners or publication. No credential or bound endpoint exists yet.
func (t *serveTakeover) preflight(ctx context.Context, runtime commandRuntime, options proxyServeOptions) error {
	dry := options.tunDryRun || options.systemDryRun
	port := options.httpPort
	if port == 0 {
		port = 6152
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	plan := map[string]any{"dryRun": true, "exampleAddress": address, "listening": false, "systemProxy": false, "tunStarted": false}
	var checks []error
	var systemPlan systemproxy.Result
	if options.system {
		var err error
		systemPlan, err = t.planSystemProxy(ctx, port, options.systemService, options.systemForce)
		if err != nil {
			checks = append(checks, err)
		} else {
			plan["systemPlan"] = systemPlan
		}
	}
	if options.tun {
		example := url.URL{Scheme: "http", Host: address}
		if !options.anonymous {
			example.User = url.UserPassword("preview", "preview")
		}
		tun, err := tunConfig(runtime, options, example.String(), options.anonymous)
		if err == nil {
			err = tuningress.Check(ctx, tun)
		}
		var routes []tuningress.RouteSample
		if err == nil {
			routes, err = tuningress.Preflight(ctx, tun)
		}
		if err != nil {
			checks = append(checks, fmt.Errorf("TUN 预检失败: %w", err))
		}
		if !dry {
			checks = append(checks, tuningress.RequirePrivilege())
		}
		plan["privileged"], plan["autoRoute"] = tuningress.Privileged(), !options.tunNoAutoRoute
		plan["routeSamples"], plan["scope"] = routes, tunScope(!options.tunNoAutoRoute)
		if !options.tunNoAutoRoute {
			base := options.server
			if base == "" {
				base = resolveManagementBaseURL(runtime)
			}
			if u, parseErr := url.Parse(base); options.ssh != "" || parseErr != nil || (!net.ParseIP(u.Hostname()).IsLoopback() && !strings.EqualFold(u.Hostname(), "localhost")) {
				const warning = "未验证远端管理或 SSH 重连路径是否绕过 TUN，自动路由可能导致回流。"
				plan["warning"] = warning
				_, _ = fmt.Fprintln(runtime.stderr, "[aih]", warning)
			}
		}
	}
	err := errors.Join(checks...)
	if !dry {
		return err
	}
	if options.json {
		plan["ok"] = err == nil
		if err != nil {
			plan["error"] = err.Error()
		}
		return errors.Join(err, json.NewEncoder(runtime.stdout).Encode(plan))
	}
	_, _ = fmt.Fprintf(runtime.stdout, "[aih] dry-run：示例入口 %s（端口未分配），未取租约、监听或更改系统。\n", address)
	if options.tun {
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] TUN autoRoute=%v privileged=%v 路由样本=%v。%s\n", plan["autoRoute"], plan["privileged"], plan["routeSamples"], plan["scope"])
	}
	if err == nil {
		writeSystemProxyActions(runtime, systemPlan)
		_, _ = fmt.Fprintln(runtime.stdout, "[aih] 本地预检通过；实际启动仍需满足权限与现场条件。")
	}
	return err
}

func tunConfig(runtime commandRuntime, options proxyServeOptions, rawURL string, anonymous bool) (tuningress.Options, error) {
	var cfg tuningress.Options
	upstream, err := url.Parse(rawURL)
	if err != nil || upstream.Scheme != "http" || upstream.Hostname() == "" {
		return cfg, errors.New("TUN 需要有效的本机 HTTP 入口")
	}
	cfg.UpstreamHost = upstream.Hostname()
	cfg.UpstreamPort, err = strconv.Atoi(upstream.Port())
	if err != nil || cfg.UpstreamPort <= 0 || cfg.UpstreamPort > 65535 {
		return cfg, errors.New("TUN 上游端口无效")
	}
	if upstream.User != nil {
		cfg.UpstreamUsername = upstream.User.Username()
		cfg.UpstreamPassword, _ = upstream.User.Password()
		if cfg.UpstreamUsername == "" || cfg.UpstreamPassword == "" {
			return cfg, tuningress.ErrInvalidCredentials
		}
	} else if !anonymous || !options.anonymous {
		return cfg, errors.New("TUN 非匿名入口缺少完整凭据")
	}
	cfg.SingBoxPath = strings.TrimSpace(options.tunSingBox)
	if cfg.SingBoxPath == "" {
		cfg.SingBoxPath, err = tuningress.DiscoverBinary()
		if err != nil {
			return cfg, err
		}
	}
	cfg.InterfaceName = strings.TrimSpace(options.tunInterface)
	if options.tunAddresses != "" {
		cfg.Addresses = strings.Split(options.tunAddresses, ",")
	}
	cfg.MTU, cfg.Stack = options.tunMTU, options.tunStack
	cfg.AutoRoute, cfg.StrictRoute = !options.tunNoAutoRoute, options.tunStrictRoute
	cfg.DirectDNSServer = options.tunDNS
	cfg.LogFile = strings.TrimSpace(options.tunLogFile)
	if cfg.LogFile == "" {
		home, err := resolveAIHomeDir(runtime)
		if err != nil {
			return cfg, err
		}
		cfg.LogFile = filepath.Join(home, "logs", "proxy-tun.log")
	}
	return cfg, nil
}

// Recheck the actual lease URL (including any port fallback) on each rebuild.
func startTUN(ctx context.Context, runtime commandRuntime, lease *serveLease, options proxyServeOptions) (func(), <-chan struct{}, error) {
	t, _ := ctx.Value(takeoverContextKey{}).(*serveTakeover)
	if !options.tun || options.tunDryRun || options.systemDryRun || t == nil || t.cleanupErr != nil {
		return nil, nil, tuningress.ErrStartDisabled
	}
	cfg, err := tunConfig(runtime, options, lease.httpURL, lease.anonymous)
	if err != nil {
		return nil, nil, err
	}
	if err := tuningress.Check(ctx, cfg); err != nil {
		return nil, nil, fmt.Errorf("TUN 配置校验失败: %w", err)
	}
	cfg.AllowStart = true
	child, err := tuningress.Start(ctx, cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("TUN 启动失败（内核日志 %s）: %w", cfg.LogFile, err)
	}
	_, _ = fmt.Fprintf(runtime.stderr, "[aih] TUN 接口已确认：pid=%d autoRoute=%v。%s\n", child.PID(), cfg.AutoRoute, tunScope(cfg.AutoRoute))
	return func() {
		if err := child.Close(); err != nil {
			t.cleanupFailed(fmt.Errorf("TUN 停止失败: %w", err))
		}
	}, child.Done(), nil
}

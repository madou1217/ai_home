package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
	"github.com/madou1217/ai_home/internal/runtime/proxytransport"
)

// runProxyCommand 把远端 AIH 出口租约变成本机代理入口。
//
// 传输层（SSH/未来 connector）与出口层分开；本命令只负责租约、本地入口和
// 可选的系统代理写入，不自动修改系统配置，除非显式 --system。
func runProxyCommand(ctx context.Context, arguments []string, runtime commandRuntime) error {
	if len(arguments) == 0 {
		if canRunOFWorkbench(runtime) {
			return runProxyPool(ctx, nil, runtime)
		}
		writeProxyCommandUsage(runtime)
		return nil
	}
	if arguments[0] == "help" || arguments[0] == "--help" || arguments[0] == "-h" {
		writeProxyCommandUsage(runtime)
		return nil
	}
	if arguments[0] == "ls" || arguments[0] == "list" {
		return runProxyPool(ctx, arguments[1:], runtime)
	}
	if arguments[0] == "service" {
		// The service installer rebuilds argv. Never drop a dry-run or
		// silently substitute default takeover settings on the next login.
		if len(arguments) > 1 {
			action := strings.TrimSpace(arguments[1])
			if action == "install" || action == "uninstall" || action == "status" {
				options, err := parseProxyServeOptions(arguments[2:])
				if err != nil {
					return err
				}
				if options.appEntry {
					return errors.New("临时应用入口不能安装为服务")
				}
				if options.tunDryRun || options.systemDryRun {
					return errors.New("proxy service 不支持 dry-run；请使用 aih proxy serve 预检，未执行服务操作")
				}
				if action == "install" && (options.tun || options.system) {
					if !options.anonymous || options.httpPortSet || options.socksPortSet || options.tunAddresses != "" || options.tunSingBox != "" || options.tunLogFile != "" {
						return errors.New("proxy service 无法保留自定义接管地址、内核、日志、端口或认证方式；请使用 aih proxy serve，未安装服务")
					}
					var takeover serveTakeover
					if err := takeover.preflight(ctx, runtime, options); err != nil {
						return fmt.Errorf("接管预检失败，未安装服务: %w", err)
					}
				}
			}
		}
		return runProxyServiceCommand(ctx, arguments[1:], runtime)
	}
	if arguments[0] == "pool" {
		return runProxyPool(ctx, arguments[1:], runtime)
	}
	if arguments[0] == "regions" {
		return runProxyRegions(ctx, arguments[1:], runtime)
	}
	if arguments[0] != "serve" {
		return errors.New("用法: aih proxy serve [...]、aih proxy service <install|uninstall|status>、aih proxy pool 或 aih proxy regions")
	}
	return runProxyServe(arguments[1:], runtime)
}

func writeProxyCommandUsage(runtime commandRuntime) {
	helpOut, helpDone := ofHelpOutput(runtime.stdout)
	defer helpDone()
	runtime.stdout = helpOut
	_, _ = fmt.Fprintln(runtime.stdout, "用法: aih proxy serve [--selector auto|pool|ssh:<id>|节点ID|地区范围 us,sg / lax / exclude:cn] [--server URL | --ssh <connectionId> | --peer <connectionId> | --fabric <nodeId>] [--fabric-path <pathId>] [--allow-relay] [--no-socks] [--system --system-service <name>] [--system-dry-run] [--tun [--tun-dry-run]] [--json]")
	_, _ = fmt.Fprintln(runtime.stdout, "")
	_, _ = fmt.Fprintln(runtime.stdout, "通过远端 AIH Server 的代理租约，在当前主机建立 loopback HTTP 与 SOCKS5 代理入口。")
	_, _ = fmt.Fprintln(runtime.stdout, "需要 AIH_SERVER_MANAGEMENT_KEY；--server 直达管理面，--ssh 自动建立本地转发。")
	_, _ = fmt.Fprintln(runtime.stdout, "--peer 在远端 AIH 上启动代理入口并经 SSH 转发到本机，不需要远端管理密钥；--peer-via 可指定跳板。")
	_, _ = fmt.Fprintln(runtime.stdout, "--fabric 经 Network Fabric proxy-borrow mTLS 服务借用已信任节点的代理出口，无需远端管理密钥或 shell。")
	_, _ = fmt.Fprintln(runtime.stdout, "--system 显式写入系统 HTTP/HTTPS 代理，退出时恢复；macOS 必须指定 --system-service。")
	_, _ = fmt.Fprintln(runtime.stdout, "--tun 需要管理员权限；--tun-no-auto-route 仅创建接口。DNS 直连，HTTP 上游不承载非 DNS UDP。")
	_, _ = fmt.Fprintln(runtime.stdout, "--tun-dry-run / --system-dry-run 仅做本地预检；不取租约、不监听、不改系统，不能混用真实接管。")
	_, _ = fmt.Fprintln(runtime.stdout, proxyPoolUsage+" 查看节点和所有所属池（只读）。")
	_, _ = fmt.Fprintln(runtime.stdout, "aih proxy regions [--all] [--json] 查看 2 字国家码 / 3 字城市码及中文名。")
	_, _ = fmt.Fprintln(runtime.stdout, "命令持续运行，Ctrl+C 释放租约；不会修改系统代理，除非指定 --system。")
}

type proxyServeOptions struct {
	selector          string
	server            string
	ssh               string
	sshVia            string
	sshRemote         string
	listen            string
	peer              string
	peerVia           string
	peerAih           string
	fabric            string
	fabricPath        string
	allowRelay        bool
	noSocks           bool
	httpPort          int
	socksPort         int
	anonymous         bool
	command           bool
	privateHTTP       bool // only for a single child command, never a published endpoint
	httpPortSet       bool
	socksPortSet      bool
	system            bool
	systemService     string
	systemDryRun      bool
	systemForce       bool
	renewInterval     time.Duration
	managementKeyFile string

	tun            bool
	tunInterface   string
	tunAddresses   string
	tunMTU         int
	tunNoAutoRoute bool
	tunStrictRoute bool
	tunStack       string
	tunDNS         string
	tunSingBox     string
	tunLogFile     string
	tunDryRun      bool

	// exitOnStdinEOF 只供 --peer 的远端子进程使用：控制连接关闭时优雅退出并释放租约。
	exitOnStdinEOF bool
	// exitWithParent 由 launchd/systemd 的包装器追加：监督进程消失时优雅退出。
	exitWithParent bool
	appEntry       bool
	// persistentEntry keeps a server-owned entry alive without an app-desk
	// consumer row (the fingerprint browser owns it).
	persistentEntry bool
	json            bool
	// inPlace reports whether this entry can swap its upstream without
	// rebinding listeners. When false, recovery falls back to a full rebuild.
	inPlace bool
}

func parseProxyServeOptions(args []string) (proxyServeOptions, error) {
	options := proxyServeOptions{selector: "auto", sshRemote: proxytransport.DefaultRemoteAddress, listen: proxytransport.DefaultListenAddress, peerAih: "aih", renewInterval: time.Minute, tunMTU: 9000, tunStack: "system", tunDNS: "223.5.5.5", httpPort: 6152, socksPort: 6153, anonymous: true}
	flags := flag.NewFlagSet("proxy serve", flag.ContinueOnError)
	ofFlagUsage(flags, "")
	flags.SetOutput(os.Stderr)
	flags.StringVar(&options.selector, "selector", "auto", "代理选择器：auto、pool、ssh:<connectionId>、节点 ID，或地区范围 us,sg / lax / exclude:cn")
	flags.StringVar(&options.server, "server", "", "远端 AIH Server 管理面地址；缺省读取 AIH_SERVER_BASE_URL")
	flags.StringVar(&options.ssh, "ssh", "", "用已保存的 SSH 连接建立本地转发（连接 ID）")
	flags.StringVar(&options.sshVia, "ssh-via", "", "可选的 SSH 跳板连接 ID（复用现有 mesh 链路）")
	flags.StringVar(&options.sshRemote, "ssh-remote-address", proxytransport.DefaultRemoteAddress, "SSH 远端 AIH 管理面 loopback 地址")
	flags.StringVar(&options.listen, "listen", proxytransport.DefaultListenAddress, "SSH 本地转发监听地址（仅 loopback）")
	flags.StringVar(&options.peer, "peer", "", "在远端 AIH 上启动代理入口并经 SSH 转发到本机（SSH 连接 ID）")
	flags.StringVar(&options.peerVia, "peer-via", "", "--peer 的可选 SSH 跳板连接 ID（复用现有 mesh 链路）")
	flags.StringVar(&options.peerAih, "peer-aih", "aih", "远端 aih 可执行文件路径（Windows 可传绝对路径）")
	flags.StringVar(&options.fabric, "fabric", "", "通过 Network Fabric proxy-borrow mTLS 服务借用目标节点代理出口（目标 NodeID）")
	flags.StringVar(&options.fabricPath, "fabric-path", "", "--fabric 可选的显式路径 ID（多个用逗号分隔）")
	flags.BoolVar(&options.allowRelay, "allow-relay", false, "--fabric 允许在直连不可用时回退 peer-relay")
	flags.BoolVar(&options.noSocks, "no-socks", false, "不启动本地 SOCKS5 入口，只提供 HTTP 代理")
	flags.IntVar(&options.httpPort, "http-port", 6152, "本机 HTTP 代理端口；空闲时默认 6152，被占用则回退随机端口")
	flags.IntVar(&options.socksPort, "socks-port", 6153, "本机 SOCKS5 代理端口；空闲时默认 6153，被占用则回退随机端口")
	flags.BoolVar(&options.anonymous, "anonymous", true, "loopback 入口不要求代理凭据（隐藏 aih:password）；false 时恢复 Basic 认证")
	flags.BoolVar(&options.system, "system", false, "把入口写入系统 HTTP/HTTPS 代理，退出时恢复")
	flags.StringVar(&options.systemService, "system-service", "", "系统网络服务名（macOS 必填，例如 Wi-Fi）")
	flags.BoolVar(&options.systemDryRun, "system-dry-run", false, "只打印系统代理动作，不实际修改")
	flags.BoolVar(&options.systemForce, "system-force", false, "仅允许接管可恢复的已有 HTTP/HTTPS 代理（默认不抢占）")
	flags.DurationVar(&options.renewInterval, "renew-interval", time.Minute, "租约续期间隔（默认 1m，用于及时发现 Server 重启）；0 表示关闭续期")
	flags.StringVar(&options.managementKeyFile, "management-key-file", "", "从 0600 文件读取 Management Key（服务模式使用）")
	flags.BoolVar(&options.tun, "tun", false, "显式创建本地 TUN 并接管系统流量（需要 root/管理员）")
	flags.StringVar(&options.tunInterface, "tun-interface", "", "TUN 接口名；空值由 sing-box 选择")
	flags.StringVar(&options.tunAddresses, "tun-address", "", "TUN 地址 CIDR，逗号分隔；空值使用 172.19.0.1/30")
	flags.IntVar(&options.tunMTU, "tun-mtu", 9000, "TUN MTU")
	flags.BoolVar(&options.tunNoAutoRoute, "tun-no-auto-route", false, "不安装 TUN 路由（只创建接口，不接管流量）")
	flags.BoolVar(&options.tunStrictRoute, "tun-strict-route", false, "启用 sing-box strict_route")
	flags.StringVar(&options.tunStack, "tun-stack", "system", "TUN 栈：system/gvisor/mixed")
	flags.StringVar(&options.tunDNS, "tun-dns", "223.5.5.5", "TUN 直连 DNS 服务器 IP")
	flags.StringVar(&options.tunSingBox, "tun-singbox", "", "sing-box 内核路径；空值自动发现")
	flags.StringVar(&options.tunLogFile, "tun-log-file", "", "TUN 内核日志路径；空值使用 <aiHome>/logs/proxy-tun.log")
	flags.BoolVar(&options.tunDryRun, "tun-dry-run", false, "只校验配置与本地接口/路由，不取租约、不监听、不改路由")
	flags.BoolVar(&options.exitOnStdinEOF, "exit-on-stdin-eof", false, "stdin 关闭时退出（--peer 远端子进程使用）")
	flags.BoolVar(&options.json, "json", false, "以 JSON 输出入口信息")
	// launchd/systemd 的 autostart 会追加该监督器参数：包装器被 SIGKILL 时
	// 子进程要自行发现父进程已消失，走与 Ctrl+C 相同的优雅退出路径。
	flags.BoolVar(&options.appEntry, "app-entry", false, "应用看台专用的临时匿名入口")
	flags.BoolVar(&options.persistentEntry, "persistent-entry", false, "入口由长驻服务持有，不因缺少应用看台消费者而退出")
	flags.BoolVar(&options.exitWithParent, "exit-with-parent", false, "父监督进程退出后优雅关闭并释放租约")
	if err := flags.Parse(args); err != nil {
		return options, err
	}
	flags.Visit(func(item *flag.Flag) {
		switch item.Name {
		case "http-port":
			options.httpPortSet = true
		case "socks-port":
			options.socksPortSet = true
		}
	})
	if flags.NArg() != 0 {
		return options, errors.New("proxy serve 不接受位置参数")
	}
	options.selector = strings.TrimSpace(options.selector)
	options.server = strings.TrimSpace(options.server)
	options.ssh = strings.TrimSpace(options.ssh)
	options.sshVia = strings.TrimSpace(options.sshVia)
	options.sshRemote = strings.TrimSpace(options.sshRemote)
	options.listen = strings.TrimSpace(options.listen)
	options.peer = strings.TrimSpace(options.peer)
	options.peerVia = strings.TrimSpace(options.peerVia)
	options.peerAih = strings.TrimSpace(options.peerAih)
	options.fabric = strings.TrimSpace(options.fabric)
	options.fabricPath = strings.TrimSpace(options.fabricPath)
	options.systemService = strings.TrimSpace(options.systemService)
	if options.httpPort < 0 || options.httpPort > 65535 {
		return options, errors.New("--http-port 必须在 0-65535")
	}
	if options.socksPort < 0 || options.socksPort > 65535 {
		return options, errors.New("--socks-port 必须在 0-65535")
	}
	if !options.noSocks && options.httpPort > 0 && options.socksPort > 0 && options.httpPort == options.socksPort {
		return options, errors.New("--http-port 与 --socks-port 不能相同")
	}
	options.managementKeyFile = strings.TrimSpace(options.managementKeyFile)
	if options.selector == "" || strings.ContainsAny(options.selector, "\r\n\x00") {
		return options, errors.New("--selector 无效")
	}
	if _, _, scopeErr := proxyregion.Parse(options.selector); scopeErr != nil {
		return options, fmt.Errorf("--selector 地区范围无效: %w", scopeErr)
	}
	if countNonEmpty(options.server, options.ssh, options.peer, options.fabric) > 1 {
		return options, errors.New("--server、--ssh、--peer 与 --fabric 只能选择一个")
	}
	if options.fabric != "" && !network.ValidNodeID(network.NodeID(options.fabric)) {
		return options, errors.New("--fabric 必须是有效的 NodeID（aih:n1:...）")
	}
	if (options.fabricPath != "" || options.allowRelay) && options.fabric == "" {
		return options, errors.New("--fabric-path 与 --allow-relay 需要配合 --fabric 使用")
	}
	if options.fabric != "" && (options.system || options.tun || options.systemService != "" || options.systemDryRun || options.systemForce || options.tunDryRun) {
		return options, errors.New("--fabric 仅建立 loopback 入口，不支持在本机执行 --system/--tun")
	}
	if options.server != "" {
		parsed, err := url.Parse(options.server)
		if err != nil || parsed == nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return options, errors.New("--server 必须是有效的 HTTP(S) 管理面地址")
		}
	}
	if options.peerVia != "" && options.peer == "" {
		return options, errors.New("--peer-via 需要配合 --peer 使用")
	}
	if options.peerAih == "" {
		return options, errors.New("--peer-aih 不能为空")
	}
	if options.peer == "" && options.peerAih != "aih" {
		return options, errors.New("--peer-aih 需要配合 --peer 使用")
	}
	if options.peer != "" && options.sshVia != "" {
		return options, errors.New("--ssh-via 不适用于 --peer；请使用 --peer-via")
	}
	if options.peer != "" && options.sshRemote != proxytransport.DefaultRemoteAddress {
		return options, errors.New("--ssh-remote-address 不适用于 --peer")
	}
	if options.peer != "" && (options.system || options.tun || options.systemService != "" || options.systemDryRun || options.systemForce || options.tunDryRun) {
		return options, errors.New("--peer 只转发远端入口，不支持在本机执行 --system/--tun")
	}
	if options.peer == "" && options.ssh == "" && (options.sshVia != "" || options.sshRemote != proxytransport.DefaultRemoteAddress || options.listen != proxytransport.DefaultListenAddress) {
		return options, errors.New("--ssh-via/--ssh-remote-address/--listen 需要配合 --ssh 或 --peer 使用")
	}
	if options.systemDryRun && !options.system {
		return options, errors.New("--system-dry-run 需要配合 --system 使用")
	}
	if options.systemForce && !options.system {
		return options, errors.New("--system-force 需要配合 --system 使用")
	}
	if options.systemService != "" && !options.system {
		return options, errors.New("--system-service 需要配合 --system 使用")
	}
	if options.renewInterval < 0 {
		return options, errors.New("--renew-interval 不能为负数")
	}
	if options.tunDryRun && !options.tun {
		return options, errors.New("--tun-dry-run 需要配合 --tun 使用")
	}
	if options.system && options.tun && options.tunDryRun != options.systemDryRun {
		return options, errors.New("不能混用 dry-run 和真实接管；请同时指定 --tun-dry-run 和 --system-dry-run 或分别预检")
	}
	if options.tunNoAutoRoute && options.tunStrictRoute {
		return options, errors.New("--tun-strict-route 需要自动路由，不能与 --tun-no-auto-route 同用")
	}
	if !options.tun && (options.tunInterface != "" || options.tunAddresses != "" || options.tunSingBox != "" || options.tunLogFile != "" || options.tunNoAutoRoute || options.tunStrictRoute || options.tunStack != "system" || options.tunDNS != "223.5.5.5" || options.tunMTU != 9000) {
		return options, errors.New("TUN 相关参数需要配合 --tun 使用")
	}
	return options, nil
}

func countNonEmpty(values ...string) int {
	count := 0
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			count++
		}
	}
	return count
}

func runProxyServe(args []string, runtime commandRuntime) (err error) {
	options, err := parseProxyServeOptions(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if options.appEntry && (!options.json || !options.noSocks || !options.anonymous || options.tun || options.system || options.exitWithParent || options.peer != "" || options.fabric != "" || options.ssh != "" || options.server == "") {
		return errors.New("临时应用入口仅支持管理面匿名 HTTP 代理")
	}
	var takeover serveTakeover
	// A dry run must not enter the lease/SSH/listener/publication lifecycle.
	if options.tun || options.system {
		if err := takeover.preflight(context.Background(), runtime, options); err != nil || options.tunDryRun || options.systemDryRun {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if options.tun || options.system {
		takeover.cancel = stop
		ctx = context.WithValue(ctx, takeoverContextKey{}, &takeover)
		defer func() {
			if takeover.cleanupErr != nil {
				err = errors.Join(err, takeover.cleanupErr)
			}
		}()
	}
	if options.exitWithParent {
		// 包装器被杀时它无法转发信号；由子进程自己发现父进程消失。
		go watchParentProcess(ctx, os.Getppid(), stop)
	}
	if options.exitOnStdinEOF {
		// 对等模式：stdin 来自 SSH 会话；控制连接断开时读端 EOF，按 Ctrl+C 同一路径
		// 取消 ctx，让 defer 释放远端租约并关闭入口，不依赖平台信号。
		go func() {
			buffer := make([]byte, 256)
			for {
				if _, readErr := runtime.stdin.Read(buffer); readErr != nil {
					stop()
					return
				}
			}
		}()
	}
	if options.managementKeyFile != "" {
		key, keyErr := readManagementKeyFile(options.managementKeyFile)
		if keyErr != nil {
			return keyErr
		}
		original := runtime.lookupEnv
		runtime.lookupEnv = func(envKey string) (string, bool) {
			if envKey == "AIH_SERVER_MANAGEMENT_KEY" {
				return key, true
			}
			return original(envKey)
		}
	}
	if options.peer != "" {
		return runProxyServePeer(ctx, options, runtime)
	}
	if options.fabric != "" {
		return runProxyServeFabric(ctx, options, runtime)
	}

	var transport proxytransport.Transport
	base := options.server
	if options.ssh != "" {
		transport, err = openSSHTransport(ctx, runtime, options.ssh, options.listen, options.sshRemote, options.sshVia)
		if err != nil {
			return err
		}
		defer func() { _ = transport.Close() }()
		base = transport.BaseURL()
	}
	if base != "" {
		original := runtime.lookupEnv
		runtime.lookupEnv = func(key string) (string, bool) {
			if key == "AIH_SERVER_BASE_URL" {
				return base, true
			}
			return original(key)
		}
	}
	options.selector, err = managementproxy.StableSelector(ctx, options.selector, managementproxy.Config{
		BaseURL: resolveManagementBaseURL(runtime), ManagementKey: readEnv(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY"), HTTPClient: runtime.managementAPI,
	})
	if err != nil {
		return err
	}
	homeDir, _ := resolveAIHomeDir(runtime)
	inPlace := proxyInPlaceAvailable(options)
	options.inPlace = inPlace
	publishResident := options.exitWithParent || options.httpPort == 6152
	controlHub := newProxyControlHub(inPlace)

	unit, err := newServeEntryUnit(ctx, runtime, options)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := unit.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	lease := unit.lease
	tunDone := unit.tunDone
	// The child may have exited while --system was being applied.
	select {
	case <-tunDone:
		return errors.New("TUN 内核在入口发布前已退出，将关闭入口")
	default:
	}
	// Rebuilds must reuse the actual bound ports (including an anonymous
	// OS-assigned port), never fall back to a new address behind clients.
	if err := options.pinListeners(lease); err != nil {
		return err
	}
	var statusMu sync.Mutex
	leaseActive := lease.leaseID() != ""
	lastRenewAt := time.Now().UnixMilli()
	lastErr := ""
	reconnects := 0
	statusFor := func() proxycontrol.Status {
		statusMu.Lock()
		active := leaseActive
		renewAt := lastRenewAt
		errText := lastErr
		reconn := reconnects
		cur := lease
		statusMu.Unlock()
		leaseName := cur.leaseName()
		country, cityCode := proxyregion.ParseNodeLabel(leaseName)
		return proxycontrol.Status{
			Running:       true,
			Selector:      options.selector,
			PID:           os.Getpid(),
			HTTPURL:       cur.httpURL,
			SOCKS5URL:     cur.socksURL,
			LeaseName:     leaseName,
			Region:        proxyregion.RegionLabel(country, cityCode),
			LeaseActive:   active,
			InPlace:       inPlace,
			LastRenewAtMs: renewAt,
			LastError:     errText,
			Reconnects:    reconn,
		}
	}
	publishStatus := func() { controlHub.setStatus(statusFor()) }
	publishStatus()
	// Publish the control channel before reporting ready. A temporary entry
	// never claims the resident control file, even on a restored default port.
	if options.appEntry || publishResident {
		server := proxycontrol.Server{Status: controlHub.snapshot, Renew: func(c context.Context) (proxycontrol.Status, error) { return controlHub.request(c, "renew") }}
		if options.appEntry {
			server.StopApp = stop
		} else if inPlace {
			// Anonymous non-TUN services reuse one stable ingress for HTTP, SOCKS
			// and system takeover. A rebuilding or external listener cannot be fenced.
			server.ReserveIdle = lease.ingress.ReserveIdle
		}
		cleanup, controlErr := server.Start(homeDir)
		if controlErr != nil {
			if options.appEntry {
				return controlErr
			}
			_, _ = fmt.Fprintf(runtime.stderr, "[aih] 代理控制通道不可用: %v\n", controlErr)
		} else {
			defer cleanup()
		}
	}
	if options.appEntry {
		if options.persistentEntry {
			if pid := proxyOwnerPID(); pid > 0 {
				go watchOwnerProcess(ctx, pid, stop)
			}
		} else {
			go watchAppConsumers(ctx, homeDir, stop)
		}
	}
	if options.json {
		encoded, marshalErr := json.MarshalIndent(map[string]any{
			"ok":            true,
			"httpUrl":       lease.httpURL,
			"socks5Url":     lease.socksURL,
			"name":          lease.leaseName(),
			"selector":      options.selector,
			"systemProxy":   unit.restoreSystem != nil,
			"tunStarted":    unit.tunDone != nil,
			"tunAutoRoute":  unit.tunDone != nil && !options.tunNoAutoRoute,
			"systemService": options.systemService,
		}, "", "  ")
		if marshalErr != nil {
			return marshalErr
		}
		_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
	} else {
		writeServeEntrySummary(runtime, options, lease)
	}
	var watcherCancel context.CancelFunc
	startWatchers := func(current *serveLease) {
		if watcherCancel != nil {
			watcherCancel()
		}
		watcherCtx, cancel := context.WithCancel(ctx)
		watcherCancel = cancel
		current.setStateChangeHandler(func(active bool, name string) {
			statusMu.Lock()
			leaseActive = active
			if active {
				lastErr = ""
				lastRenewAt = time.Now().UnixMilli()
			}
			statusMu.Unlock()
			publishStatus()
			if active && !options.json && name != "" {
				if !renderProxyEntryHUD(runtime, options, current) {
					_, _ = fmt.Fprintf(runtime.stderr, "[aih] 按需激活代理出口：%s（空闲将自动释放内核）。\n", name)
				}
			}
		})
		if idleTimeout := proxyLeaseIdleTimeout(); current.inPlace && idleTimeout > 0 {
			go current.watchIdle(watcherCtx, idleTimeout, func() {
				if !options.json {
					_, _ = fmt.Fprintf(runtime.stderr, "[aih] 代理入口空闲满 %s，已自动释放上游内核租约（端口保持监听，下次请求自动恢复）。\n", idleTimeout)
				}
			})
		}
		if options.renewInterval > 0 {
			go current.keepAlive(watcherCtx, options.renewInterval, current.reportLoss)
		}
	}
	stopWatchers := func() {
		if watcherCancel != nil {
			watcherCancel()
			watcherCancel = nil
		}
	}
	defer stopWatchers()
	startWatchers(lease)

	// LeaseWorking already owns selection and probing. Going through a second
	// rotation here would acquire two leases, lose the region scope, and
	// give an explicit pool selection permission to switch to a single node.
	recoverEntry := func() error {
		if inPlace {
			lease.touchActivity()
			// Keep the listener even if the selected node is disabled. Never
			// drop system takeover or change ports on a failed refresh.
			err := lease.refresh(ctx, options.selector)
			lease.finishRecovery(err)
			if err != nil {
				statusMu.Lock()
				lastErr = err.Error()
				statusMu.Unlock()
				publishStatus()
				return err
			}
		} else {
			stopWatchers()
			if err := unit.Close(); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			next, err := newServeEntryUnit(ctx, runtime, options)
			if err != nil {
				return err
			}
			statusMu.Lock()
			unit, lease, tunDone = next, next.lease, next.tunDone
			statusMu.Unlock()
			startWatchers(lease)
		}
		statusMu.Lock()
		leaseActive = true
		lastErr = ""
		lastRenewAt = time.Now().UnixMilli()
		reconnects++
		statusMu.Unlock()
		publishStatus()
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			stop()
			return nil
		case <-tunDone:
			return errors.New("TUN 内核已退出，代理入口随之关闭")
		case action := <-controlHub.commands:
			switch action.kind {
			case "renew":
				lease.touchActivity()
				currentID := lease.leaseID()
				if currentID == "" {
					if ensureErr := lease.ensureActive(ctx); ensureErr != nil {
						statusMu.Lock()
						lastErr = ensureErr.Error()
						statusMu.Unlock()
						publishStatus()
						action.reply <- proxyControlResult{status: controlHub.snapshot(), err: ensureErr}
						continue
					}
					statusMu.Lock()
					leaseActive = true
					lastErr = ""
					lastRenewAt = time.Now().UnixMilli()
					statusMu.Unlock()
					publishStatus()
					action.reply <- proxyControlResult{status: controlHub.snapshot()}
					continue
				}
				renewErr := lease.client.Renew(ctx, currentID)
				if renewErr == nil {
					statusMu.Lock()
					leaseActive = true
					lastErr = ""
					lastRenewAt = time.Now().UnixMilli()
					statusMu.Unlock()
					publishStatus()
					action.reply <- proxyControlResult{status: controlHub.snapshot()}
					continue
				}
				if !errors.Is(renewErr, managementproxy.ErrLeaseLost) {
					statusMu.Lock()
					lastErr = renewErr.Error()
					statusMu.Unlock()
					publishStatus()
					action.reply <- proxyControlResult{status: controlHub.snapshot(), err: renewErr}
					continue
				}
				statusMu.Lock()
				leaseActive = false
				lastErr = renewErr.Error()
				statusMu.Unlock()
				publishStatus()
				healErr := recoverEntry()
				action.reply <- proxyControlResult{status: controlHub.snapshot(), err: healErr}
				if healErr != nil && !inPlace {
					return healErr // listeners have already closed
				}
			default:
				action.reply <- proxyControlResult{status: controlHub.snapshot(), err: errors.New("未知代理控制命令")}
			}
		case loss := <-lease.lost:
			if loss.id != lease.leaseID() {
				continue // a concurrent renewal already replaced this generation
			}
			statusMu.Lock()
			leaseActive = false
			lastErr = loss.err.Error()
			statusMu.Unlock()
			publishStatus()
			if healErr := recoverEntry(); healErr != nil {
				if !inPlace {
					return fmt.Errorf("出口恢复失败: %w", healErr)
				}
				_, _ = fmt.Fprintf(runtime.stderr, "[aih] 出口暂不可用，保留原入口，下次请求或续约时重试：%v\n", healErr)
			} else if !options.json {
				writeServeEntrySummary(runtime, options, lease)
			}
		}
	}
}

// writeServeEntrySummary 打印当前入口与一次性 export 行。
func writeServeEntrySummary(runtime commandRuntime, options proxyServeOptions, lease *serveLease) {
	if renderProxyEntryHUD(runtime, options, lease) {
		return
	}
	_, _ = fmt.Fprintf(runtime.stdout, "[aih] HTTP 代理入口：%s\n", lease.httpURL)
	if lease.socksURL != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] SOCKS5 代理入口：%s\n", lease.socksURL)
	}
	if name := lease.leaseName(); name != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] 出口：%s\n", name)
	} else {
		_, _ = fmt.Fprintln(runtime.stdout, "[aih] 出口：按需懒加载（空闲 0 代理内核，首次请求自动激活）")
	}
	allProxy := lease.httpURL
	if lease.socksURL != "" {
		allProxy = lease.socksURL
	}
	_, _ = fmt.Fprintf(runtime.stdout, "export HTTP_PROXY='%s' HTTPS_PROXY='%s' ALL_PROXY='%s'\n", lease.httpURL, lease.httpURL, allProxy)
	_, _ = fmt.Fprintln(runtime.stdout, "[aih] 按 Ctrl+C 结束并释放租约。")
}

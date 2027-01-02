package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
	"github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	"github.com/madou1217/ai_home/internal/host/aihserver"
	"github.com/madou1217/ai_home/internal/runtime/agentinstructions"
	"github.com/madou1217/ai_home/internal/runtime/dbbackup"
	"github.com/madou1217/ai_home/internal/runtime/distributioninstall"
	"github.com/madou1217/ai_home/internal/runtime/drbackup"
	"github.com/madou1217/ai_home/internal/runtime/outboundproxy"
	"github.com/madou1217/ai_home/internal/runtime/serveridentity"
	"github.com/madou1217/ai_home/internal/runtime/serverlog"
	"github.com/madou1217/ai_home/internal/runtime/switchhub"
	"github.com/madou1217/ai_home/internal/runtime/termtext"
	"github.com/madou1217/ai_home/internal/runtime/upstreamfailurepolicy"
	"github.com/madou1217/ai_home/internal/transport/grpc/xaiapi"
)

// shutdownTimeout 覆盖推理流收尾窗口（30s）+ HTTP 优雅关闭预算（余下 2s；
// 普通请求在推理 drain 的 30s 内已并行收尾）。后续 run 收尾的 Close（2s 汇合 +
// 4s 资源关闭）与租约释放（2s）合计不超过 40s，严格小于 launchd plist 的
// ExitTimeOut(45s)、硬退出守卫(42s) 与新实例租约等待上限(45s)，
// 避免旧进程还在收尾就被 launchd 强杀包装器而留下孤儿持有写租约。
const shutdownTimeout = 32 * time.Second

// watchParent exits the server when the supervisor disappears (for example
// when launchd force-restarts AI Home.app). Without it the server keeps the
// port and the next supervisor cannot bind.
func watchParent() {
	parent := os.Getppid()
	go func() {
		for {
			time.Sleep(50 * time.Millisecond)
			if os.Getppid() != parent {
				os.Exit(0)
			}
		}
	}()
}

// stderrMirror 只有在 stderr 是交互终端时才镜像日志。
//
// 服务模式（launchd）把 stderr 重定向到固定文件，主日志若继续镜像会让该文件
// 无界增长；此时主日志只写按天文件，stderr 仍保留启动失败与 panic 输出。
func stderrMirror(stderr io.Writer) io.Writer {
	if info, err := os.Stderr.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		return stderr
	}
	return nil
}

// commandRuntime 集中注入操作系统边界，便于无全局状态测试。
type commandRuntime struct {
	lookupEnv   func(string) (string, bool)
	userHomeDir func() (string, error)
	listen      func(context.Context, string, string) (net.Listener, error)
	stdout      io.Writer
	stderr      io.Writer
	models      []accountapp.ProviderModelDiscoverer
	// requestShutdown 由管理端点调用，触发与收到信号相同的优雅关闭；可为空。
	requestShutdown func()
}

// defaultCommandRuntime 返回生产命令使用的操作系统适配器。
func defaultCommandRuntime(requestShutdown func()) commandRuntime {
	listenConfig := &net.ListenConfig{}
	return commandRuntime{
		lookupEnv:       os.LookupEnv,
		userHomeDir:     os.UserHomeDir,
		listen:          listenConfig.Listen,
		stdout:          termtext.WrapWriter(os.Stdout),
		stderr:          termtext.WrapWriter(os.Stderr),
		requestShutdown: requestShutdown,
	}
}

// run 解析配置、装配 Go Server、监听端口并等待退出信号。
func run(
	ctx context.Context,
	args []string,
	runtime commandRuntime,
) (returnErr error) {
	if err := validateCommandRuntime(runtime); err != nil {
		return err
	}
	runtimeWitness, _ := runtime.lookupEnv("AIH_NETWORK_RUNTIME_WITNESS")
	fabricEnv := resolveNetworkFabricEnv(runtime)
	var witnessDirectory *string
	if path, found := runtime.lookupEnv("AIH_NETWORK_WITNESS_DIR"); found {
		witnessDirectory = &path
	}
	if runtimeWitness != "" && runtimeWitness != "0" && runtimeWitness != "1" {
		return errors.New("aih-server: invalid AIH_NETWORK_RUNTIME_WITNESS")
	}
	if runtimeWitness == "1" && (!fabricEnv.enabled || witnessDirectory == nil || !filepath.IsAbs(*witnessDirectory)) {
		return errors.New("aih-server: runtime witness requires enabled Fabric and an independent absolute witness directory")
	}
	receiptIndex, err := ni.ParseReceiptIndexConfig(runtime.lookupEnv)
	if err != nil {
		return err
	}
	if receiptIndex != nil && (runtimeWitness != "1" || !fabricEnv.enabled) {
		return ni.ErrReceiptIndex
	}
	config, err := loadCommandConfig(args, runtime)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	// 按天日志是主日志：全部标准日志与结构化失败事件都落到
	// <AIH_HOME>/logs/server/YYYY-MM-DD.log，默认保留 30 天。
	// 交互终端的 stderr 只作为镜像；launchd 的重定向文件不再接收主日志。
	if logErr := serverlog.Install(
		config.aiHomeDir,
		serverlog.DefaultRetentionDays,
		stderrMirror(runtime.stderr),
	); logErr != nil {
		_, _ = fmt.Fprintln(runtime.stderr, "aih-server: 按天日志文件不可用，继续只写 stderr: "+logErr.Error())
	}
	if config.agyFirstByteTimeoutMs > 0 {
		if err := aihserver.ConfigureAgyFirstByteTimeout(time.Duration(config.agyFirstByteTimeoutMs) * time.Millisecond); err != nil {
			return fmt.Errorf("config:server.agyFirstByteTimeoutMs 无效: %w", err)
		}
	}
	if message := generatedServerKeysMessage(config.generatedManagementKey, config.generatedClientKey); message != "" {
		_, _ = fmt.Fprintln(runtime.stderr, "[aih-server] "+message+"；用 aih server config show --show-secrets 查看")
	}
	// Activation can run while the installer still holds the writer lease.
	// From the first business write through shutdown, use one lease for this
	// generation of configuration, including the credentials and listen port.
	if err := distributioninstall.AwaitActivation(ctx, config.aiHomeDir, config.listenAddress(), runtime.listen, runtime.stderr); err != nil {
		return err
	}
	writer, err := aihserver.AcquireAccountWriterLease(ctx, config.aiHomeDir)
	if err != nil {
		return err
	}
	// writer 租约统一在下方 server 关闭 defer 中以有界方式释放（避免二次 Close 阻塞在 l.mu）。
	if err := drbackup.CheckRestoreGeneration(config.aiHomeDir, config.restoreGeneration); err != nil {
		return err
	}
	// 受管数据库恢复：在持有独占 writer 租约且尚未打开 aih.db 前原子应用已校验暂存副本。
	if applied, backupID, restoreErr := dbbackup.ApplyPendingRestoreIfNeeded(config.aiHomeDir); restoreErr != nil {
		log.Printf("[dbbackup] 暂存恢复未应用（保留原库启动）: %v", restoreErr)
	} else if applied {
		log.Printf("[dbbackup] 已在开库前应用校验通过的备份 %s", backupID)
	}
	if mutexErr := sqlitemutex.EnsureInstalled(); mutexErr != nil {
		return fmt.Errorf("SQLite 进程内互斥锁未生效，拒绝启动以避免并发写损坏: %w", mutexErr)
	}
	if databasePath, pathErr := appstate.DatabasePath(config.aiHomeDir); pathErr == nil {
		if _, identityErr := appstate.EnsureServerIdentity(ctx, databasePath); identityErr != nil {
			log.Printf("stable server identity unavailable: %v", identityErr)
		}
	}
	// 失败语义全局覆盖必须先于任何推理入口生效；非法配置 fail-closed，
	// 避免进程带着与验收时不同的冷却语义继续服务。
	if policyErr := upstreamfailurepolicy.Load(ctx, config.aiHomeDir); policyErr != nil {
		return fmt.Errorf("应用失败语义全局覆盖失败: %w", policyErr)
	}
	// 宿主受管 Codex 配置是常驻启动路径的共享事实；在装配网关前统一自愈一次。
	healHostCodexAuthCommand(runtime)
	// 全局 AI 指令文件统一到 <hostHome>/AGENTS.md：每次启动自愈一次，新装或
	// 重装的 CLI 也会自动接上软链，不需要人工维护。
	ensureGlobalAgentInstructions(runtime)
	managementKey := config.managementKey
	clientKey := config.clientKey
	traceRemoteControl := config.codexHooks.traceRemoteControl
	remoteControlProxy := config.codexHooks.remoteControlProxy
	// 出站语义统一在进程入口装一次：环境代理不可达时改直连（显式代理仍失败关闭）。
	aihserver.InstallOutboundFallback()
	proxyPool := outboundproxy.NewManager()
	if proxyErr := proxyPool.Update(config.proxyURL); proxyErr != nil {
		log.Printf("outbound proxy pool ignored: %v", proxyErr)
	}
	http.DefaultTransport = proxyPool
	defer func() { _ = proxyPool.Close() }()
	go outboundproxy.Watch(ctx, proxyPool, config.aiHomeDir, config.proxyURL, 0)
	desktopOwner, _ := runtime.lookupEnv("AIH_DESKTOP_TRANSLATION_OWNER")
	serverOpts := aihserver.Options{
		AccountWriterLease:            writer,
		NetworkFabricWitnessDirectory: witnessDirectory,
		NetworkFabricRuntimeWitness:   runtimeWitness == "1",
		NetworkFabricReceiptIndex:     receiptIndex,
		AIHomeDir:                     config.aiHomeDir,
		ProxyPool:                     proxyPool,
		NodeBaseURL:                   config.nodeBaseURL,
		SelfBaseURL:                   config.selfBaseURL(),
		DesktopManagedByHost:          desktopOwner == "node",
		ManagementKey:                 func() string { return managementKey },
		ManagementKeyRotated:          func(value string) { managementKey = value },
		ClientKey:                     func() string { return clientKey },
		ModelDiscoverers:              runtime.models,
		DelegateCredentialRefresh:     config.delegateCredentialRefresh,
		UpstreamErrorRuleProviders:    config.upstreamErrorRuleProviders,
		WebDir:                        config.webDir,
		RequestShutdown:               runtime.requestShutdown,
		CodexHooks: aihserver.CodexHooksOptions{
			EnableCLIHook:                config.codexHooks.enableCLIHook,
			EnableDesktopHook:            config.codexHooks.enableDesktopHook,
			CLISelfHealInterval:          time.Duration(config.codexHooks.cliSelfHealIntervalMs) * time.Millisecond,
			DesktopSelfHealInterval:      time.Duration(config.codexHooks.desktopSelfHealIntervalMs) * time.Millisecond,
			TraceFile:                    config.codexHooks.traceFile,
			TraceResponses:               config.codexHooks.traceResponses,
			TraceRemoteControl:           &traceRemoteControl,
			RemoteControlProxy:           &remoteControlProxy,
			RestartAppServerOnHookChange: config.codexHooks.restartAppServerOnHookChange,
			EntryFilePath:                config.entryFilePath,
		},
		ErrorLog: log.New(
			serverlog.Writer(stderrMirror(runtime.stderr)),
			"aih-server http: ",
			log.Ldate|log.Ltime|log.LUTC,
		),
	}
	fabricEnv.applyToOptions(&serverOpts)
	server, err := aihserver.New(ctx, serverOpts)
	if err != nil && fabricEnv.autoEnabled && strings.Contains(err.Error(), "network fabric:") {
		log.Printf("default network fabric auto-init degraded (%v); retrying without fabric listeners", err)
		resolvedFabricEnv{}.applyToOptions(&serverOpts)
		server, err = aihserver.New(ctx, serverOpts)
	}
	if err != nil {
		return err
	}
	stopDBBackupScheduler := dbbackup.StartScheduler(ctx, config.aiHomeDir)
	defer stopDBBackupScheduler()
	var releaseIdentity func()
	var inferenceListener net.Listener
	defer func() {
		// A bind can succeed before Serve takes ownership. Close that exact
		// optional socket even on a subsequent startup failure; no other
		// listener or process is discovered or touched here.
		var closeErr error
		if inferenceListener != nil {
			addr := inferenceListener.Addr()
			lnErr := inferenceListener.Close()
			if errors.Is(lnErr, net.ErrClosed) {
				lnErr = nil
			}
			if addr != nil {
				_, _ = fmt.Fprintf(runtime.stderr, "aih-server inference listener closed=%t address=%s error=%v\n", lnErr == nil, addr, lnErr)
			}
			closeErr = errors.Join(closeErr, lnErr)
		}
		closeErr = errors.Join(closeErr, server.Close())
		// 无论 server.Close 是否完整汇合全部 handler，都必须继续释放身份与 writer 租约并退出。
		// 旧实现在此处永久 sleep 保留进程：OS flock（canonical-account-writer.lock）只在显式
		// 关闭或进程退出时释放，驻留会让新实例无限撞 backup_core_writer_busy，而卡死的残留
		// goroutine 反而继续持有句柄写库。进程退出才是单写者互斥的最终保证。
		// 关闭错误只记录日志，绝不并入 returnErr 变成非零退出码：plist 的 KeepAlive.SuccessfulExit=false
		// 会在非零退出后 1s 重新拉起旧二进制，与新实例争抢端口和写租约。
		if closeErr != nil {
			log.Printf("aih-server close incomplete (exiting to release writer lease): %v", closeErr)
			_, _ = fmt.Fprintf(runtime.stderr, "aih-server close incomplete (exiting to release writer lease): %v\n", closeErr)
		}
		if releaseIdentity != nil {
			releaseIdentity()
			releaseIdentity = nil
		}
		if writerErr := closeWriterLeaseBounded(writer, writerLeaseCloseWindow); writerErr != nil {
			log.Printf("aih-server writer lease close warning: %v", writerErr)
			_, _ = fmt.Fprintf(runtime.stderr, "aih-server writer lease close warning (process exit releases OS lock): %v\n", writerErr)
		}
	}()

	listener, err := runtime.listen(ctx, "tcp", config.listenAddress())
	if err != nil {
		return fmt.Errorf("监听 Go Server 地址失败: %w", err)
	}
	defer listener.Close()
	if config.inferenceListen != "" {
		inferenceListener, err = runtime.listen(ctx, "tcp", config.inferenceListen)
		if err != nil {
			return fmt.Errorf("bind requested inference listener: %w", err)
		}
		_, _ = fmt.Fprintf(runtime.stdout, "aih-server inference listener bound on http://%s (client-key required)\n", inferenceListener.Addr())
	}
	// xAI 官方 SDK 只走 gRPC。HTTP 端口继续承载标准 HTTP 协议；gRPC 端口只做
	// xai_api.Chat 到 /v1/chat/completions 的桥接，账号、模型路由和错误策略复用 HTTP。
	httpPort := config.port
	if address, ok := listener.Addr().(*net.TCPAddr); ok {
		httpPort = address.Port
	}
	grpcListener, err := runtime.listen(
		ctx,
		"tcp",
		net.JoinHostPort(config.host, strconv.Itoa(config.grpcPort)),
	)
	if err != nil {
		_ = listener.Close()
		return fmt.Errorf("监听 xAI gRPC 端口失败: %w", err)
	}
	defer grpcListener.Close()
	xaiServer, err := xaiapi.NewServer(xaiapi.Options{
		HTTPBaseURL: fmt.Sprintf("http://127.0.0.1:%d", httpPort),
		ClientKey:   func() string { return clientKey },
		HTTPClient:  &http.Client{Transport: &http.Transport{Proxy: nil}},
	})
	if err != nil {
		_ = grpcListener.Close()
		_ = listener.Close()
		return fmt.Errorf("创建 xAI gRPC 兼容层失败: %w", err)
	}
	// Runtime witness activation is deliberately after all requested listeners are
	// bound and composition succeeds, but before any service accepts requests.
	if err = server.StartNetworkFabric(ctx); err != nil {
		_ = grpcListener.Close()
		_ = listener.Close()
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return nil
		}
		return fmt.Errorf("activate network fabric: %w", err)
	}
	if ctx.Err() != nil {
		// Cooperative signal cancellation is a normal exit, including before
		// readiness. Deferred close still propagates any actual cleanup error.
		return nil
	}
	release, err := serveridentity.Publish(config.aiHomeDir, listener.Addr())
	if err != nil {
		_ = grpcListener.Close()
		_ = listener.Close()
		return fmt.Errorf("记录 Go Server 进程身份失败: %w", err)
	}
	releaseIdentity = release
	if ctx.Err() != nil {
		// Cooperative signal cancellation is a normal exit, including before
		// readiness. Deferred close still propagates any actual cleanup error.
		return nil
	}
	_, _ = fmt.Fprintf(
		runtime.stdout,
		"aih-server listening on http://%s\n",
		listener.Addr().String(),
	)
	grpcServer := grpc.NewServer()
	xaiapi.Register(grpcServer, xaiServer)
	grpcContext, cancelGRPC := context.WithCancel(ctx)
	grpcServed := make(chan struct{})
	grpcStopped := make(chan struct{})
	go func() {
		defer close(grpcServed)
		if serveErr := grpcServer.Serve(grpcListener); serveErr != nil {
			log.Printf("xai grpc serve stopped: %v", serveErr)
		}
	}()
	go func() {
		defer close(grpcStopped)
		<-grpcContext.Done()
		done := make(chan struct{})
		go func() {
			grpcServer.GracefulStop()
			close(done)
		}()
		timer := time.NewTimer(shutdownTimeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			grpcServer.Stop()
			<-done
		}
	}()
	defer func() {
		// Also cancel/join on an HTTP Serve failure, not only an OS signal.
		cancelGRPC()
		<-grpcStopped
		<-grpcServed
	}()
	_, _ = fmt.Fprintf(
		runtime.stdout,
		"aih-server xai grpc listening on %s\n",
		grpcListener.Addr().String(),
	)
	if config.aiHomeDir != "" {
		switchhub.StartMonitor(ctx, config.aiHomeDir, log.Printf)
	}
	if inferenceListener != nil {
		return serveWithInferenceUntilCanceled(ctx, server, listener, inferenceListener, runtime.stderr)
	}
	return serveUntilCanceled(ctx, server, listener, runtime.stderr)
}

// serveUntilCanceled 协调 HTTP Serve 和有界优雅关闭。
func serveUntilCanceled(
	ctx context.Context,
	server *aihserver.Server,
	listener net.Listener,
	stderr io.Writer,
) error {
	serveErrors := make(chan error, 1)
	go func() {
		serveErrors <- server.Serve(listener)
	}()
	select {
	case err := <-serveErrors:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(
			context.Background(),
			shutdownTimeout,
		)
		defer cancel()
		shutdownErr := server.Shutdown(shutdownCtx)
		serveErr := <-serveErrors
		// 收到信号后的主动关停属于**正常退出**：必须返回 nil（退出码 0）。
		// 真机实测（2026-11-20）：plist 里 KeepAlive 是 {SuccessfulExit: false}，
		// 非零退出会被 launchd 在 ThrottleInterval(5s) 后重新拉起 —— 于是
		// "手工 kill 旧进程给新二进制腾端口" 会立刻把旧进程复活，重启随即撞上
		// "旧进程仍占用作业" 的 bootstrap 失败。连接没在限期内排空只是关闭期噪声，
		// 记录一行即可，不能升级成失败退出码。
		if shutdownErr != nil {
			_, _ = fmt.Fprintf(
				stderr,
				"aih-server 关闭未在 %s 内完成（按正常退出处理）: %v\n",
				shutdownTimeout,
				shutdownErr,
			)
		}
		// Serve 在主动关停时可能返回 ErrServerClosed，也可能因为监听器/请求
		// 被关闭而返回 context deadline/canceled；这些都不是启动失败，更不能
		// 变成非零退出码让 KeepAlive 复活旧实例。真实崩溃在 ctx 取消前的
		// select 分支已经返回，不会走到这里。
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			_, _ = fmt.Fprintf(
				stderr,
				"aih-server 关闭期间 Serve 返回错误（按正常退出处理）: %v\n",
				serveErr,
			)
		}
		return nil
	}
}

// serveWithInferenceUntilCanceled owns both HTTP Serve calls. An unexpected
// return from either socket shuts down this same Server and joins BOTH calls
// before run may release the shared store/lease. Disabled mode keeps the
// original single-HTTP-listener path above.
func serveWithInferenceUntilCanceled(
	ctx context.Context,
	server *aihserver.Server,
	mainListener, inferenceListener net.Listener,
	stderr io.Writer,
) error {
	type serveResult struct {
		name string
		err  error
	}
	results := make(chan serveResult, 2)
	triggered := make(chan struct{})
	var mu sync.Mutex
	cause := ""
	var faultErr error
	// The first observed cause is immutable. No final ctx.Err check may
	// convert a recorded listener fault into a cooperative stop.
	cancelRequested := func() {
		mu.Lock()
		if cause == "" {
			cause = "context_cancel"
			close(triggered)
		}
		mu.Unlock()
	}
	watchStop, watchJoined := make(chan struct{}), make(chan struct{})
	if ctx.Err() != nil { // cancellation already exists before any Serve starts
		cancelRequested()
	}
	go func() {
		defer close(watchJoined)
		select {
		case <-ctx.Done():
			cancelRequested()
		case <-watchStop:
		}
	}()
	defer func() { close(watchStop); <-watchJoined }()
	finished := func(name string, err error) {
		mu.Lock()
		if cause == "" {
			cause = "listener_" + name
			if err == nil {
				faultErr = fmt.Errorf("%s HTTP listener stopped without a stop request", name)
			} else {
				faultErr = fmt.Errorf("%s HTTP Serve: %w", name, err)
			}
			close(triggered)
		} else if err != nil {
			// Serve already normalizes its own http.ErrServerClosed to nil.
			// Every remaining error is a fault, regardless of stop intent or
			// timing; a drain window is not proof that Shutdown caused it.
			faultErr = errors.Join(faultErr, fmt.Errorf("%s HTTP Serve: %w", name, err))
		}
		mu.Unlock()
		results <- serveResult{name, err}
	}
	go func() { finished("main", server.Serve(mainListener)) }()
	go func() { finished("inference", server.ServeInference(inferenceListener)) }()
	<-triggered
	mu.Lock()
	trigger := cause
	mu.Unlock()
	_, _ = fmt.Fprintf(stderr, "aih-server HTTP stop trigger=%s\n", trigger)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shutdownErr := server.Shutdown(shutdownCtx)
	for joined := 0; joined < 2; joined++ {
		// Serve completion and handler/finalizer completion are DISTINCT.
		result := <-results
		_, _ = fmt.Fprintf(stderr, "aih-server %s HTTP Serve joined: %v\n", result.name, result.err)
	}
	mu.Lock()
	resultErr := faultErr
	mu.Unlock()
	if shutdownErr != nil {
		_, _ = fmt.Fprintf(stderr, "aih-server HTTP shutdown incomplete; final request/resource close pending: %v\n", shutdownErr)
	}
	if trigger == "context_cancel" {
		// 主动取消触发的关停属于正常退出（与 serveUntilCanceled 一致）。强制关连接或收尾
		// 超时产生的 Serve/shutdown 错误只记录日志，绝不返回非零错误让 launchd 复活旧实例；
		// run 的 defer 仍会有界执行 Server.Close 并释放 writer 租约，卡死残留由硬退出守卫兜底。
		if resultErr != nil {
			_, _ = fmt.Fprintf(stderr, "aih-server 关闭期间 Serve 返回错误（按正常退出处理）: %v\n", resultErr)
		}
		return nil
	}
	return errors.Join(resultErr, shutdownErr)
}

// validateCommandRuntime 防止测试或未来嵌入方遗漏操作系统依赖。
func validateCommandRuntime(runtime commandRuntime) error {
	if runtime.lookupEnv == nil ||
		runtime.userHomeDir == nil ||
		runtime.listen == nil ||
		runtime.stdout == nil ||
		runtime.stderr == nil {
		return errInvalidCommandConfig
	}
	return nil
}

// ensureGlobalAgentInstructions 把各 AI CLI 的全局指令文件统一到
// <hostHome>/AGENTS.md。失败只记日志：指令文件不可用不应阻塞 server 启动。
func ensureGlobalAgentInstructions(runtime commandRuntime) {
	hostHome := ""
	if value, ok := runtime.lookupEnv("AIH_HOST_HOME"); ok {
		hostHome = strings.TrimSpace(value)
	}
	if hostHome == "" {
		home, err := runtime.userHomeDir()
		if err != nil {
			log.Printf("global agent instructions skipped: %v", err)
			return
		}
		hostHome = home
	}
	result, err := agentinstructions.Ensure(context.Background(), agentinstructions.Options{
		HostHome: hostHome,
		Logf:     log.Printf,
	})
	if err != nil {
		log.Printf("global agent instructions unavailable: %v", err)
		return
	}
	if len(result.Linked) > 0 || len(result.Migrated) > 0 {
		log.Printf(
			"global agent instructions synced: canonical=%s linked=%d migrated=%d",
			result.Canonical, len(result.Linked), len(result.Migrated),
		)
	}
}

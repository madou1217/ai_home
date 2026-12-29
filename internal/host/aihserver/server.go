package aihserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/desktoptranslation"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
)

const (
	readHeaderTimeout = 5 * time.Second
	// readTimeout 是「整条请求（含 body 上传）」的绝对截止时间。必须大于请求体
	// 总预算，否则慢速但持续进展的大 body（Codex 400k token 历史约 2–3MB）会在
	// 30 秒处被主机层直接切断：客户端表现为 body 截断 → 408/连接关闭 →
	// "stream closed before response.completed"。停滞上传仍由 ReadRequestBody 的
	// 30s idle 预算兜住；请求头由 readHeaderTimeout 单独限制。
	readTimeout = 6 * time.Minute
	// writeTimeout 只是标准库层面的写兜底，且是「读完请求头起算」的绝对截止时间。
	// 长推理流的真实边界由 inferenceapi.StreamDeadline 的空闲刷新 + 总时长策略施加
	// （见 G3），因此这里必须不小于该总时长，否则流仍会被 Server 先切断。
	writeTimeout   = inferenceapi.StreamTotalTimeout
	idleTimeout    = 60 * time.Second
	maxHeaderBytes = 64 * 1024
)

// Server 持有 HTTP、后台 worker 和唯一账号数据库生命周期。
// inferenceDrainWindow 是退出前留给"正在生成的回答"的收尾时间。它必须小于
// 服务管理器给的停止超时（plist ExitTimeOut / systemd TimeoutStopSec），
// 否则还没收完就会被 SIGKILL。
const (
	inferenceDrainWindow = 30 * time.Second
	// plainCancelJoinGrace 是 Shutdown 给普通请求 ctx 取消后的极短收尾宽限。
	plainCancelJoinGrace = 500 * time.Millisecond
)

var (
	// closeJoinWindow 是 Close 强制关闭连接并取消全部请求后，等待 handler/finalizer
	// 返回的上限。Shutdown 已给过完整优雅窗口；仍不返回的卡死 handler 交给进程退出
	// （内核回收）兜底，不能靠延长等待或永久驻留旧进程来处理。
	closeJoinWindow = 2 * time.Second
	// resourcesCloseWindow 是关闭共享资源切片（后台守护、存储等）的总时间上限。
	resourcesCloseWindow = 4 * time.Second
	// perResourceCloseWindow 是单个资源 Close 的超时上限。部分调度器 Stop() 无界等待
	// <-doneCh（如卡在不受 ctx 约束的扫描/探测上），超时后跳过它继续关闭后面的
	// store / 租约资源，不让单个卡死守护饿死后续资源释放。
	perResourceCloseWindow = 800 * time.Millisecond
)

type Server struct {
	httpServer         *http.Server
	inferenceServer    *http.Server
	streams            *streamShutdown
	resources          []io.Closer
	desktopTranslation *desktoptranslation.Service
	fabricStartup      *fabricRuntime
	closeOnce          sync.Once
	closeErr           error
}

// StartNetworkFabric completes opt-in runtime admission only after the
// caller is ready to serve. It is idempotent; a failed start stays failed.
// The caller retains ownership of Server and must Close it on failure.
func (server *Server) StartNetworkFabric(ctx context.Context) error {
	if server == nil {
		return ErrInvalidOptions
	}
	if server.fabricStartup == nil {
		return nil
	}
	return server.fabricStartup.start(ctx)
}

// Serve 在调用方拥有的 Listener 上提供服务，关闭属于正常退出。
func (server *Server) Serve(listener net.Listener) error {
	if server == nil || server.httpServer == nil || listener == nil {
		return ErrInvalidOptions
	}
	if err := server.StartNetworkFabric(context.Background()); err != nil {
		// net/http has not taken ownership of this listener yet.
		_ = listener.Close()
		if errors.Is(err, errFabricStopping) {
			return nil
		}
		return err
	}
	startDesktopOnListener(context.Background(), server.desktopTranslation, "http://"+listener.Addr().String())
	err := server.httpServer.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// ServeInference serves only the four authenticated data-plane routes. It
// shares this Server's streams/resources, but never starts Fabric or desktop
// integration a second time. The supplied socket must already be loopback TCP.
func (server *Server) ServeInference(listener net.Listener) error {
	if server == nil || server.inferenceServer == nil || listener == nil {
		return ErrInvalidOptions
	}
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok || address == nil || !address.IP.IsLoopback() || address.Zone != "" || address.Port <= 0 {
		return fmt.Errorf("inference listener requires a bound numeric loopback TCP address: %w", ErrInvalidOptions)
	}
	err := server.inferenceServer.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown 停止接收新连接，并等待当前 HTTP 请求在上下文内完成。
func (server *Server) Shutdown(ctx context.Context) error {
	if server == nil || server.httpServer == nil {
		return ErrInvalidOptions
	}
	if server.fabricStartup != nil {
		server.fabricStartup.stopAdmission()
	}
	// 分两类处理：WebUI watch 之类的 SSE 立刻取消（它们永不自然结束）；
	// 正在生成回答的推理流先给收尾窗口，别把会话从中途截断——截断在
	// codex/claude 侧就是"会话莫名结束"。超时仍未完成才强制取消。
	server.streams.closeAdmission()
	server.streams.cancelNonInference()
	drainCtx, cancel := context.WithTimeout(ctx, inferenceDrainWindow)
	server.streams.waitInferenceIdle(drainCtx)
	cancel()
	// Only inference/SSE requests are force-canceled in graceful Shutdown.
	// Plain requests retain net/http's graceful drain until its deadline;
	// final Close is responsible for canceling and joining the full registry.
	server.streams.cancelInference()
	// Start both socket shutdowns under the same deadline; do not leave the
	// second listener accepting while the first waits for a slow handler.
	var inferenceDone chan error
	if server.inferenceServer != nil {
		inferenceDone = make(chan error, 1)
		go func() { inferenceDone <- server.inferenceServer.Shutdown(ctx) }()
	}
	mainErr := server.httpServer.Shutdown(ctx)
	var inferenceErr error
	if inferenceDone != nil {
		inferenceErr = <-inferenceDone
	}
	var requestErr error
	if mainErr != nil || inferenceErr != nil {
		// Plain requests keep their ctx during http.Server.Shutdown and sockets stay open on
		// deadline. Cancel them now and close active sockets so handlers blocked in ctx waits
		// or socket writes unblock immediately instead of leaking into Close.
		server.streams.cancelPlain()
		if mainErr != nil {
			_ = server.httpServer.Close()
		}
		if inferenceErr != nil && server.inferenceServer != nil {
			_ = server.inferenceServer.Close()
		}
		graceCtx, cancelGrace := context.WithTimeout(context.Background(), plainCancelJoinGrace)
		requestErr = server.streams.waitRequestsIdle(graceCtx)
		cancelGrace()
	} else {
		requestErr = server.streams.waitRequestsIdle(ctx)
	}
	return errors.Join(mainErr, inferenceErr, requestErr)
}

// Close 有界地强制关闭连接、取消全部请求并关闭共享资源一次。
// 即使 handler 未在 join 窗口内返回，也必须继续关闭共享资源并返回（错误以返回值
// 如实上报），绝不靠永久保留进程来“兜底”：单写者互斥依赖 OS 文件锁随进程退出释放。
func (server *Server) Close() error {
	if server == nil {
		return nil
	}
	server.closeOnce.Do(func() {
		if server.fabricStartup != nil {
			server.fabricStartup.stopAdmission()
		}
		server.streams.cancelAll()
		var mainErr, inferenceErr error
		if server.httpServer != nil {
			mainErr = server.httpServer.Close()
		}
		if server.inferenceServer != nil {
			inferenceErr = server.inferenceServer.Close()
		}
		// Close only cancels/closes sockets; net/http does not join handlers.
		// Use a short bounded join after full Shutdown windows, then always close
		// every shared resource instead of skipping later closers on the first error.
		joinCtx, cancel := context.WithTimeout(context.Background(), closeJoinWindow)
		requestErr := server.streams.waitRequestsIdle(joinCtx)
		cancel()
		resourceErr := closeResourcesBounded(server.resources, resourcesCloseWindow)
		server.resources = nil
		server.closeErr = errors.Join(mainErr, inferenceErr, requestErr, resourceErr)
	})
	return server.closeErr
}

func closeResourcesBounded(resources []io.Closer, budget time.Duration) error {
	if len(resources) == 0 {
		return nil
	}
	if budget <= 0 {
		budget = resourcesCloseWindow
	}
	per := perResourceCloseWindow
	if per <= 0 {
		per = budget
	}
	deadline := time.Now().Add(budget)
	var errs []error
	for _, resource := range resources {
		if resource == nil {
			continue
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			errs = append(errs, fmt.Errorf("close remaining server resources skipped after budget %s: %w", budget, context.DeadlineExceeded))
			break
		}
		wait := per
		if remaining < wait {
			wait = remaining
		}
		done := make(chan error, 1)
		go func(r io.Closer) { done <- r.Close() }(resource)
		timer := time.NewTimer(wait)
		select {
		case err := <-done:
			timer.Stop()
			if err != nil {
				errs = append(errs, err)
			}
		case <-timer.C:
			errs = append(errs, fmt.Errorf("resource close exceeded %s: %w", wait, context.DeadlineExceeded))
		}
	}
	return errors.Join(errs...)
}

// newServer 创建使用生产超时和头部上限的标准库 HTTP Server。
func newServer(
	handler http.Handler,
	resources []io.Closer,
	options Options,
	streams *streamShutdown,
) *Server {
	if streams == nil {
		streams = newStreamShutdown()
	}
	return &Server{
		httpServer: newHTTPServer(handler, options, streams),
		streams:    streams,
		resources:  append([]io.Closer(nil), resources...),
	}
}

// Both sockets use the same limits and request/stream owner. Creating this
// value alone does not enable or bind the inference listener.
func newHTTPServer(handler http.Handler, options Options, streams *streamShutdown) *http.Server {
	return &http.Server{
		Handler:           streams.wrap(withAccessLog(handler, options.ErrorLog)),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          options.ErrorLog,
	}
}

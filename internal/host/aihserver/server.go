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
const inferenceDrainWindow = 30 * time.Second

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
	return errors.Join(mainErr, inferenceErr, server.streams.waitRequestsIdle(ctx))
}

// Close joins the original resource sequence once. The first uncertain
// close stops dependency release; retained roots remain on this exact Server.
// A caller must retain process lifetime on error (the production run does so).
// This is not proof of all independent writer populations or a handoff grant.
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
		// Reuse the bounded drain ceiling for a fresh final request join. Until
		// it succeeds, not one shared resource/lease may be released.
		joinCtx, cancel := context.WithTimeout(context.Background(), inferenceDrainWindow)
		requestErr := server.streams.waitRequestsIdle(joinCtx)
		cancel()
		if server.closeErr = errors.Join(mainErr, inferenceErr, requestErr); server.closeErr != nil {
			return // sticky error: retain every shared resource on this owner
		}
		for _, resource := range server.resources {
			if resource == nil {
				continue
			}
			if err := resource.Close(); err != nil {
				server.closeErr = err
				return // never close the following store/lease after an unknown join
			}
		}
		server.resources = nil
	})
	return server.closeErr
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

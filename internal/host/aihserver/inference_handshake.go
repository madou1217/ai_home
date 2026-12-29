package aihserver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/requestid"
	"github.com/madou1217/ai_home/internal/runtime/serverlog"
)

const maxHTTPEgressFailoverHops = 2

// accountHandshakeTransport 在显式绑定的出口上处理握手前传输故障：
// 1. Canonical HTTP（未设置 CallerManagedEgressFailover）遇到未建连/握手超时/EOF 时，
//    清理空闲连接、冷却故障节点并轮换车道后在同一请求内透明重试；
// 2. 非出口池或静态代理且开启 StrictPinnedAccount 时，保留握手 EOF 单次补连语义。
type accountHandshakeTransport struct {
	base     *http.Transport
	proxyURL string
	profile  int
	owner    *egressAwareInferenceClient
	egress   inferencegateway.AccountEgressResolver
}

func (t accountHandshakeTransport) CloseIdleConnections() { t.base.CloseIdleConnections() }

func (t accountHandshakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	meta := inferencegateway.AccountProxyMeta(ctx)
	failover, _ := t.egress.(inferencegateway.AccountEgressFailover)
	callerManaged := inferencegateway.CallerManagedEgressFailover(ctx)

	canRewind := req.Body == nil || req.GetBody != nil
	canFailover := !callerManaged &&
		failover != nil &&
		meta.AccountRef != "" &&
		canRewind &&
		req.URL != nil &&
		req.URL.Scheme == "https"

	maxAttempts := 1
	if canFailover {
		maxAttempts = 1 + maxHTTPEgressFailoverHops
	}

	currentBase := t.base
	currentProxyURL := t.proxyURL
	currentReq := req

	for attempt := 0; attempt < maxAttempts; attempt++ {
		started := time.Now()
		resp, err, acquired, handshakeEOF := roundTripWithTrace(currentBase, currentReq)
		if err == nil && resp != nil {
			if failover != nil && meta.AccountRef != "" {
				failover.NoteAccountProxySuccess(meta.AccountRef)
			}
			return resp, nil
		}
		if resp == nil && err != nil && currentBase != nil {
			currentBase.CloseIdleConnections()
		}
		if ctx.Err() != nil {
			return resp, err
		}
		if canFailover && !acquired && isPreConnectEgressError(err) {
			rotated, _, _, nextProxyURL := failover.FailoverAccountProxy(
				ctx,
				meta.Provider,
				meta.AccountRef,
				meta.Model,
				currentProxyURL,
				"http_preconnect_transport",
				started,
			)
			if rotated && attempt+1 < maxAttempts {
				nextCtx := ctx
				if nextProxyURL != "" && nextProxyURL != currentProxyURL && t.owner != nil {
					currentProxyURL = nextProxyURL
					nextCtx = inferencegateway.WithAccountProxyURL(ctx, nextProxyURL)
					if nextBase := t.owner.transportFor(nextProxyURL, t.profile); nextBase != nil {
						currentBase = nextBase
					}
				}
				nextReq := req.Clone(nextCtx)
				if req.Body != nil {
					body, bodyErr := req.GetBody()
					if bodyErr != nil {
						return nil, err
					}
					nextReq.Body = body
				}
				currentReq = nextReq
				continue
			}
		}
		// 单凭 EOF 无法排除请求已发出。必须有握手失败的正向证据，且从未
		// 拿到过连接（包括复用连接）。拨号回调可能与 RoundTrip 返回并发。
		if !callerManaged &&
			attempt == 0 &&
			req.Method == http.MethodPost &&
			req.URL != nil &&
			req.URL.Scheme == "https" &&
			req.GetBody != nil &&
			inferencegateway.StrictPinnedAccount(ctx) &&
			isHandshakeEOF(err) &&
			handshakeEOF &&
			!acquired {
			body, bodyErr := req.GetBody()
			if bodyErr != nil {
				return nil, err
			}
			retry := req.Clone(ctx)
			retry.Body = body
			serverlog.Emit("inference_tls_reconnect", map[string]any{
				"requestId": requestid.FromContext(ctx), "reason": "handshake_eof",
			})
			return currentBase.RoundTrip(retry)
		}
		return resp, err
	}
	return nil, context.DeadlineExceeded
}

func roundTripWithTrace(base *http.Transport, req *http.Request) (*http.Response, error, bool, bool) {
	var handshakeEOF, acquired atomic.Bool
	trace := &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if isHandshakeEOF(err) {
				handshakeEOF.Store(true)
			}
		},
		GotConn: func(httptrace.GotConnInfo) { acquired.Store(true) },
	}
	resp, err := base.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	return resp, err, acquired.Load(), handshakeEOF.Load()
}

func isPreConnectEgressError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var unknownAuth x509.UnknownAuthorityError
	var certInvalid x509.CertificateInvalidError
	var hostErr x509.HostnameError
	if errors.As(err, &unknownAuth) || errors.As(err, &certInvalid) || errors.As(err, &hostErr) {
		return false
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ETIMEDOUT) ||
		errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ENETUNREACH) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"tls handshake timeout",
		"proxyconnect",
		"unexpected eof",
		"connection reset",
		"broken pipe",
		"i/o timeout",
		"connection refused",
		"bad gateway",
		"service unavailable",
		"eof",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func isHandshakeEOF(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

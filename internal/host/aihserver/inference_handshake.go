package aihserver

import (
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/requestid"
	"github.com/madou1217/ai_home/internal/runtime/serverlog"
)

// accountHandshakeTransport 只在显式绑定的同一出口上补连一次。放在 Client
// 内部，共用原请求的总超时、取消信号和账号连接池，不重新路由或回落直连。
type accountHandshakeTransport struct {
	base *http.Transport
}

func (t accountHandshakeTransport) CloseIdleConnections() { t.base.CloseIdleConnections() }

func (t accountHandshakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	if req.Method != http.MethodPost || req.URL.Scheme != "https" || req.GetBody == nil || !inferencegateway.StrictPinnedAccount(ctx) {
		return t.base.RoundTrip(req)
	}
	// 单凭 EOF 无法排除请求已发出。必须有握手失败的正向证据，且从未
	// 拿到过连接（包括复用连接）。拨号回调可能与 RoundTrip 返回并发。
	var handshakeEOF, acquired atomic.Bool
	trace := &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if isHandshakeEOF(err) {
				handshakeEOF.Store(true)
			}
		},
		GotConn: func(httptrace.GotConnInfo) { acquired.Store(true) },
	}
	resp, err := t.base.RoundTrip(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if resp != nil || !isHandshakeEOF(err) || !handshakeEOF.Load() || acquired.Load() || ctx.Err() != nil {
		return resp, err
	}
	body, bodyErr := req.GetBody()
	if bodyErr != nil {
		return nil, err
	}
	retry := req.Clone(ctx)
	retry.Body = body
	serverlog.Emit("inference_tls_reconnect", map[string]any{
		"requestId": requestid.FromContext(ctx), "reason": "handshake_eof",
	})
	return t.base.RoundTrip(retry)
}

func isHandshakeEOF(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

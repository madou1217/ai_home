package responses

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"syscall"

	"github.com/madou1217/ai_home/application/inferencegateway"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/failureprovenance"
	"github.com/madou1217/ai_home/internal/adapters/attemptfailure"
	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
	"golang.org/x/net/http2"
)

// newAttemptFailure 保留 Codex 包内错误边界并复用共享失败映射。
func newAttemptFailure(
	classification sharedfailure.Classification,
) (inferencegateway.AttemptFailure, error) {
	failure, err := attemptfailure.New(classification)
	if err != nil {
		return inferencegateway.AttemptFailure{}, ErrInvalidUpstreamResponse
	}
	return failure, nil
}

// newClassifiedFailure 创建不携带 Provider 正文的本地稳定失败。
func newClassifiedFailure(
	kind runtimecore.FailureKind,
) (inferencegateway.AttemptFailure, error) {
	failure, err := attemptfailure.NewClassified(kind)
	if err != nil {
		return inferencegateway.AttemptFailure{}, ErrInvalidUpstreamResponse
	}
	return failure, nil
}

// newTransportFailure 按 Go 错误身份分类，不读取错误文本。
func newTransportFailure(
	err error,
) (inferencegateway.AttemptFailure, error) {
	classification, classifyErr := sharedfailure.ClassifyTransportError(err)
	if classifyErr != nil {
		return inferencegateway.AttemptFailure{}, ErrInvalidUpstreamResponse
	}
	return newAttemptFailure(classification.WithProvenance(failureprovenance.New(
		failureprovenance.SourceTransport, transportSignal(err), "codex", "", "", 0,
	)))
}

// 不读取 url.Error 的文本：里面可能包含出口地址或请求参数。诊断信号
// 只区分网络阶段，不改变账号冷却策略，也不据此重放 POST。
func transportSignal(err error) string {
	var cert *tls.CertificateVerificationError
	var dns *net.DNSError
	var h2Stream http2.StreamError
	var op *net.OpError
	switch {
	case errors.Is(err, io.EOF):
		return "codex.http.eof"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "codex.http.unexpected_eof"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "codex.http.connection_refused"
	case errors.As(err, &h2Stream):
		return "codex.http.http2_stream_error"
	case errors.Is(err, syscall.EPIPE):
		return "codex.http.broken_pipe"
	case errors.As(err, &cert):
		return "codex.http.tls_certificate"
	case errors.As(err, &dns):
		return "codex.http.dns"
	case errors.As(err, &op):
		return "codex.http.network"
	default:
		return "codex.http.transport"
	}
}

// newIncompleteStreamFailure 分类提前断流并保留 Codex 包错误边界。
func newIncompleteStreamFailure(
	err error,
) (inferencegateway.AttemptFailure, error) {
	classification, classifyErr := sharedfailure.ClassifyIncompleteStream(err)
	if classifyErr != nil {
		return inferencegateway.AttemptFailure{}, ErrInvalidUpstreamResponse
	}
	return newAttemptFailure(classification.WithProvenance(failureprovenance.New(
		failureprovenance.SourceTransport, "codex.stream.incomplete", "codex", "", "", 0,
	)))
}

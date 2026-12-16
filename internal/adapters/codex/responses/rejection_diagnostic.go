package responses

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/madou1217/ai_home/application/effortalign"
	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
)

// 上游拒绝请求（4xx 参数类错误）时的低敏诊断。
//
// 客户端只看到"上游拒绝当前请求参数"，没有这条诊断就无法知道 Go 的编码与上游合同在哪个
// 字段不一致。只记录状态码和明确登记的标识，不提取可能回显请求或凭据的自由文本。

// maxRejectionBodyBytes 限制为诊断缓冲的上游错误体。
const maxRejectionBodyBytes = 64 * 1024

// UpstreamRejection 是一次上游拒绝请求的低敏事实。
type UpstreamRejection struct {
	Model      string
	StatusCode int
	Type       string
	Code       string
	Param      string
}

// ObserveEffortLadders 注入目标模型的推理强度档位来源。
//
// nil 表示 Go 不承接强度对齐：请求原样透传，档位收敛仍由 projectReasoningEffort 决定。
func (adapter *Adapter) ObserveEffortLadders(ladders effortalign.LadderReader) {
	if adapter == nil {
		return
	}
	adapter.aligner = effortalign.New(ladders)
}

// ObserveRejections 注册上游拒绝观察器；只在组合根装配期调用。
func (adapter *Adapter) ObserveRejections(observer func(UpstreamRejection)) {
	if adapter != nil {
		adapter.rejections = observer
	}
}

// bufferRejectionBody 读出有界错误体并返回可重放的 Body，供分类器与诊断共用。
func bufferRejectionBody(response *http.Response) []byte {
	payload, _ := io.ReadAll(io.LimitReader(response.Body, maxRejectionBodyBytes))
	response.Body = io.NopCloser(bytes.NewReader(payload))
	return payload
}

// reportRejection 对 4xx（认证与限流除外）解析错误体并通知观察器。
func (adapter *Adapter) reportRejection(model string, statusCode int, payload []byte) {
	if adapter.rejections == nil ||
		statusCode < http.StatusBadRequest ||
		statusCode >= http.StatusInternalServerError ||
		statusCode == http.StatusUnauthorized ||
		statusCode == http.StatusTooManyRequests {
		return
	}
	var envelope struct {
		Error struct {
			Type  string `json:"type"`
			Code  string `json:"code"`
			Param string `json:"param"`
		} `json:"error"`
	}
	_ = json.Unmarshal(payload, &envelope)
	adapter.rejections(UpstreamRejection{
		Model:      model,
		StatusCode: statusCode,
		Type:       sharedfailure.DiagnosticToken(envelope.Error.Type),
		Code:       sharedfailure.DiagnosticToken(envelope.Error.Code),
		Param:      rejectionParam(envelope.Error.Param),
	})
}

// 只输出本适配器能发送的固定字段，不保留动态路径、工具名或参数值。
func rejectionParam(value string) string {
	switch value {
	case "model", "instructions", "input", "tools", "tool_choice", "parallel_tool_calls",
		"reasoning", "reasoning.effort", "reasoning.summary", "store", "stream", "include",
		"service_tier", "prompt_cache_key", "text", "text.format", "text.format.schema", "client_metadata":
		return value
	default:
		return ""
	}
}

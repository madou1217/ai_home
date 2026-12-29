package responses

import (
	"encoding/json"
	"fmt"

	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
)

// decodeDiagnosticError 只保存 Codex Responses 上游解码失败的结构类别与状态机位置。
// 任意正文、文本、工具参数、加密推理内容和 Token 都不会进入该值。
type decodeDiagnosticError struct {
	branch    string
	eventType string
	wireType  string
	itemType  string
	bytes     int
	started   bool
	terminal  bool
	itemCount int
}

// Error 返回可以安全写入服务日志的固定字段诊断。
func (err decodeDiagnosticError) Error() string {
	return fmt.Sprintf(
		"Codex Responses upstream decode rejected: branch=%s event=%s wire=%s item=%s bytes=%d started=%t terminal=%t items=%d",
		err.branch,
		err.eventType,
		err.wireType,
		err.itemType,
		err.bytes,
		err.started,
		err.terminal,
		err.itemCount,
	)
}

// Unwrap 保留稳定的上游结构错误分类。
func (decodeDiagnosticError) Unwrap() error {
	return ErrInvalidUpstreamResponse
}

// ObserveDecodeErrors 注册低敏解码诊断观察器；只在组合根装配期调用。
func (adapter *Adapter) ObserveDecodeErrors(observer func(error)) {
	if adapter != nil {
		adapter.decodeErrors = observer
	}
}

// observeDecodeError 安全地把低敏解码诊断交给观察器。
func (adapter *Adapter) observeDecodeError(err error) {
	if adapter != nil && adapter.decodeErrors != nil && err != nil {
		adapter.decodeErrors(err)
	}
}

// newDecodeDiagnosticError 构造只含结构类别的 Codex Responses 解码诊断。
func newDecodeDiagnosticError(
	branch string,
	eventType string,
	wireType string,
	itemRaw json.RawMessage,
	byteLen int,
	decoder *responseDecoder,
) error {
	diagnostic := decodeDiagnosticError{
		branch:    branch,
		eventType: safeDiagnosticToken(eventType),
		wireType:  safeDiagnosticToken(wireType),
		itemType:  decodeDiagnosticItemType(itemRaw),
		bytes:     byteLen,
	}
	if decoder != nil {
		diagnostic.started = decoder.started
		diagnostic.terminal = decoder.terminal
		diagnostic.itemCount = len(decoder.items)
	}
	return diagnostic
}

func safeDiagnosticToken(value string) string {
	if value == "" {
		return "none"
	}
	token := sharedfailure.DiagnosticToken(value)
	if token == "" {
		return "invalid"
	}
	return token
}

func decodeDiagnosticItemType(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "none"
	}
	var item struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return "invalid"
	}
	return safeDiagnosticToken(item.Type)
}

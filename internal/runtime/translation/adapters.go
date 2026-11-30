package translation

import "net/http"

// MaxAdapterResponseBytes bounds complete upstream/plugin responses.
const MaxAdapterResponseBytes = 2 * 1024 * 1024

// UsageSummary 表示一次翻译请求消耗的用量统计。
type UsageSummary struct {
	InputTokens      int `json:"inputTokens,omitempty"`
	OutputTokens     int `json:"outputTokens,omitempty"`
	BilledCharacters int `json:"billedCharacters,omitempty"`
	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens,omitempty"`
}

// AdapterClient 描述直连 HTTP 适配器使用的窄 HTTP 客户端端口。
type AdapterClient interface {
	Do(req *http.Request) (*http.Response, error)
}

func adapterFailure(code string, message string, status int, retryable bool) RunResult {
	return RunResult{
		OK: false,
		Error: &ExecutionError{
			Code:      code,
			Message:   message,
			Status:    status,
			Retryable: retryable,
		},
	}
}

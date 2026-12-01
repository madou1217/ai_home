package translation

import "net/http"

// MaxAdapterResponseBytes bounds complete upstream/plugin responses.
const MaxAdapterResponseBytes = 2 * 1024 * 1024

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

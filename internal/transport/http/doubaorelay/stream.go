package doubaorelay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const (
	maxChatPromptBytes   = 900 * 1024
	maxStderrCapture     = 8 * 1024
	defaultRelayTimeout  = 5 * time.Minute
	cleanupDeleteTimeout = 8 * time.Second
)

var validDoubaoEfforts = map[string]bool{
	"none":    true,
	"minimal": true,
	"low":     true,
	"medium":  true,
	"high":    true,
	"xhigh":   true,
	"max":     true,
}

type chatCompletionRequest struct {
	Model           string        `json:"model"`
	Messages        []chatMessage `json:"messages"`
	ReasoningEffort string        `json:"reasoning_effort"`
	Reasoning       *struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
}

type chatMessage struct {
	Role    string          `json:"role"`
	Name    string          `json:"name,omitempty"`
	Content json.RawMessage `json:"content"`
}

type cliStreamLine struct {
	Type      string   `json:"type"`
	Subtype   string   `json:"subtype"`
	IsError   bool     `json:"is_error"`
	SessionID string   `json:"session_id"`
	MessageID string   `json:"message_id"`
	Errors    []string `json:"errors"`
	Error     *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Event *struct {
		Type  string `json:"type"`
		Index int    `json:"index"`
		Delta *struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"delta"`
	} `json:"event"`
	Result *struct {
		Type    string `json:"type"`
		Content string `json:"content"`
	} `json:"result"`
}

// ExecuteUpstream 在隔离投影下执行官方 doubao CLI 并把 stream-json 实时翻译为标准 OpenAI SSE。
func (provider *Provider) ExecuteUpstream(request *http.Request) (*http.Response, error) {
	if provider == nil || !provider.resolved {
		return jsonErrorResponse(http.StatusServiceUnavailable, "server_error", "doubao_account_unavailable", "豆包账号尚未完成 CLI 会话登录"), nil
	}
	ctx := request.Context()
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultRelayTimeout)
		// 仅在出错提前返回时取消；成功进入流式管道后由流结束 goroutine 释放。
		return provider.executeWithContext(ctx, cancel, request)
	}
	return provider.executeWithContext(ctx, nil, request)
}

func (provider *Provider) executeWithContext(
	ctx context.Context,
	cancel context.CancelFunc,
	request *http.Request,
) (*http.Response, error) {
	releaseCancel := func() {
		if cancel != nil {
			cancel()
		}
	}

	rawBody, err := io.ReadAll(io.LimitReader(request.Body, 4*1024*1024))
	if err != nil {
		releaseCancel()
		return jsonErrorResponse(http.StatusBadRequest, "invalid_request_error", "invalid_body", "读取请求体失败"), nil
	}
	var parsed chatCompletionRequest
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		releaseCancel()
		return jsonErrorResponse(http.StatusBadRequest, "invalid_request_error", "invalid_json", "请求体 JSON 格式错误"), nil
	}
	promptText := buildPromptFromMessages(parsed.Messages)
	if strings.TrimSpace(promptText) == "" {
		releaseCancel()
		return jsonErrorResponse(http.StatusBadRequest, "invalid_request_error", "empty_messages", "messages 不能为空"), nil
	}
	if len(promptText) > maxChatPromptBytes {
		promptText = promptText[:maxChatPromptBytes]
	}

	modelID := strings.TrimSpace(parsed.Model)
	if modelID == "" {
		modelID = strings.TrimSpace(provider.modelID)
	}
	cliModel := normalizeCLIModelArg(modelID)
	effort := resolveEffort(parsed)

	binaryPath, err := providercli.ResolveBinary(ProviderID, "doubao")
	if err != nil || strings.TrimSpace(binaryPath) == "" {
		releaseCancel()
		return jsonErrorResponse(http.StatusServiceUnavailable, "server_error", "doubao_cli_missing", "本机未找到官方 doubao CLI"), nil
	}

	rootDir, cleanupDir, err := provider.prepareProjection(ctx)
	if err != nil {
		releaseCancel()
		return jsonErrorResponse(http.StatusServiceUnavailable, "server_error", "doubao_projection_failed", fmt.Sprintf("准备豆包隔离环境失败: %v", err)), nil
	}
	cleanupOnce := func() {
		if cleanupDir != nil {
			cleanupDir()
			cleanupDir = nil
		}
	}

	args := []string{"-p", "-", "--output-format", "stream-json", "--permission-mode", "ask_always"}
	if cliModel != "" {
		args = append(args, "--model", cliModel)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}

	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.Env = isolatedDoubaoEnv(rootDir)
	cmd.Stdin = strings.NewReader(promptText)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		cleanupOnce()
		releaseCancel()
		return nil, err
	}
	var stderrBuf limitedBuffer
	stderrBuf.limit = maxStderrCapture
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		cleanupOnce()
		releaseCancel()
		return nil, err
	}

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	completionID := newCompletionID()
	createdAt := time.Now().Unix()
	responseModel := modelID
	if responseModel == "" {
		responseModel = "doubao"
	}
	promptTokens := estimateTokens(promptText)

	// 先读取首条实质性事件（首段文本/思考增量或结束/错误），保证鉴权失败/模型非法/限流能在写 200 头之前
	// 映射成精准 HTTP 错误码，让 relaycore 正确驱动运行态与多号故障转移。
	var (
		sessionID     string
		firstEvents   []cliStreamLine
		sawTerminal   bool
		preStreamErr  *http.Response
	)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev cliStreamLine
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.SessionID != "" {
			sessionID = ev.SessionID
		}
		if ev.Type == "result" && ev.IsError {
			preStreamErr = classifyCLIErrorResponse(ev, stderrBuf.String())
			sawTerminal = true
			break
		}
		if ev.Type == "stream_event" && ev.Event != nil && ev.Event.Delta != nil {
			firstEvents = append(firstEvents, ev)
			break
		}
		if ev.Type == "result" {
			firstEvents = append(firstEvents, ev)
			sawTerminal = true
			break
		}
	}

	if preStreamErr != nil {
		_ = cmd.Wait()
		cleanupOnce()
		releaseCancel()
		return preStreamErr, nil
	}
	if len(firstEvents) == 0 {
		waitErr := cmd.Wait()
		cleanupOnce()
		releaseCancel()
		detail := strings.TrimSpace(stderrBuf.String())
		if detail == "" && waitErr != nil {
			detail = waitErr.Error()
		}
		if detail == "" {
			detail = "豆包 CLI 未返回有效响应"
		}
		return classifyCLIErrorText(detail), nil
	}

	pr, pw := io.Pipe()
	go func() {
		defer func() {
			_ = pw.Close()
			_ = cmd.Wait()
			if sessionID != "" && cleanupDir == nil {
				deleteEphemeralSessionAsync(binaryPath, rootDir, sessionID)
			}
			cleanupOnce()
			releaseCancel()
		}()

		var (
			sentRole       bool
			emittedText    strings.Builder
			emittedReason  strings.Builder
			finalContent   string
			finishedStream bool
		)
		writeChunk := func(payload map[string]any) bool {
			encoded, merr := json.Marshal(payload)
			if merr != nil {
				return false
			}
			_, werr := pw.Write(append(append([]byte("data: "), encoded...), '\n', '\n'))
			return werr == nil
		}
		emitDelta := func(content, reasoning string) bool {
			delta := map[string]any{}
			if !sentRole {
				delta["role"] = "assistant"
				sentRole = true
			}
			if content != "" {
				delta["content"] = content
				emittedText.WriteString(content)
			}
			if reasoning != "" {
				delta["reasoning_content"] = reasoning
				emittedReason.WriteString(reasoning)
			}
			if len(delta) == 0 {
				return true
			}
			return writeChunk(map[string]any{
				"id":      completionID,
				"object":  "chat.completion.chunk",
				"created": createdAt,
				"model":   responseModel,
				"choices": []map[string]any{{
					"index":         0,
					"delta":         delta,
					"finish_reason": nil,
				}},
			})
		}

		handleEvent := func(ev cliStreamLine) bool {
			if ev.SessionID != "" {
				sessionID = ev.SessionID
			}
			switch ev.Type {
			case "stream_event":
				if ev.Event == nil || ev.Event.Delta == nil {
					return true
				}
				switch ev.Event.Delta.Type {
				case "text_delta":
					if ev.Event.Delta.Text != "" {
						return emitDelta(ev.Event.Delta.Text, "")
					}
				case "thinking_delta", "reasoning_delta":
					thinking := ev.Event.Delta.Thinking
					if thinking == "" {
						thinking = ev.Event.Delta.Text
					}
					if thinking != "" {
						return emitDelta("", thinking)
					}
				}
			case "result":
				if ev.IsError {
					errMsg := extractCLIErrorMessage(ev, stderrBuf.String())
					_ = writeChunk(map[string]any{
						"error": map[string]any{
							"message": errMsg,
							"type":    "server_error",
							"code":    "doubao_stream_error",
						},
					})
					finishedStream = true
					return false
				}
				if ev.Result != nil && ev.Result.Content != "" {
					finalContent = ev.Result.Content
				}
				finishedStream = true
			}
			return true
		}

		for _, ev := range firstEvents {
			if !handleEvent(ev) {
				return
			}
		}
		if !sawTerminal {
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if !strings.HasPrefix(line, "{") {
					continue
				}
				var ev cliStreamLine
				if json.Unmarshal([]byte(line), &ev) != nil {
					continue
				}
				if !handleEvent(ev) {
					return
				}
				if finishedStream {
					break
				}
			}
		}

		// 若上游未推增量帧但 result 带回了正文，补发一帧内容避免聚合器判空。
		if emittedText.Len() == 0 && finalContent != "" {
			if !emitDelta(finalContent, "") {
				return
			}
		}
		if !sentRole {
			_ = emitDelta("", "")
		}

		// 结束帧：finish_reason=stop。
		if !writeChunk(map[string]any{
			"id":      completionID,
			"object":  "chat.completion.chunk",
			"created": createdAt,
			"model":   responseModel,
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{},
				"finish_reason": "stop",
			}},
		}) {
			return
		}

		// 尾帧输出估算 token 用量，由 relaycore.UsageRecorder 写入模型用量账本。
		answerTokens := estimateTokens(emittedText.String())
		reasoningTokens := estimateTokens(emittedReason.String())
		completionTokens := answerTokens + reasoningTokens
		if completionTokens == 0 && (emittedText.Len() > 0 || emittedReason.Len() > 0) {
			completionTokens = 1
		}
		usageObj := map[string]any{
			"prompt_tokens":     promptTokens,
			"completion_tokens": completionTokens,
			"total_tokens":      promptTokens + completionTokens,
		}
		if reasoningTokens > 0 {
			usageObj["completion_tokens_details"] = map[string]any{
				"reasoning_tokens": reasoningTokens,
			}
		}
		_ = writeChunk(map[string]any{
			"id":      completionID,
			"object":  "chat.completion.chunk",
			"created": createdAt,
			"model":   responseModel,
			"choices": []any{},
			"usage":   usageObj,
		})
		_, _ = pw.Write([]byte("data: [DONE]\n\n"))
	}()

	header := make(http.Header)
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-cache")
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     header,
		Body:       pr,
	}, nil
}

func deleteEphemeralSessionAsync(binaryPath, rootDir, sessionID string) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(binaryPath) == "" || strings.TrimSpace(rootDir) == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), cleanupDeleteTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, binaryPath, "delete", sessionID, "--yes")
		cmd.Env = isolatedDoubaoEnv(rootDir)
		_ = cmd.Run()
	}()
}

func buildPromptFromMessages(messages []chatMessage) string {
	type rendered struct {
		role string
		text string
	}
	items := make([]rendered, 0, len(messages))
	for _, msg := range messages {
		text := extractMessageContent(msg.Content)
		if strings.TrimSpace(text) == "" {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		if role == "" {
			role = "user"
		}
		items = append(items, rendered{role: role, text: text})
	}
	if len(items) == 0 {
		return ""
	}
	if len(items) == 1 && items[0].role == "user" {
		return items[0].text
	}
	var sb strings.Builder
	for i, item := range items {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		switch item.role {
		case "system", "developer":
			sb.WriteString("[System]\n")
		case "assistant":
			sb.WriteString("[Assistant]\n")
		case "tool":
			sb.WriteString("[Tool]\n")
		default:
			sb.WriteString("[User]\n")
		}
		sb.WriteString(item.text)
	}
	return sb.String()
}

func extractMessageContent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
		return ""
	}
	if trimmed[0] == '[' {
		var parts []map[string]any
		if json.Unmarshal(trimmed, &parts) != nil {
			return ""
		}
		var sb strings.Builder
		for _, part := range parts {
			if txt, ok := part["text"].(string); ok && txt != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(txt)
			} else if txt, ok := part["content"].(string); ok && txt != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(txt)
			}
		}
		return sb.String()
	}
	return ""
}

func normalizeCLIModelArg(model string) string {
	m := strings.TrimSpace(model)
	if strings.HasPrefix(strings.ToLower(m), "doubao/") {
		m = strings.TrimSpace(m[len("doubao/"):])
	}
	switch strings.ToLower(m) {
	case "", "auto", "default", "doubao":
		return ""
	default:
		return m
	}
}

func resolveEffort(req chatCompletionRequest) string {
	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	if effort == "" && req.Reasoning != nil {
		effort = strings.ToLower(strings.TrimSpace(req.Reasoning.Effort))
	}
	if validDoubaoEfforts[effort] {
		return effort
	}
	return ""
}

func extractCLIErrorMessage(ev cliStreamLine, stderrText string) string {
	if len(ev.Errors) > 0 {
		if msg := strings.TrimSpace(strings.Join(ev.Errors, "; ")); msg != "" {
			return msg
		}
	}
	if ev.Error != nil && strings.TrimSpace(ev.Error.Message) != "" {
		return strings.TrimSpace(ev.Error.Message)
	}
	if ev.Error != nil && strings.TrimSpace(ev.Error.Code) != "" {
		return strings.TrimSpace(ev.Error.Code)
	}
	if msg := strings.TrimSpace(stderrText); msg != "" {
		if len(msg) > 400 {
			return msg[:400]
		}
		return msg
	}
	return "豆包 CLI 执行失败"
}

func classifyCLIErrorResponse(ev cliStreamLine, stderrText string) *http.Response {
	code := ""
	if ev.Error != nil {
		code = strings.ToLower(strings.TrimSpace(ev.Error.Code))
	}
	msg := extractCLIErrorMessage(ev, stderrText)
	switch code {
	case "login_required", "auth_unavailable", "unauthorized", "session_expired":
		return jsonErrorResponse(http.StatusUnauthorized, "authentication_error", code, msg)
	case "quota_exceeded", "rate_limit", "rate_limited", "too_many_requests":
		return jsonErrorResponse(http.StatusTooManyRequests, "rate_limit_error", code, msg)
	case "invalid_arguments":
		return jsonErrorResponse(http.StatusBadRequest, "invalid_request_error", code, msg)
	}
	return classifyCLIErrorText(msg)
}

func classifyCLIErrorText(msg string) *http.Response {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "login_required") || strings.Contains(lower, "auth_unavailable") ||
		strings.Contains(msg, "未登录") || strings.Contains(msg, "登录已过期") || strings.Contains(msg, "会话已失效"):
		return jsonErrorResponse(http.StatusUnauthorized, "authentication_error", "doubao_auth_required", msg)
	case strings.Contains(lower, "quota_exceeded") || strings.Contains(lower, "rate_limit") ||
		strings.Contains(msg, "限流") || strings.Contains(msg, "频率") || strings.Contains(msg, "额度"):
		return jsonErrorResponse(http.StatusTooManyRequests, "rate_limit_error", "doubao_rate_limited", msg)
	case strings.Contains(lower, "invalid_arguments") || strings.Contains(msg, "不支持此模型"):
		return jsonErrorResponse(http.StatusBadRequest, "invalid_request_error", "invalid_model", msg)
	default:
		return jsonErrorResponse(http.StatusBadGateway, "server_error", "doubao_cli_error", msg)
	}
}

// estimateTokens 以 CJK/ASCII 混合口径估算 token 数，供网关用量记账与统计展示。
func estimateTokens(text string) int64 {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	var cjkCount, otherRunes int64
	for _, r := range text {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			cjkCount++
		} else {
			otherRunes++
		}
	}
	est := (cjkCount*2+2)/3 + (otherRunes+3)/4
	if est <= 0 && utf8.RuneCountInString(text) > 0 {
		return 1
	}
	return est
}

func isolatedDoubaoEnv(rootDir string) []string {
	stripped := map[string]struct{}{
		"HOME":                       {},
		"USERPROFILE":                {},
		"CFFIXED_USER_HOME":          {},
		"TMPDIR":                     {},
		"DOUBAO_USER_ID":             {},
		"DOUBAO_CLI_EVAL_UID":        {},
		"DOUBAO_CLI_EVAL_SESSION_ID": {},
	}
	base := os.Environ()
	out := make([]string, 0, len(base)+4)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, skip := stripped[k]; skip {
			continue
		}
		out = append(out, kv)
	}
	tmpDir := filepath.Join(rootDir, "tmp") + string(filepath.Separator)
	_ = os.MkdirAll(filepath.Join(rootDir, "tmp"), 0o700)
	out = append(out,
		"HOME="+rootDir,
		"USERPROFILE="+rootDir,
		"CFFIXED_USER_HOME="+rootDir,
		"TMPDIR="+tmpDir,
	)
	return out
}

func newCompletionID() string {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return "chatcmpl-db-" + hex.EncodeToString(buf)
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

func newBytesReadCloser(data []byte) io.ReadCloser {
	return io.NopCloser(bytes.NewReader(data))
}

package zcodeprofile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/accounts/identityderive"
)

const (
	// DefaultBaseURL 是 BigModel 客户信息接口；与 Node zcode-profile.js 同端点。
	DefaultBaseURL = "https://bigmodel.cn/api/biz/customer/getCustomerInfo"
	// DefaultTTL 是成功补全后的缓存有效期（rawProfile.zcodeProfileFetchedAt）。
	DefaultTTL = 6 * time.Hour
	// DefaultFailureTTL 是进程内失败节流窗口；失败不落库，避免把上游暂时不可用写成永久事实。
	DefaultFailureTTL = 10 * time.Minute
	// DefaultTimeout 是单次客户信息请求超时。
	DefaultTimeout = 6 * time.Second
	// DefaultUserAgent 与 Node 旧实现保持一致。
	DefaultUserAgent = "ZCode/2.0"

	maxCustomerInfoBytes = 256 * 1024
	userInfoKey          = "oauth:bigmodel:user_info"
	accessTokenKey       = "oauth:bigmodel:access_token"
)

// mergeZcodeCustomerInfo 把 getCustomerInfo 的 data 合并进 bigmodel user_info。
//
// 规则与 Node zcode-profile.js 一致：不覆盖已有更具体事实；已有完整邮箱不降级成
// 上游打码邮箱，空值/打码邮箱可被完整邮箱替换；手机号归一化后保留掩码；
// 只有顶层展示名完全缺失时才用客户名补位；写入 rawProfile.zcodeProfileFetchedAt 作为 TTL。
func mergeZcodeCustomerInfo(userInfo, customer map[string]any, nowMS int64) map[string]any {
	base := copyMap(userInfo)
	raw := copyMap(mapValue(base["rawProfile"]))
	if raw == nil {
		raw = map[string]any{}
	}
	phone := identityderive.NormalizePhone(text(customer["phoneNumber"]))
	apiEmail := normalizeEmail(text(customer["email"]))
	name := text(customer["nickName"])
	if name == "" {
		name = text(customer["customerName"])
	}
	customerID := text(customer["customerNumber"])
	if customerID == "" {
		customerID = text(customer["id"])
	}
	avatar := text(customer["avatar"])
	if avatar == "" {
		avatar = text(customer["avatarUrl"])
	}

	if phone != "" {
		raw["phoneNumber"] = phone
	}
	currentEmail := normalizeEmail(text(raw["email"]))
	if apiEmail != "" && (currentEmail == "" || (!isMaskedEmail(apiEmail) && isMaskedEmail(currentEmail))) {
		raw["email"] = apiEmail
	}
	if name != "" && text(raw["name"]) == "" {
		raw["name"] = name
	}
	if customerID != "" && text(raw["user_id"]) == "" {
		raw["user_id"] = customerID
	}
	if avatar != "" && text(raw["avatar"]) == "" {
		raw["avatar"] = avatar
	}
	raw["zcodeProfileFetchedAt"] = nowMS

	next := base
	if next == nil {
		next = map[string]any{}
	}
	next["rawProfile"] = raw
	if customerID != "" && text(next["id"]) == "" && text(next["user_id"]) == "" {
		next["id"] = customerID
	}
	if name != "" && text(next["displayName"]) == "" && text(next["username"]) == "" && text(next["name"]) == "" {
		next["displayName"] = name
		next["username"] = name
	}
	return next
}

// fetchBigModelCustomerInfo 调 BigModel 客户信息接口；第二个返回值非空表示失败原因。
func fetchBigModelCustomerInfo(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	accessToken string,
	userAgent string,
	timeout time.Duration,
) (map[string]any, string) {
	token := strings.TrimSpace(accessToken)
	if token == "" {
		return nil, "missing_access_token"
	}
	if client == nil {
		client = http.DefaultClient
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, baseURL, nil)
	if err != nil {
		return nil, "request_failed"
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", userAgent)
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(requestCtx.Err(), context.DeadlineExceeded) {
			return nil, "timeout"
		}
		return nil, "request_failed"
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Sprintf("http_%d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxCustomerInfoBytes))
	if err != nil {
		return nil, "invalid_response"
	}
	var envelope struct {
		Code    any             `json:"code"`
		Success *bool           `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return nil, "invalid_response"
	}
	if envelope.Success != nil && !*envelope.Success {
		return nil, "business_error"
	}
	if len(envelope.Data) == 0 {
		return nil, "business_error"
	}
	var customer map[string]any
	dataDecoder := json.NewDecoder(bytes.NewReader(envelope.Data))
	dataDecoder.UseNumber()
	if err := dataDecoder.Decode(&customer); err != nil || customer == nil {
		return nil, "business_error"
	}
	if code, numeric := numericCode(envelope.Code); numeric && code != 0 && code != 200 {
		return nil, fmt.Sprintf("code_%v", code)
	}
	return customer, ""
}

func numericCode(value any) (float64, bool) {
	switch typed := value.(type) {
	case nil:
		return 0, false
	case json.Number:
		parsed, err := strconv.ParseFloat(typed.String(), 64)
		return parsed, err == nil
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func zcodeProfileFetchedAt(userInfo map[string]any) int64 {
	raw := mapValue(userInfo["rawProfile"])
	if raw == nil {
		return 0
	}
	switch value := raw["zcodeProfileFetchedAt"].(type) {
	case json.Number:
		parsed, _ := value.Int64()
		return parsed
	case float64:
		return int64(value)
	case int64:
		return value
	case int:
		return int64(value)
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		return parsed
	default:
		return 0
	}
}

func text(value any) string {
	if typed, ok := value.(string); ok {
		return strings.TrimSpace(typed)
	}
	return ""
}

func normalizeEmail(value string) string {
	email := strings.ToLower(strings.TrimSpace(value))
	if !strings.Contains(email, "@") {
		return ""
	}
	return email
}

func isMaskedEmail(value string) bool {
	at := strings.LastIndex(value, "@")
	if at <= 0 {
		return false
	}
	return strings.Contains(value[:at], "*")
}

func mapValue(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	return nil
}

func copyMap(source map[string]any) map[string]any {
	if source == nil {
		return map[string]any{}
	}
	copied := make(map[string]any, len(source))
	for key, value := range source {
		copied[key] = value
	}
	return copied
}

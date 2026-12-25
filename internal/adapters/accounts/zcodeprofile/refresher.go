package zcodeprofile

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// Store 是身份补全依赖的最小持久化端口，由 sqliteaccount.Store 实现。
type Store interface {
	GetCredentialSnapshot(ctx context.Context, accountRef accountcore.AccountRef) (accountapp.CredentialSnapshot, error)
	CompareAndSwapZcodeUserInfo(
		ctx context.Context,
		accountRef accountcore.AccountRef,
		expectedUpdatedAt time.Time,
		userInfo map[string]any,
	) (bool, error)
}

// Options 控制补全器行为；零值套用与 Node 旧实现一致的默认值。
type Options struct {
	Client     *http.Client
	BaseURL    string
	Now        func() time.Time
	TTL        time.Duration
	FailureTTL time.Duration
	Timeout    time.Duration
	UserAgent  string
}

// Result 描述一次补全尝试的结果。
type Result struct {
	Updated bool
	Skipped bool
	Failed  bool
	Reason  string
}

// Refresher 异步补全 zcode bigmodel 账号的身份（目前负责手机号/邮箱）。
type Refresher struct {
	store      Store
	client     *http.Client
	baseURL    string
	now        func() time.Time
	ttl        time.Duration
	failureTTL time.Duration
	timeout    time.Duration
	userAgent  string

	mu       sync.Mutex
	failures map[string]int64
	inflight map[string]bool
}

// New 创建 zcode 身份补全器。
func New(store Store, options Options) (*Refresher, error) {
	if store == nil {
		return nil, accountapp.ErrInvalidCredentialReplacement
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	ttl := options.TTL
	if ttl == 0 {
		ttl = DefaultTTL
	}
	failureTTL := options.FailureTTL
	if failureTTL == 0 {
		failureTTL = DefaultFailureTTL
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	baseURL := strings.TrimSpace(options.BaseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	userAgent := strings.TrimSpace(options.UserAgent)
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	client := options.Client
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	return &Refresher{
		store:      store,
		client:     client,
		baseURL:    baseURL,
		now:        now,
		ttl:        ttl,
		failureTTL: failureTTL,
		timeout:    timeout,
		userAgent:  userAgent,
		failures:   make(map[string]int64),
		inflight:   make(map[string]bool),
	}, nil
}

// Refresh 按 TTL/失败节流决定是否向 BigModel 拉取客户信息，并 CAS 写回 user_info。
//
// 只对 bigmodel 区域生效；zai 的 user_info 已带邮箱/手机号。补全只改身份元数据，
// 不触碰 token/代际；失败静默并节流，绝不影响账号页首帧。
func (refresher *Refresher) Refresh(ctx context.Context, accountRef accountcore.AccountRef) (Result, error) {
	if refresher == nil || refresher.store == nil {
		return Result{Skipped: true, Reason: "unavailable"}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Result{Skipped: true, Reason: "cancelled"}, err
	}
	key := accountRef.String() + ":bigmodel"
	nowMS := refresher.now().UTC().UnixMilli()

	refresher.mu.Lock()
	if refresher.inflight[key] {
		refresher.mu.Unlock()
		return Result{Skipped: true, Reason: "in_flight"}, nil
	}
	if failedAt := refresher.failures[key]; failedAt > 0 && nowMS-failedAt < refresher.failureTTL.Milliseconds() {
		refresher.mu.Unlock()
		return Result{Skipped: true, Reason: "recent_failure"}, nil
	}
	refresher.inflight[key] = true
	refresher.mu.Unlock()
	defer func() {
		refresher.mu.Lock()
		delete(refresher.inflight, key)
		refresher.mu.Unlock()
	}()

	snapshot, err := refresher.store.GetCredentialSnapshot(ctx, accountRef)
	if err != nil {
		if errors.Is(err, accountapp.ErrAccountNotFound) || errors.Is(err, accountapp.ErrCredentialNotFound) {
			return Result{Skipped: true, Reason: "credential_record_missing"}, nil
		}
		return Result{}, err
	}
	if snapshot.ProviderID() != "zcode" {
		return Result{Skipped: true, Reason: "credential_record_missing"}, nil
	}
	native, ok := snapshot.Credential().(*accountcore.NativeCredential)
	if !ok {
		return Result{Skipped: true, Reason: "invalid_credential"}, nil
	}
	accessToken, userInfo, reason := parseBigModelCredential(native.Payload())
	if reason != "" {
		return Result{Skipped: true, Reason: reason}, nil
	}
	if fetchedAt := zcodeProfileFetchedAt(userInfo); fetchedAt > 0 && nowMS-fetchedAt < refresher.ttl.Milliseconds() {
		return Result{Skipped: true, Reason: "fresh"}, nil
	}
	if accessToken == "" {
		return Result{Skipped: true, Reason: "missing_access_token"}, nil
	}

	customer, failure := fetchBigModelCustomerInfo(
		ctx,
		refresher.client,
		refresher.baseURL,
		accessToken,
		refresher.userAgent,
		refresher.timeout,
	)
	if failure != "" {
		refresher.mu.Lock()
		refresher.failures[key] = nowMS
		refresher.mu.Unlock()
		return Result{Skipped: true, Failed: true, Reason: failure}, nil
	}
	refresher.mu.Lock()
	delete(refresher.failures, key)
	refresher.mu.Unlock()

	merged := mergeZcodeCustomerInfo(userInfo, customer, nowMS)
	updated, err := refresher.store.CompareAndSwapZcodeUserInfo(ctx, accountRef, snapshot.UpdatedAt(), merged)
	if err != nil {
		if errors.Is(err, accountapp.ErrCredentialConflict) {
			return Result{Skipped: true, Reason: "concurrent_update"}, nil
		}
		return Result{Skipped: true, Reason: "write_failed"}, err
	}
	if !updated {
		return Result{Skipped: true, Reason: "concurrent_update"}, nil
	}
	return Result{Updated: true, Reason: "profile_merged"}, nil
}

// parseBigModelCredential 从已解密的 native payload 提取 bigmodel 的 access_token 与 user_info。
func parseBigModelCredential(payload []byte) (string, map[string]any, string) {
	if len(payload) == 0 {
		return "", nil, "invalid_credential"
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(payload, &root); err != nil {
		return "", nil, "invalid_credential"
	}
	var credentials map[string]json.RawMessage
	if err := json.Unmarshal(root["credentials"], &credentials); err != nil || credentials == nil {
		return "", nil, "invalid_credential"
	}
	region := ""
	if raw, exists := credentials["oauth:active_provider"]; exists {
		_ = json.Unmarshal(raw, &region)
	}
	if !strings.EqualFold(strings.TrimSpace(region), "bigmodel") {
		return "", nil, "not_bigmodel"
	}
	accessToken := ""
	if raw, exists := credentials[accessTokenKey]; exists {
		_ = json.Unmarshal(raw, &accessToken)
	}
	userInfo := map[string]any{}
	if raw, exists := credentials[userInfoKey]; exists && len(raw) > 0 {
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err == nil {
			decoder := json.NewDecoder(strings.NewReader(encoded))
			decoder.UseNumber()
			if err := decoder.Decode(&userInfo); err != nil || userInfo == nil {
				return "", nil, "invalid_user_info"
			}
		} else {
			decoder := json.NewDecoder(strings.NewReader(string(raw)))
			decoder.UseNumber()
			if err := decoder.Decode(&userInfo); err != nil || userInfo == nil {
				return "", nil, "invalid_user_info"
			}
		}
	}
	return strings.TrimSpace(accessToken), userInfo, ""
}

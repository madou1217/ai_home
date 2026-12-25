// Package launchselection 为"不带账号编号的裸启动"挑选账号。
//
// 借用 relay 的调度口径：健康优先、余量优先、最少最近使用（fair round robin）。
// 与 relay 的区别是执行体：relay 在服务进程内存里轮转，这里由 CLI 进程挑号，
// 所以"最近使用"要落到共享文件并加锁，否则并发启动会同时命中同一个账号。
package launchselection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/providers"
)

// recentWindowMillis 是"刚被选过就让开"的时间窗。
const recentWindowMillis = int64(90 * 1000)

// ErrNoHealthyAccount 表示所有候选概率都为 0（认证失效、额度耗尽、
// 指定模型 429 或不可调度）；调用方必须失败关闭。
var ErrNoHealthyAccount = errors.New("launchselection: no healthy account")

// Candidate 是管理面返回的账号候选。
type Candidate struct {
	Provider     string   `json:"provider"`
	AccountRef   string   `json:"accountRef"`
	DisplayID    string   `json:"displayId"`
	DisplayName  string   `json:"displayName"`
	Email        string   `json:"email"`
	Enabled      bool     `json:"enabled"`
	Configured   bool     `json:"configured"`
	Status       string   `json:"status"`
	RemainingPct *float64 `json:"remainingPct"`
	// SchedulableStatus / QuotaStatus 是账号页同源的可调度事实。
	// 管理面里 Status 只有 up/down（启停），不能当健康度：把 up 当成病态会让
	// 「健康优先」永远失效，只能退化成余量/最近使用排序。
	SchedulableStatus string `json:"schedulableStatus"`
	QuotaStatus       string `json:"quotaStatus"`
	RuntimeStatus     string `json:"runtimeStatus"`
	RuntimeReason     string `json:"runtimeReason"`
	RuntimeUntil      int64  `json:"runtimeUntil"`
	// RuntimeModels 是账号页同源的模型级阻塞/冷却；账号级 429 之外，
	// CodeBuddy 的 429 往往只落在具体模型上，不能只看账号级 schedulable。
	RuntimeModels []RuntimeModel `json:"runtimeModels"`
}

// RuntimeModel 是账号在某一个模型上的冷却/阻塞事实。
type RuntimeModel struct {
	Model         string            `json:"model"`
	CooldownKind  string            `json:"cooldownKind"`
	CooldownUntil int64             `json:"cooldownUntil"`
	Blocks        []json.RawMessage `json:"blocks"`
}

// Eligibility 判定一个候选账号能否真正启动该 Provider 的 CLI。
//
// 健康事实（启停、额度、429）来自服务端路由数据，看不到凭据形状；而某个账号的
// 凭据可能是启动策略明确拒绝的类型（例如历史残留的 native_auth_json 里只嵌了
// 别的上游条目）。这类判定只有启动策略本身能做，选号通过本回调消费它：
// 返回 false 的候选概率为 0，预演（Rank）与实际选择（Pick）看到同一结果。
// 为 nil 时全部候选视为可启动（保持旧行为）。
type Eligibility func(Candidate) bool

// Options 描述一次选号请求。
type Options struct {
	AIHomeDir     string
	BaseURL       string
	ManagementKey string
	Provider      string
	// Providers optionally overrides the account pool; empty keeps Provider only.
	// Bare launch passes the shared CLI family pool; resume stays provider-scoped.
	Providers []string
	// Model 是本次要启动的模型；为空时保守地把任何模型级冷却都视为不健康。
	Model      string
	HTTPClient *http.Client
	Now        func() time.Time
	// Eligibility 过滤"健康但无法启动"的账号；nil 表示不额外过滤。
	Eligibility Eligibility
}

// ProviderPool 返回共享会话的 CLI 家族账号池：CodeBuddy 国际站与国内站可
// 互相续接同一会话，路由/预演必须看到两个站点的账号，只按单站点会误判
// “没有健康账号”。纯桌面端与其它 Provider 保持单池。
func ProviderPool(provider string) []string {
	requested := strings.ToLower(strings.TrimSpace(provider))
	if requested == "" {
		return nil
	}
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil || catalog == nil {
		return []string{requested}
	}
	definition, found := catalog.Get(requested)
	if !found || definition.CLI == nil || !definition.Clients.CLI || strings.ToLower(strings.TrimSpace(definition.Family)) != "codebuddy" {
		return []string{requested}
	}
	pool := []string{requested}
	for _, member := range catalog.List() {
		memberID := strings.ToLower(strings.TrimSpace(member.ID))
		if memberID == "" || memberID == requested || strings.ToLower(strings.TrimSpace(member.Family)) != "codebuddy" {
			continue
		}
		if member.CLI == nil || !member.Clients.CLI {
			continue
		}
		pool = append(pool, memberID)
	}
	return pool
}

func candidateProviders(options Options) []string {
	if len(options.Providers) > 0 {
		pool := make([]string, 0, len(options.Providers))
		seen := make(map[string]bool, len(options.Providers))
		for _, provider := range options.Providers {
			normalized := strings.ToLower(strings.TrimSpace(provider))
			if normalized == "" || seen[normalized] {
				continue
			}
			seen[normalized] = true
			pool = append(pool, normalized)
		}
		if len(pool) > 0 {
			return pool
		}
	}
	if normalized := strings.ToLower(strings.TrimSpace(options.Provider)); normalized != "" {
		return []string{normalized}
	}
	return nil
}

// Pick 返回当前最该用的账号；所有候选概率都为 0 时返回 ErrNoHealthyAccount。
//
// 打分口径与 Rank 完全相同（账号级 429 降级、指定模型的模型级 429 概率 0），
// 因此预演（Rank）给出的第一名就是实际会被选中的账号。
func Pick(ctx context.Context, options Options) (Candidate, bool, error) {
	candidates, err := fetchCandidates(ctx, options)
	if err != nil {
		return Candidate{}, false, err
	}
	if !hasUsableCandidate(candidates) {
		return Candidate{}, false, nil
	}
	nowFunc := time.Now
	if options.Now != nil {
		nowFunc = options.Now
	}
	usage, lock, lockErr := lockUsage(options.AIHomeDir)
	if lockErr == nil && lock != nil {
		defer releaseUsage(lock)
	}
	current := nowFunc()
	ranked := rankCandidates(
		candidates,
		activeCandidates(options, candidates),
		usage,
		options.Model,
		current.UnixMilli(),
		options.Eligibility,
	)
	if len(ranked) == 0 || ranked[0].Weight <= 0 {
		return Candidate{}, false, ErrNoHealthyAccount
	}
	chosen := ranked[0].Candidate
	if lockErr == nil && usage != nil {
		usage.record(chosen.AccountRef, current)
		_ = saveUsage(options.AIHomeDir, usage)
	}
	return chosen, true, nil
}

func fetchCandidates(ctx context.Context, options Options) ([]Candidate, error) {
	baseURL := strings.TrimSpace(options.BaseURL)
	key := strings.TrimSpace(options.ManagementKey)
	pool := candidateProviders(options)
	if baseURL == "" || key == "" || len(pool) == 0 {
		return nil, fmt.Errorf("launchselection: 缺少 server 地址、管理密钥或 provider")
	}
	client := options.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 4 * time.Second}
	}
	candidates := make([]Candidate, 0)
	for _, provider := range pool {
		afterRef := ""
		for page := 0; page < 20; page++ {
			query := url.Values{}
			query.Set("provider", provider)
			query.Set("limit", "200")
			if afterRef != "" {
				query.Set("after_ref", afterRef)
			}
			endpoint := strings.TrimSuffix(baseURL, "/") + "/v1/management/webui/accounts?" + query.Encode()
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return nil, err
			}
			request.Header.Set("Authorization", "Bearer "+key)
			response, err := client.Do(request)
			if err != nil {
				return nil, err
			}
			var payload struct {
				Accounts []Candidate `json:"accounts"`
				Page     struct {
					HasMore      bool   `json:"has_more"`
					NextAfterRef string `json:"next_after_ref"`
				} `json:"page"`
			}
			var decodeErr error
			if response.StatusCode == http.StatusOK {
				decodeErr = json.NewDecoder(response.Body).Decode(&payload)
			}
			statusCode := response.StatusCode
			_ = response.Body.Close()
			if statusCode != http.StatusOK {
				return nil, fmt.Errorf("launchselection: accounts http %d", statusCode)
			}
			if decodeErr != nil {
				return nil, decodeErr
			}
			for index := range payload.Accounts {
				if strings.TrimSpace(payload.Accounts[index].Provider) == "" {
					payload.Accounts[index].Provider = provider
				}
			}
			candidates = append(candidates, payload.Accounts...)
			if !payload.Page.HasMore || payload.Page.NextAfterRef == "" || payload.Page.NextAfterRef == afterRef {
				break
			}
			afterRef = payload.Page.NextAfterRef
		}
	}
	return candidates, nil
}

// usageState 记录每个账号最近一次被裸启动选中的时间。
type usageState struct {
	LastUsed map[string]int64 `json:"lastUsed"`
}

func (state *usageState) lastUsed(ref string) int64 {
	if state == nil || state.LastUsed == nil {
		return 0
	}
	return state.LastUsed[ref]
}

func (state *usageState) record(ref string, at time.Time) {
	if state.LastUsed == nil {
		state.LastUsed = map[string]int64{}
	}
	state.LastUsed[ref] = at.UnixMilli()
	// 只保留最近 200 条，避免文件无限增长。
	if len(state.LastUsed) > 200 {
		oldest, oldestRef := int64(0), ""
		for key, value := range state.LastUsed {
			if oldest == 0 || value < oldest {
				oldest, oldestRef = value, key
			}
		}
		delete(state.LastUsed, oldestRef)
	}
}

func usagePath(aiHomeDir string) string {
	return filepath.Join(aiHomeDir, "run", "launch-selection.json")
}

func parseUsage(raw []byte) *usageState {
	state := &usageState{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, state)
	}
	return state
}

func saveUsage(aiHomeDir string, state *usageState) error {
	path := usagePath(aiHomeDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	temp := path + ".tmp" + strconv.Itoa(os.Getpid())
	if err = os.WriteFile(temp, payload, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

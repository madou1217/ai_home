package accounts

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	usagecore "github.com/madou1217/ai_home/core/accountusage"
)

const (
	// DefaultOverviewLimit 是账号管理列表的默认分页大小。
	DefaultOverviewLimit = 50
	// MaxOverviewLimit 防止管理列表一次读取过多账号。
	MaxOverviewLimit = 256
)

// ErrInvalidOverview 表示账号管理查询或持久化投影无效。
var ErrInvalidOverview = errors.New("账号管理投影无效")

// OverviewQuery 是使用 AccountRef 稳定游标的账号管理列表查询。
type OverviewQuery struct {
	afterRef    accountcore.AccountRef
	limit       int
	providerIDs []string
}

// NewOverviewQuery 校验游标和分页大小并创建账号管理查询。
func NewOverviewQuery(
	afterRef accountcore.AccountRef,
	limit int,
) (OverviewQuery, error) {
	if limit == 0 {
		limit = DefaultOverviewLimit
	}
	query := OverviewQuery{afterRef: afterRef, limit: limit}
	if !query.IsValid() {
		return OverviewQuery{}, ErrInvalidOverview
	}
	return query, nil
}

// NewProviderOverviewQuery 创建只返回指定 Provider 账号的账号管理查询。
//
// 调用方按自身 Provider 池读取候选时使用它，避免无关 Provider 的新增账号行
// 影响当前池的读取；providerIDs 必须是非空、规范的小写标识。
func NewProviderOverviewQuery(
	afterRef accountcore.AccountRef,
	limit int,
	providerIDs []string,
) (OverviewQuery, error) {
	query, err := NewOverviewQuery(afterRef, limit)
	if err != nil {
		return OverviewQuery{}, err
	}
	normalized := make([]string, 0, len(providerIDs))
	seen := make(map[string]bool, len(providerIDs))
	for _, providerID := range providerIDs {
		if !isCanonicalOverviewProviderID(providerID) {
			return OverviewQuery{}, ErrInvalidOverview
		}
		if seen[providerID] {
			continue
		}
		seen[providerID] = true
		normalized = append(normalized, providerID)
	}
	if len(normalized) == 0 {
		return OverviewQuery{}, ErrInvalidOverview
	}
	query.providerIDs = normalized
	// 不强制排序：顺序只影响 SQL 参数顺序，由调用方保持稳定即可。
	if !query.IsValid() {
		return OverviewQuery{}, ErrInvalidOverview
	}
	return query, nil
}

func isCanonicalOverviewProviderID(value string) bool {
	if value == "" || value != strings.TrimSpace(value) || len(value) > 64 {
		return false
	}
	lastIndex := len(value) - 1
	for index, character := range value {
		if character >= 'a' && character <= 'z' {
			continue
		}
		if character >= '0' && character <= '9' {
			continue
		}
		if index > 0 && index < lastIndex && (character == '-' || character == '_') {
			continue
		}
		return false
	}
	return true
}

// IsValid 判断查询是否只能产生有界的稳定游标分页。
func (query OverviewQuery) IsValid() bool {
	if !(query.afterRef == "" || query.afterRef.IsValid()) ||
		query.limit < 1 ||
		query.limit > MaxOverviewLimit {
		return false
	}
	seen := make(map[string]bool, len(query.providerIDs))
	for _, providerID := range query.providerIDs {
		if !isCanonicalOverviewProviderID(providerID) || seen[providerID] {
			return false
		}
		seen[providerID] = true
	}
	return true
}

// ProviderIDs 返回仅限读取的 Provider 过滤集合；空表示不按 Provider 过滤。
func (query OverviewQuery) ProviderIDs() []string {
	if len(query.providerIDs) == 0 {
		return nil
	}
	return append([]string(nil), query.providerIDs...)
}

// AfterRef 返回不包含在下一页中的 AccountRef 游标。
func (query OverviewQuery) AfterRef() accountcore.AccountRef {
	return query.afterRef
}

// Limit 返回本次账号管理查询的最大行数。
func (query OverviewQuery) Limit() int {
	return query.limit
}

// AccountOverviewInput 是从持久化公开事实构造账号管理投影所需的字段。
type AccountOverviewInput struct {
	Account       accountcore.Account
	HasCredential bool
	AuthKind      string
	AuthMode      string
	HasProfile    bool
	DisplayName   string
	Email         string
	// HasIdentity 表示已从当前凭据重新解析出身份事实；它与 Provider 的公开资料
	// （HasProfile）相互独立：OAuth 账号可能没有资料，但凭据里带 email/nickname。
	HasIdentity         bool
	IdentityDisplayName string
	IdentityEmail       string
	SubscriptionKind    string
	SubscriptionRaw     string
	ProfileUpdatedAt    time.Time
	// WorkspaceID 是 Codex 领域工作区（个人账号为 personal），其余 Provider 为空。
	WorkspaceID      string
	ModelSummary     AccountModelSummary
	HasUsageSnapshot bool
	UsageSnapshot    usagecore.Snapshot
	// IsDefault 表示该账号是所属 Provider 的默认启动账号（account_defaults 里有行）。
	IsDefault bool
	// QuotaState 是 Go 物化的账号额度状态（account_usage_snapshots 的标量列），
	// 供账号行直接消费，不必再让调用方直读 Go 的库。
	QuotaState AccountQuotaState
}

// AccountOverview 是账号列表使用的无敏感数据只读投影。
type AccountOverview struct {
	account          accountcore.Account
	hasCredential    bool
	authKind         string
	authMode         string
	hasProfile       bool
	hasIdentity      bool
	displayName      string
	email            string
	subscriptionKind string
	subscriptionRaw  string
	profileUpdatedAt time.Time
	workspaceID      string
	modelSummary     AccountModelSummary
	hasUsageSnapshot bool
	usageSnapshot    usagecore.Snapshot
	isDefault        bool
	quotaState       AccountQuotaState
}

// NewAccountOverview 校验基础账号和可选凭据、资料标量。
func NewAccountOverview(input AccountOverviewInput) (AccountOverview, error) {
	if !input.Account.IsValid() ||
		!validCredentialOverview(input) ||
		!validProfileOverview(input) ||
		!validIdentityOverview(input) ||
		!input.ModelSummary.IsValid() ||
		!validUsageOverview(input) {
		return AccountOverview{}, ErrInvalidOverview
	}
	displayName, email := input.DisplayName, input.Email
	if input.HasIdentity {
		displayName, email = input.IdentityDisplayName, input.IdentityEmail
	}
	return AccountOverview{
		account:          input.Account,
		hasCredential:    input.HasCredential,
		authKind:         input.AuthKind,
		authMode:         input.AuthMode,
		hasProfile:       input.HasProfile,
		hasIdentity:      input.HasIdentity,
		displayName:      displayName,
		email:            email,
		subscriptionKind: input.SubscriptionKind,
		subscriptionRaw:  input.SubscriptionRaw,
		profileUpdatedAt: input.ProfileUpdatedAt,
		workspaceID:      input.WorkspaceID,
		modelSummary:     input.ModelSummary,
		hasUsageSnapshot: input.HasUsageSnapshot,
		usageSnapshot:    input.UsageSnapshot,
		isDefault:        input.IsDefault,
		quotaState:       input.QuotaState,
	}, nil
}

// Account 返回完整基础账号快照。
func (overview AccountOverview) Account() accountcore.Account {
	return overview.account
}

// HasCredential 返回账号是否已有可用凭据记录。
func (overview AccountOverview) HasCredential() bool {
	return overview.hasCredential
}

// AuthKind 返回不含敏感内容的认证类型。
func (overview AccountOverview) AuthKind() string {
	return overview.authKind
}

// AuthMode 返回 Provider 认证子模式。
func (overview AccountOverview) AuthMode() string {
	return overview.authMode
}

// HasIdentity 返回账号是否已从当前凭据重新解析出身份事实。
func (overview AccountOverview) HasIdentity() bool {
	return overview.hasIdentity
}

// HasProfile 返回账号是否已有公开资料。
func (overview AccountOverview) HasProfile() bool {
	return overview.hasProfile
}

// DisplayName 返回公开展示名称。
func (overview AccountOverview) DisplayName() string {
	return overview.displayName
}

// Email 返回公开邮箱。
func (overview AccountOverview) Email() string {
	return overview.email
}

// WorkspaceID 返回 Codex 领域工作区；个人账号为 personal，其余 Provider 为空。
func (overview AccountOverview) WorkspaceID() string {
	return overview.workspaceID
}

// SubscriptionKind 返回稳定订阅分类。
func (overview AccountOverview) SubscriptionKind() string {
	return overview.subscriptionKind
}

// SubscriptionRaw 返回 Provider 原始订阅值。
func (overview AccountOverview) SubscriptionRaw() string {
	return overview.subscriptionRaw
}

// ProfileUpdatedAt 返回公开资料采集时间；没有资料时为零值。
func (overview AccountOverview) ProfileUpdatedAt() time.Time {
	return overview.profileUpdatedAt
}

// IsDefault 表示该账号是所属 Provider 的默认启动账号。
func (overview AccountOverview) IsDefault() bool {
	return overview.isDefault
}

// QuotaState 返回 Go 物化的额度状态；账号还没有任何额度快照时 found 为 false。
func (overview AccountOverview) QuotaState() (state AccountQuotaState, found bool) {
	return overview.quotaState, overview.quotaState.found
}

// AccountQuotaStateInput 是额度物化状态的公开标量。
type AccountQuotaStateInput struct {
	Found               bool
	Status              string
	Reason              string
	RemainingBPS        int
	HasNumericRemaining bool
	CapturedAt          time.Time
}

// AccountQuotaState 是账号行消费的额度状态（available/exhausted/pending/not_applicable）。
type AccountQuotaState struct {
	found               bool
	status              string
	reason              string
	remainingBPS        int
	hasNumericRemaining bool
	capturedAt          time.Time
}

// NewAccountQuotaState 校验物化额度状态：没有快照时只能是零值，
// 有快照时状态与采集时间必须成立，剩余额度按 basis points 落在 [0,10000]。
func NewAccountQuotaState(input AccountQuotaStateInput) (AccountQuotaState, error) {
	if !input.Found {
		if input.Status != "" || input.Reason != "" || input.RemainingBPS != 0 ||
			input.HasNumericRemaining || !input.CapturedAt.IsZero() {
			return AccountQuotaState{}, ErrInvalidOverview
		}
		return AccountQuotaState{}, nil
	}
	status := strings.ToLower(strings.TrimSpace(input.Status))
	if status == "" || input.CapturedAt.IsZero() {
		return AccountQuotaState{}, ErrInvalidOverview
	}
	if input.RemainingBPS < 0 || input.RemainingBPS > 10000 {
		return AccountQuotaState{}, ErrInvalidOverview
	}
	return AccountQuotaState{
		found:               true,
		status:              status,
		reason:              strings.TrimSpace(input.Reason),
		remainingBPS:        input.RemainingBPS,
		hasNumericRemaining: input.HasNumericRemaining,
		capturedAt:          input.CapturedAt.UTC(),
	}, nil
}

// IsFound 表示账号已有物化额度状态。
func (state AccountQuotaState) IsFound() bool { return state.found }

// Status 返回额度状态枚举。
func (state AccountQuotaState) Status() string { return state.status }

// Reason 返回额度状态的解释（如 provider_returned_no_numeric_usage）。
func (state AccountQuotaState) Reason() string { return state.reason }

// RemainingBPS 返回剩余额度百分比 × 100。
func (state AccountQuotaState) RemainingBPS() int { return state.remainingBPS }

// HasNumericRemaining 表示 remainingBPS 是可用的数值而不是缺省 0。
func (state AccountQuotaState) HasNumericRemaining() bool { return state.hasNumericRemaining }

// CapturedAt 返回额度状态的计算时间。
func (state AccountQuotaState) CapturedAt() time.Time { return state.capturedAt }

// ModelSummary 返回账号当前持久化模型关系的有界汇总。
func (overview AccountOverview) ModelSummary() AccountModelSummary {
	return overview.modelSummary
}

// UsageSnapshot 返回最近一次成功持久化的额度快照；不存在时 found 为 false。
func (overview AccountOverview) UsageSnapshot() (snapshot usagecore.Snapshot, found bool) {
	return overview.usageSnapshot, overview.hasUsageSnapshot
}

// AccountModelSummaryInput 是账号列表恢复模型快照证据所需的公开标量。
type AccountModelSummaryInput struct {
	Known          bool
	StoredCount    int
	EffectiveCount int
	UpdatedAt      time.Time
}

// AccountModelSummary 区分从未物化模型与已物化但当前没有有效模型。
type AccountModelSummary struct {
	known          bool
	storedCount    int
	effectiveCount int
	updatedAt      time.Time
}

// NewAccountModelSummary 校验持久化模型汇总，不接受伪造的 known-empty 状态。
func NewAccountModelSummary(input AccountModelSummaryInput) (AccountModelSummary, error) {
	if !input.Known {
		if input.StoredCount != 0 || input.EffectiveCount != 0 || !input.UpdatedAt.IsZero() {
			return AccountModelSummary{}, ErrInvalidOverview
		}
		return AccountModelSummary{}, nil
	}
	updatedAt, err := normalizeModelTime(input.UpdatedAt)
	if err != nil ||
		input.StoredCount < 1 ||
		input.EffectiveCount < 0 ||
		input.EffectiveCount > input.StoredCount {
		return AccountModelSummary{}, ErrInvalidOverview
	}
	return AccountModelSummary{
		known:          true,
		storedCount:    input.StoredCount,
		effectiveCount: input.EffectiveCount,
		updatedAt:      updatedAt,
	}, nil
}

// IsKnown 表示数据库中存在模型关系证据，而不是把缺失快照伪装成空目录。
func (summary AccountModelSummary) IsKnown() bool {
	return summary.known
}

// StoredCount 返回自动发现和人工策略关系总数。
func (summary AccountModelSummary) StoredCount() int {
	return summary.storedCount
}

// EffectiveCount 返回当前进入账号模型正排的关系数。
func (summary AccountModelSummary) EffectiveCount() int {
	return summary.effectiveCount
}

// UpdatedAt 返回模型关系最近一次发现或人工维护时间。
func (summary AccountModelSummary) UpdatedAt() time.Time {
	return summary.updatedAt
}

// IsValid 复核跨层传递后的模型汇总不变量。
func (summary AccountModelSummary) IsValid() bool {
	restored, err := NewAccountModelSummary(AccountModelSummaryInput{
		Known:          summary.known,
		StoredCount:    summary.storedCount,
		EffectiveCount: summary.effectiveCount,
		UpdatedAt:      summary.updatedAt,
	})
	return err == nil && restored == summary
}

// AccountOverviewStore 是账号管理列表的独立查询端口。
type AccountOverviewStore interface {
	ListAccountOverviews(
		ctx context.Context,
		query OverviewQuery,
	) ([]AccountOverview, error)
	GetAccountOverview(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (AccountOverview, error)
	GetAccountOverviewByCLIAccountID(
		ctx context.Context,
		providerID string,
		cliAccountID accountcore.CLIAccountID,
	) (AccountOverview, error)
}

// validCredentialOverview 校验凭据存在标记和公开认证类型的一致性。
func validCredentialOverview(input AccountOverviewInput) bool {
	if !input.HasCredential {
		return input.AuthKind == "" && input.AuthMode == ""
	}
	return validMetadataToken(input.AuthKind, 32) &&
		(input.AuthMode == "" || validMetadataToken(input.AuthMode, 32))
}

// validProfileOverview 校验资料存在标记和公开标量的一致性。
func validProfileOverview(input AccountOverviewInput) bool {
	if !input.HasProfile {
		return input.DisplayName == "" &&
			input.Email == "" &&
			input.SubscriptionKind == "" &&
			input.SubscriptionRaw == "" &&
			input.WorkspaceID == "" &&
			input.ProfileUpdatedAt.IsZero()
	}
	normalizedTime, err := normalizePersistedTime(input.ProfileUpdatedAt)
	return err == nil &&
		normalizedTime.Equal(input.ProfileUpdatedAt) &&
		validPublicText(input.DisplayName, 256) &&
		validPublicText(input.Email, 320) &&
		validMetadataToken(input.SubscriptionKind, 64) &&
		validPublicText(input.SubscriptionRaw, 128) &&
		validPublicText(input.WorkspaceID, 256)
}

// validUsageOverview 校验额度快照确实属于同一账号和 Provider。
// validIdentityOverview 校验凭据重解析出的身份事实。
func validIdentityOverview(input AccountOverviewInput) bool {
	if !input.HasIdentity {
		return input.IdentityDisplayName == "" && input.IdentityEmail == ""
	}
	return validPublicText(input.IdentityDisplayName, 256) &&
		input.IdentityDisplayName != "" &&
		(input.IdentityEmail == "" || validPublicText(input.IdentityEmail, 320))
}

func validUsageOverview(input AccountOverviewInput) bool {
	if !input.HasUsageSnapshot {
		return input.UsageSnapshot.AccountRef() == "" &&
			input.UsageSnapshot.ProviderID() == "" &&
			input.UsageSnapshot.Source() == "" &&
			input.UsageSnapshot.CapturedAt().IsZero() &&
			len(input.UsageSnapshot.Entries()) == 0
	}
	return input.UsageSnapshot.IsValid() &&
		input.UsageSnapshot.AccountRef() == input.Account.Ref() &&
		input.UsageSnapshot.ProviderID() == input.Account.ProviderID()
}

// validMetadataToken 校验数据库中的小写枚举标量。
func validMetadataToken(value string, maxLength int) bool {
	if value == "" || len(value) > maxLength {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' ||
			character >= '0' && character <= '9' ||
			character == '_' {
			continue
		}
		return false
	}
	return true
}

// validPublicText 校验非敏感展示文本不会制造控制字符或异常内存占用。
func validPublicText(value string, maxLength int) bool {
	return len(value) <= maxLength &&
		utf8.ValidString(value) &&
		value == strings.TrimSpace(value) &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}

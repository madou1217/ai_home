package webuiaccountsapi

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// Row 是账号页的一行。
//
// 键名与 Node 的 /v0/webui/accounts 行逐一对应（camelCase）；只有 enabled / modelCount
// 两个键是 Go 附加的静态事实（Node 行没有），其余键名一字不改。键的存在规则也照抄：
// Node 用 "... || undefined" 省略的条件字段在这里用 omitempty，其余一律出现（空值即占位），
// 这样 Node 侧展开覆盖（{...nodeRow, ...goRow}）后不会凭空多键或少键。
type Row struct {
	Provider   string `json:"provider"`
	AccountRef string `json:"accountRef"`
	DisplayID  string `json:"displayId,omitempty"`
	// Enabled 是账号启停的原始事实；Status 是与 Node 同词的 up/down 派生值。
	// Vertex 占位账号在 Go 侧 enabled=false，但展示保持 up（见 newRow）。
	Enabled     bool   `json:"enabled"`
	Status      string `json:"status"`
	DisplayName string `json:"displayName"`
	Configured  bool   `json:"configured"`
	APIKeyMode  bool   `json:"apiKeyMode"`
	IsDefault   bool   `json:"isDefault"`
	IsMobile    bool   `json:"isMobile"`

	// RemainingPct 取自 account_usage_snapshots 的物化剩余额度（bps / 100）。
	RemainingPct *float64 `json:"remainingPct"`
	// UsageSnapshot 是额度快照文档**归一后**的对象（形状见 snapshot.go）：与 Node 行的
	// normalizeAccountUsageSnapshot 同一契约（entryShape / 条目 label / windowMinutes /
	// category / 顶层派生字段）。没有快照或文档不可解析时为 null。
	UsageSnapshot any `json:"usageSnapshot"`

	// UpstreamErrorRules / UpstreamErrorGroupIds 是 Node 的调度规则（app-state），本切片留空。
	UpstreamErrorRules    []any `json:"upstreamErrorRules"`
	UpstreamErrorGroupIDs []any `json:"upstreamErrorGroupIds"`

	UpdatedAt int64  `json:"updatedAt"`
	PlanType  string `json:"planType"`
	PlanName  string `json:"planName,omitempty"`
	Region    string `json:"region,omitempty"`
	// ZcodeRegion 是 zcode 的服务区域（zai / bigmodel），与上面的 region（kimi 网络区域）不是一回事。
	ZcodeRegion  string        `json:"zcodeRegion,omitempty"`
	Email        string        `json:"email"`
	DisplayNames []DisplayName `json:"displayNames"`
	LoginType    string        `json:"loginType,omitempty"`

	TokenUsage any `json:"tokenUsage"`
	// TokenUsageSource 是 Node 的诊断字段（go / node），本切片留空。
	TokenUsageSource string `json:"tokenUsageSource"`

	AuthMode         string `json:"authMode"`
	AuthPending      bool   `json:"authPending"`
	AuthPendingStale bool   `json:"authPendingStale"`
	AuthPendingAgeMs int64  `json:"authPendingAgeMs"`
	BaseURL          string `json:"baseUrl"`
	// ModelIDs / Protocol 是静态 API Key 账号的客户端 personal provider 配置
	// （ZCode 的 personalModelIds 与 api.type）；OAuth 账号为空。
	ModelIDs []string `json:"modelIds,omitempty"`
	Protocol string   `json:"protocol,omitempty"`

	// Vendor 是账号绑定的双协议厂商能力（见 vendor_capability.go）；未知厂商为 null。
	Vendor                    *VendorCapability `json:"vendor"`
	CustomUpstream            bool              `json:"customUpstream"`
	WindowActivationSupported bool              `json:"windowActivationSupported"`
	AliasPoolParticipates     bool              `json:"aliasPoolParticipates"`
	ActivityActions           []any             `json:"activityActions"`
	GatewayTargetSupported    bool              `json:"gatewayTargetSupported"`

	// SharedAccountKey 是国内站同一真实账号（codebuddycn / workbuddycn 共用
	// 腾讯 Copilot realm）的跨客户端身份。实时视图据此把多个 Provider 绑定
	// 折成一张卡片；管理列表保持逐账号行，供实际启动使用。
	SharedAccountKey string `json:"sharedAccountKey,omitempty"`
	// ClientBindings 是折叠到本行的其他客户端绑定（仅实时视图填充）。
	ClientBindings []ClientBinding `json:"clientBindings,omitempty"`

	QuotaStatus string `json:"quotaStatus"`
	QuotaReason string `json:"quotaReason,omitempty"`

	SchedulableStatus string `json:"schedulableStatus"`
	SchedulableReason string `json:"schedulableReason"`

	LastUsedAt    *int64 `json:"lastUsedAt,omitempty"`
	RuntimeStatus string `json:"runtimeStatus,omitempty"`
	RuntimeUntil  int64  `json:"runtimeUntil,omitempty"`
	RuntimeReason string `json:"runtimeReason,omitempty"`
	// RuntimeModels 是模型级阻塞/cooldown（只影响单个模型），由 live 运行态填充。
	RuntimeModels []any `json:"runtimeModels,omitempty"`

	// ModelCount 是 Go 的有效模型数（account_models 里 inherit+可用或 force_enable 的行）。
	// Node 行没有这个键：它是本读模型给下一轮的附加事实，对拍时归为 extra。
	ModelCount int `json:"modelCount"`
}

// ClientBinding 是折叠到同一张卡片里的另一个客户端绑定。
//
// 它是真实账号（同一 uid）在另一个 Provider 下的投影入口，不含任何凭据。
type ClientBinding struct {
	Provider    string `json:"provider"`
	AccountRef  string `json:"accountRef"`
	DisplayID   string `json:"displayId,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
}

// accountFact 是 SQL 读出的原始列，只在本包内流转。
type accountFact struct {
	AccountRef        string
	Provider          string
	CLIAccountID      int64
	Enabled           int64
	UpdatedAtMS       int64
	HasCredential     int64
	CredentialKind    string
	CredentialBaseURL string
	// CredentialModelIDsJSON / CredentialProtocol 是静态凭据 JSON 里的
	// model_ids / protocol；非静态或旧凭据为空串。
	CredentialModelIDsJSON string
	CredentialProtocol     string
	UIDisplayName          string
	UIAuthMode             string
	UIAPIKeyMode           int64
	UIOAuthPending         int64
	// UIStateUpdatedAtMS 是账号 UI 状态的更新时间；用于派生 oauth pending 的 age/stale。
	UIStateUpdatedAtMS int64
	UIBaseURL          string
	// Identity* 是从当前凭据重新解析并持久化的身份事实（account_identities）。
	// 展示名与轮播身份优先使用它，其次才看 UI 覆盖与资料表。
	IdentityDisplayName string
	IdentityEmail       string
	IdentityPhone       string
	IdentityNickname    string
	ProfileName         string
	ProfileEmail        string
	Subscription        string
	SubscriptionRaw     string
	QuotaStatus         string
	QuotaReason         string
	RemainingBPS        int64
	HasRemaining        int64
	CapturedAtMS        int64
	// SnapshotPayload 是 account_usage_snapshots.payload_json 的原文；缺表/无快照时为空串。
	SnapshotPayload string
	IsDefault       int64
	ModelCount      int64
	// ZcodeRegion 是 zcode 凭据声明的服务区域（zai / bigmodel）；其它 Provider 为空。
	ZcodeRegion string
	// SharedAccountKey 是国内站共享账号身份；非国内站家族为空。
	SharedAccountKey string
}

// filledRowFields 是 Go 独占事实派生的字段：调用方可以无条件采用。
//
// 判据是「写这张表的只有 Go」：accounts / account_credentials / account_profiles /
// account_defaults / account_models。写入方唯一，读出来的值就不会与 Node 打架。
var filledRowFields = []string{
	"provider",
	"accountRef",
	"displayId",
	"enabled",
	"status",
	"email",
	"configured",
	"isDefault",
	"modelCount",
	// modelIds / protocol 从 Go 写入的静态凭据 JSON 派生，Node 行没有对应事实。
	"modelIds",
	"protocol",
	// vendor 由共享厂商契约 + Go 独占凭据地址派生，Node 行没有对应事实。
	"vendor",
}

// approxRowFields 是读模型也有值、但口径或采集时机可能变化的字段：调用方优先用 live 值。
//
// 两类来源：
//  1. account_ui_state 是本地 UI 状态（displayName / apiKeyMode / authMode /
//     baseUrl / oauth_pending，以及由 subscription_kind 派生的 planType），
//     不同写入路径的更新时间可能不同；
//  2. 采集类标量（updatedAt / remainingPct / quotaStatus / quotaReason）
//     会随后台采集变化，与快照行存在正常的时机差；usageSnapshot 同理——
//     它是某个采集时刻的文档，live 读模型可能比这一份新。
var approxRowFields = []string{
	"displayName",
	// displayNames 由 Go 从 displayName / email / phone 派生；与 displayName 同源，
	// 随账号 UI 状态镜像变化，因此与它同归 approx。
	"displayNames",
	"apiKeyMode",
	"authMode",
	"baseUrl",
	"authPending",
	"planType",
	"planName",
	"updatedAt",
	"remainingPct",
	"usageSnapshot",
	"quotaStatus",
	"quotaReason",
	// 调度状态：Node 行存在时仍以 Node 派生为准；无台账投影账号（没有 Node 行）
	// 用这里按账号静态事实算出的值，避免整列空串。
	"schedulableStatus",
	"schedulableReason",
	"runtimeModels",
	"runtimeStatus",
	"runtimeReason",
	"runtimeUntil",
}

// unfilledRowFields 返回既不在 filled 也不在 approx 里的字段，即本切片的空占位。
//
// 从结构体反射派生而不是手写：新增字段忘了归类时，这里会自动把它算进 unfilled，
// 同时 TestRowFieldListsCoverEveryJSONKey 会失败，不会出现「字段悄悄没进契约」。
func unfilledRowFields() []string {
	classified := make(map[string]bool, len(filledRowFields)+len(approxRowFields))
	for _, field := range filledRowFields {
		classified[field] = true
	}
	for _, field := range approxRowFields {
		classified[field] = true
	}
	unfilled := make([]string, 0, len(allRowFields()))
	for _, field := range allRowFields() {
		if classified[field] {
			continue
		}
		unfilled = append(unfilled, field)
	}
	return unfilled
}

// allRowFields 按结构体声明顺序返回 Row 的全部 JSON 键。
func allRowFields() []string {
	rowType := reflect.TypeOf(Row{})
	fields := make([]string, 0, rowType.NumField())
	for index := 0; index < rowType.NumField(); index++ {
		name, _, _ := strings.Cut(rowType.Field(index).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fields = append(fields, name)
	}
	return fields
}

// newRow 把一条数据库事实翻译成账号页行。
//
// 翻译规则都贴着 Node 的 buildNodeBaseAccountRecord，避免两端各写一套语义：
//   - planType：API Key → api-key；Codex OAuth 优先取已确认的套餐和原始档位，缺失时保持未知；
//     其它 Provider 取 subscription_kind，没有就 oauth；没凭据是 pending；
//   - updatedAt：已配置且非 API Key 时优先用额度快照的采集时间，否则用账号行更新时间；
//   - remainingPct：只有物化出数值剩余额度时才给值，否则 null（Node 的「未知」语义）；
//   - usageSnapshot：快照文档原样下发，解析不了就是 null，绝不因此中断整页。
func newRow(fact accountFact) Row {
	configured := fact.HasCredential != 0
	apiKeyMode := fact.UIAPIKeyMode != 0
	authMode, baseURL := fact.UIAuthMode, fact.UIBaseURL
	if fact.Provider == "codex" {
		apiKeyMode, authMode, baseURL = codexCredentialPresentation(fact)
		// 身份标签和套餐使用同一份凭据地址，避免旧 UI 镜像再次参与兜底。
		fact.UIBaseURL = baseURL
	} else if credentialBaseURL, ok := credentialBaseURLForDisplay(fact); ok {
		// 非 Codex 账号原先只读 UI 镜像；镜像为空时编辑弹窗回显不到地址。
		// 凭据里的地址才是真值，统一以它为准（官方地址已在上游还原为空串）。
		baseURL = credentialBaseURL
		fact.UIBaseURL = baseURL
	}
	row := Row{
		Provider:              fact.Provider,
		AccountRef:            fact.AccountRef,
		DisplayID:             strconv.FormatInt(fact.CLIAccountID, 10),
		Enabled:               fact.Enabled != 0,
		Status:                resolveAccountStatus(fact.Enabled != 0 || strings.EqualFold(fact.CredentialKind, "vertex_ai")),
		DisplayName:           firstNonEmpty(fact.IdentityDisplayName, fact.UIDisplayName, fact.ProfileName, fact.ProfileEmail),
		Configured:            configured,
		APIKeyMode:            apiKeyMode,
		IsDefault:             fact.IsDefault != 0,
		Email:                 firstNonEmpty(fact.IdentityEmail, fact.ProfileEmail),
		AuthMode:              authMode,
		AuthPending:           fact.UIOAuthPending != 0,
		BaseURL:               baseURL,
		QuotaStatus:           fact.QuotaStatus,
		QuotaReason:           fact.QuotaReason,
		TokenUsageSource:      "go",
		ModelCount:            int(fact.ModelCount),
		UpstreamErrorRules:    []any{},
		UpstreamErrorGroupIDs: []any{},
		ActivityActions:       []any{},
	}
	row.DisplayNames = buildDisplayNames(fact, row.DisplayName, apiKeyMode)
	if row.AuthPending && !row.APIKeyMode {
		now := time.Now().UnixMilli()
		if fact.UIStateUpdatedAtMS > 0 {
			age := now - fact.UIStateUpdatedAtMS
			if age < 0 {
				age = 0
			}
			row.AuthPendingAgeMs = age
			row.AuthPendingStale = age >= 5*60*1000
		} else {
			row.AuthPendingStale = true
		}
	}
	row.UsageSnapshot = parseUsageSnapshot(fact.SnapshotPayload, fact.Provider)
	row.PlanType = resolvePlanType(configured, apiKeyMode, fact.Subscription)
	// 资料表没有套餐时，用额度快照里的 account.planType 兜底：CodeBuddy 家族的
	// 套餐由 Go 额度探针写入，账号页的行来源已经是 Go，不能只认 subscription_kind。
	if row.PlanType == "oauth" {
		if snapshotPlan := snapshotAccountPlanType(row.UsageSnapshot); snapshotPlan != "" {
			if token := normalizePlanToken(snapshotPlan); token != "" {
				row.PlanType = token
				row.PlanName = planDisplayName(token)
			}
		}
	}
	// AGY 登录资料的 unknown 只是占位：仅用当前额度文档里的真实套餐兜底，
	// 不覆盖资料里已有的明确套餐，也不改变其它 Provider 的套餐优先级。
	if fact.Provider == "agy" && configured && !apiKeyMode && row.PlanType == "unknown" {
		if plan, name := agySnapshotPlanPresentation(row.UsageSnapshot); plan != "" {
			row.PlanType, row.PlanName = plan, name
		}
	}
	if fact.Provider == "codex" && configured && !apiKeyMode {
		row.PlanType, row.PlanName = codexPlanPresentation(fact, row.UsageSnapshot)
	}
	row.UpdatedAt = resolveUpdatedAt(configured, apiKeyMode, fact.CapturedAtMS, fact.UpdatedAtMS)
	// API Key 账号没有 Provider 额度：Node 对它们一律不给剩余额度，这里同口径。
	if configured && !apiKeyMode && fact.HasRemaining != 0 {
		remaining := float64(fact.RemainingBPS) / 100
		row.RemainingPct = &remaining
	}
	row.ZcodeRegion = resolveZcodeRegion(fact.Provider, fact.ZcodeRegion)
	row.SharedAccountKey = strings.TrimSpace(fact.SharedAccountKey)
	row.ModelIDs, row.Protocol = credentialClientProfileForDisplay(fact)
	row.Vendor = resolveVendorCapability(baseURL)
	row.SchedulableStatus, row.SchedulableReason = resolveSchedulableStatus(
		configured,
		row.Enabled,
		row.QuotaStatus,
	)
	return row
}

// resolveAccountStatus 复刻 Node 的 status 派生：启停事实的展示词只有 up/down。
// Vertex 占位账号在 Go 侧 enabled=false，但 Node 一直按 up 展示；保持该例外，
// 否则 Gemini 的 Vertex 入口会凭空变成「已停用」。
func resolveAccountStatus(up bool) string {
	if up {
		return "up"
	}
	return "down"
}

// resolveSchedulableStatus 是账号行的静态调度状态兜底。
//
// live 读模型的完整派生（运行态/额度阈值/platform 策略）会覆盖这里的结果；
// 本函数只覆盖能静态确认的事实：未配置、停用、额度耗尽，其余按可调度。
func resolveSchedulableStatus(
	configured bool,
	enabled bool,
	quotaStatus string,
) (string, string) {
	if !configured {
		return "blocked_by_account_status", "account_unconfigured"
	}
	if !enabled {
		return "blocked_by_account_status", "account_disabled"
	}
	if strings.EqualFold(strings.TrimSpace(quotaStatus), "exhausted") {
		return "blocked_by_quota", "usage_exhausted"
	}
	return "schedulable", ""
}

// parseUsageSnapshot 把 payload_json 原文解析成**前端契约形状**的快照对象。
//
// 解析后立刻走 normalizeUsageSnapshot（见 snapshot.go）：Node 行下发的是
// lib/server/account-usage-view.js 归一过的文档，Go 直接透传原始 payload 时前端会
// 缺 entryShape / label / windowMinutes 等字段。只有「非空 + 合法 JSON 对象」才给值：
// 一行坏文档不能把整页打成 500，所以这里吞掉解析错误而不是向上返回。空对象也按
// 「没有快照」处理——调用方用「usageSnapshot 是否为对象」判断 Go 有没有快照，
// 下发 {} 会让它以为有快照却读不到 capturedAt，进而把快照时效判成 0。
// 归一器对未知形状原样返回（不 panic、不编字段），未知 provider 只损失展示细节。
func parseUsageSnapshot(payload string, provider string) any {
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" {
		return nil
	}
	var snapshot map[string]any
	if err := json.Unmarshal([]byte(trimmed), &snapshot); err != nil || len(snapshot) == 0 {
		return nil
	}
	return normalizeUsageSnapshot(snapshot, provider)
}

// resolvePlanType 与 Node 的 planType 取值一致。
func resolvePlanType(configured, apiKeyMode bool, subscription string) string {
	if !configured {
		return "pending"
	}
	if apiKeyMode {
		return "api-key"
	}
	if planType := strings.TrimSpace(subscription); planType != "" {
		return planType
	}
	return "oauth"
}

// snapshotAccountPlanType 从归一后的额度快照里取 account.planType。
//
// CodeBuddy 家族的套餐由 Go 额度探针写入快照（account_profiles.subscription_kind
// 是空的），账号页的行来源已经是 Go 读模型，所以套餐也必须在这里兜底。
func snapshotAccountPlanType(snapshot any) string {
	object, ok := snapshot.(map[string]any)
	if !ok {
		return ""
	}
	account, ok := object["account"].(map[string]any)
	if !ok {
		return ""
	}
	value, _ := account["planType"].(string)
	return strings.TrimSpace(value)
}

// agySnapshotPlanPresentation 只采信已采集、未标记过期的 AGY 额度文档。
// 文档由存储层按 captured_at_ms 单调更新；这里不另造套餐 TTL，避免额度刷新间隔
// 导致已确认套餐反复退回 unknown。空值、oauth/unknown 等占位都不算套餐证据。
func agySnapshotPlanPresentation(snapshot any) (string, string) {
	object, ok := snapshot.(map[string]any)
	if !ok || object["kind"] != "agy_code_assist_quota" {
		return "", ""
	}
	if capturedAt, ok := snapshotNumber(object["capturedAt"]); !ok || capturedAt <= 0 {
		return "", ""
	}
	if provenance, ok := object["provenance"].(map[string]any); ok && provenance["stale"] == true {
		return "", ""
	}
	plan := normalizePlanToken(snapshotAccountPlanType(snapshot))
	switch plan {
	case "free", "pro", "ultra":
	default:
		return "", ""
	}
	account, _ := object["account"].(map[string]any)
	name, _ := account["planName"].(string)
	tier, _ := account["subscriptionTier"].(string)
	return plan, firstNonEmpty(name, tier, planDisplayName(plan))
}

// normalizePlanToken 把 "Pro Plus" 归一成 "pro_plus"，与前端套餐 token 同口径。
func normalizePlanToken(value string) string {
	fields := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(value)), func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '\t' || r == '\n'
	})
	return strings.Join(fields, "_")
}

// planDisplayName 是套餐 token 的展示名；未知 token 留空，由前端用 token 兜底。
func planDisplayName(token string) string {
	switch token {
	case "pro":
		return "Pro"
	case "pro_plus":
		return "Pro Plus"
	case "youth":
		return "Youth"
	case "advanced":
		return "Advanced"
	case "flagship":
		return "Flagship"
	default:
		return ""
	}
}

// resolveUpdatedAt 复刻 Node 的取值优先级（快照采集时间 > 账号行更新时间）。
//
// Node 在这两级之间还有 probeCheckedAt，本切片不读探针表，所以只保留这两级。
func resolveUpdatedAt(configured, apiKeyMode bool, capturedAtMS, accountUpdatedAtMS int64) int64 {
	// Node 行的 updatedAt 是状态/记录更新时间，不是额度快照采集时间；
	// 账号行缺失时才用快照时间兜底，避免把「刚采集」误当成「刚变更」。
	if accountUpdatedAtMS > 0 {
		return accountUpdatedAtMS
	}
	return capturedAtMS
}

// resolveZcodeRegion 只认区域表里的取值；未知值留空（与 Node 的
// resolveZcodeAccountRegion 一致：未判定不能被回落到默认区域）。
func resolveZcodeRegion(provider, region string) string {
	if !strings.EqualFold(strings.TrimSpace(provider), "zcode") {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(region)) {
	case "zai", "bigmodel":
		return strings.ToLower(strings.TrimSpace(region))
	default:
		return ""
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

package launchselection

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/accountadmission"
)

// RankedCandidate 是一次自动选号的候选排序结果：权重决定优先级，概率是权重归一化后的值。
type RankedCandidate struct {
	Candidate   Candidate
	Active      bool
	Recent      bool
	Weight      float64
	Probability float64
	Selected    bool
	Reasons     []string

	lastUsed int64
}

// Rank 以只读方式计算自动选号排序，不写选择记录、不创建锁文件。
// 预览（--dry-run）与真实 Pick 使用同一套打分，保证「预演会选择谁」与实际一致。
func Rank(ctx context.Context, options Options) ([]RankedCandidate, error) {
	candidates, err := fetchCandidates(ctx, options)
	if err != nil {
		return nil, err
	}
	nowFunc := time.Now
	if options.Now != nil {
		nowFunc = options.Now
	}
	return rankCandidates(candidates, activeCandidates(options, candidates), readUsageState(options.AIHomeDir), options.Model, nowFunc().UnixMilli(), options.Eligibility), nil
}

func readUsageState(aiHomeDir string) *usageState {
	if strings.TrimSpace(aiHomeDir) == "" {
		return &usageState{}
	}
	raw, _ := os.ReadFile(usagePath(aiHomeDir))
	return parseUsage(raw)
}

func activeCandidates(options Options, candidates []Candidate) map[string]bool {
	active := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		provider := strings.TrimSpace(candidate.Provider)
		if provider == "" {
			provider = options.Provider
		}
		active[candidate.AccountRef] = accountadmission.Active(
			options.AIHomeDir,
			provider,
			candidate.AccountRef,
		)
	}
	return active
}

func rankCandidates(
	candidates []Candidate,
	active map[string]bool,
	usage *usageState,
	model string,
	nowMS int64,
	eligibility func(Candidate) (bool, string),
) []RankedCandidate {
	model = strings.TrimSpace(model)
	ranked := make([]RankedCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		lastUsed := usage.lastUsed(candidate.AccountRef)
		item := RankedCandidate{
			Candidate: candidate,
			Active:    active[candidate.AccountRef],
			Recent:    nowMS-lastUsed < recentWindowMillis,
			lastUsed:  lastUsed,
		}
		zeroReason, degraded, reasons := evaluateCandidate(candidate, model, nowMS)
		if zeroReason == "" && eligibility != nil {
			if eligible, reason := eligibility(candidate); !eligible {
				zeroReason = strings.TrimSpace(reason)
				if zeroReason == "" {
					zeroReason = eligibilityRejectionReason
				}
			}
		}
		item.Reasons = reasons
		if zeroReason != "" {
			item.Reasons = append([]string{zeroReason}, reasons...)
			ranked = append(ranked, item)
			continue
		}
		item.Weight = candidateBaseWeight(candidate)
		if item.Active {
			item.Weight *= 0.3
		}
		if item.Recent {
			item.Weight *= 0.6
		}
		switch degraded {
		case "rate_limited":
			item.Weight *= 0.08
		case "model":
			item.Weight *= 0.2
		}
		if item.Active {
			item.Reasons = append(item.Reasons, "已有运行中会话（降级）")
		}
		if item.Recent {
			item.Reasons = append(item.Reasons, "刚被选中过（降级）")
		}
		if len(item.Reasons) == 0 {
			item.Reasons = append(item.Reasons, "正常")
		}
		ranked = append(ranked, item)
	}
	sort.SliceStable(ranked, func(left, right int) bool {
		a, b := ranked[left], ranked[right]
		if a.Weight != b.Weight {
			return a.Weight > b.Weight
		}
		if a.lastUsed != b.lastUsed {
			return a.lastUsed < b.lastUsed
		}
		if a.Candidate.DisplayID != b.Candidate.DisplayID {
			ai, aErr := strconv.Atoi(strings.TrimSpace(a.Candidate.DisplayID))
			bi, bErr := strconv.Atoi(strings.TrimSpace(b.Candidate.DisplayID))
			if aErr == nil && bErr == nil && ai != bi {
				return ai < bi
			}
			return a.Candidate.DisplayID < b.Candidate.DisplayID
		}
		return a.Candidate.AccountRef < b.Candidate.AccountRef
	})
	total := 0.0
	for _, item := range ranked {
		total += item.Weight
	}
	if total > 0 {
		for index := range ranked {
			ranked[index].Probability = ranked[index].Weight / total
		}
	}
	if len(ranked) > 0 && ranked[0].Weight > 0 {
		ranked[0].Selected = true
	}
	return ranked
}

// candidateBaseWeight 以剩余额度给基础权重（50..150；未知 45），
// 再乘运行中会话/刚被选过/429 降级系数，概率按总权重归一化。
func candidateBaseWeight(candidate Candidate) float64 {
	if candidate.RemainingPct == nil {
		return 45
	}
	remaining := *candidate.RemainingPct
	if remaining < 0 {
		return 45
	}
	if remaining > 100 {
		remaining = 100
	}
	return 50 + remaining
}

// eligibilityRejectionReason 是"账号健康、但该 CLI 无法用它的凭据启动"的零概率原因。
const eligibilityRejectionReason = "凭据类型无法用于该 CLI 启动（概率 0）"

// evaluateCandidate 返回硬性不可用原因（概率 0）、降级类型与中文说明。
//   - 账号级 429/限流：降级，不直接清零；
//   - 未指定模型时的模型级冷却/阻塞：降级；
//   - 指定模型且该模型（或账号级 "*"）429/阻塞：概率直接 0。
func evaluateCandidate(candidate Candidate, model string, nowMS int64) (zeroReason string, degraded string, reasons []string) {
	if !candidate.Enabled || strings.EqualFold(strings.TrimSpace(candidate.Status), "down") {
		return "账号已关闭", "", nil
	}
	if !candidate.Configured {
		return "未配置凭据", "", nil
	}
	if strings.TrimSpace(candidate.DisplayID) == "" {
		return "缺少账号编号", "", nil
	}
	runtimeStatus := strings.ToLower(strings.TrimSpace(candidate.RuntimeStatus))
	runtimeReason := strings.ToLower(strings.TrimSpace(candidate.RuntimeReason))
	if runtimeStatus == "auth_invalid" || runtimeStatus == "token_expired" ||
		runtimeReason == "token_expired" || strings.HasPrefix(runtimeReason, "account_recovery_required:") {
		return "认证失效，需要重新登录", "", nil
	}
	if strings.EqualFold(strings.TrimSpace(candidate.QuotaStatus), "exhausted") ||
		runtimeStatus == "quota_exhausted" || strings.EqualFold(strings.TrimSpace(candidate.SchedulableStatus), "blocked_by_quota") {
		return "额度已耗尽", "", nil
	}

	modelDegraded := false
	for _, item := range candidate.RuntimeModels {
		name := strings.TrimSpace(item.Model)
		if name == "" {
			continue
		}
		active := len(item.Blocks) > 0 || item.CooldownUntil > nowMS
		if !active {
			continue
		}
		label := fmt.Sprintf("模型 %s", name)
		if name == "*" {
			label = "全部模型"
		}
		matchesModel := name == "*" || strings.EqualFold(name, model)
		if model != "" && matchesModel {
			until := ""
			if item.CooldownUntil > nowMS {
				until = "，恢复 " + formatSelectionClock(item.CooldownUntil)
			}
			return fmt.Sprintf("%s 429/受限（概率 0%s）", label, until), "", nil
		}
		if model == "" {
			modelDegraded = true
			until := ""
			if item.CooldownUntil > nowMS {
				until = " 至 " + formatSelectionClock(item.CooldownUntil)
			}
			reasons = append(reasons, fmt.Sprintf("%s 冷却中%s（降级）", label, until))
		}
	}

	schedulable := strings.TrimSpace(candidate.SchedulableStatus)
	rateLimited := runtimeStatus == "rate_limited"
	if schedulable != "" && !strings.EqualFold(schedulable, "schedulable") {
		switch schedulable {
		case "blocked_by_runtime_status", "blocked_by_runtime":
			if !rateLimited && strings.Contains(runtimeReason, "rate_limited") {
				rateLimited = true
			}
			if !rateLimited && runtimeStatus != "" && runtimeStatus != "healthy" && runtimeStatus != "unknown" {
				reason := strings.TrimSpace(candidate.RuntimeReason)
				if reason == "" {
					reason = runtimeStatus
				}
				return "运行态受限: " + reason, "", nil
			}
			if !rateLimited && runtimeStatus == "" {
				reason := strings.TrimSpace(candidate.RuntimeReason)
				if reason == "" {
					reason = "blocked_by_runtime"
				}
				return "运行态受限: " + reason, "", nil
			}
		case "blocked_by_policy":
			return "已停池（策略限制）", "", nil
		case "blocked_by_account_status":
			return "账号不可用", "", nil
		default:
			if !rateLimited {
				return "不可调度: " + schedulable, "", nil
			}
		}
	}
	if rateLimited {
		degraded = "rate_limited"
		until := ""
		if candidate.RuntimeUntil > nowMS {
			until = " 至 " + formatSelectionClock(candidate.RuntimeUntil)
		}
		reasons = append([]string{fmt.Sprintf("账号 429 限流%s（降级）", until)}, reasons...)
		return "", degraded, reasons
	}
	if modelDegraded {
		return "", "model", reasons
	}
	if runtimeStatus != "" && runtimeStatus != "healthy" && runtimeStatus != "unknown" {
		return "运行态受限: " + strings.TrimSpace(candidate.RuntimeStatus), "", nil
	}
	return "", "", reasons
}

func formatSelectionClock(untilMS int64) string {
	if untilMS <= 0 {
		return ""
	}
	return time.UnixMilli(untilMS).Format("01-02 15:04")
}

func hasUsableCandidate(candidates []Candidate) bool {
	for _, candidate := range candidates {
		if candidate.Enabled && candidate.Configured && strings.TrimSpace(candidate.DisplayID) != "" {
			return true
		}
	}
	return false
}

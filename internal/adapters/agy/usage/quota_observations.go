package usage

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"strings"

	"github.com/madou1217/ai_home/core/accounts/agy"
	usagecore "github.com/madou1217/ai_home/core/accountusage"
)

// 本文件移植 Node lib/account/quota-reset/agy-strategy.js 的 extractObservations：
// 把一份 agy 展示文档投影成额度桶观测。
//
// agy 的额度不是「每个模型一个桶」：上游把模型分成两个模型池——
// Gemini 与 Claude & GPT——每个池各有 5h 与 Weekly 两个滑动窗口，
// 所以统计维度固定是 4 个：
//
//	rate_limit:gemini_5h        rate_limit:gemini_week
//	rate_limit:claude_gpt_5h    rate_limit:claude_gpt_week
//
// 不这样聚合的话，同一个池里的十几个模型会变成十几条互不相干的曲线，
// 窗口统计既对不上号，也没法回答「这个池这周还剩多少」。
//
// 窗口类型判据（与 Node 同序）：
//  1. resetAtMs > capturedAt：按 ceil((reset-captured)/60000) > 360 判周窗口，否则 5h；
//  2. 否则看 resetIn 文本里是否有 day / days / 单独的 d，有则周窗口；
//  3. 都没有时按 5h。
//
// 故意不同：Node 在 snapshot.models 不是数组时会退回 entries[] 的通用分支；
// agy 文档只产出 models[]（docs: parseAgyCodeAssistQuotaSnapshot），entries 分支
// 属于时间窗型 Provider，各自适配器已有实现，这里不再复制一份。

const (
	// agyFiveHourWindowMinutes / agyWeeklyWindowMinutes 与 Node 的 windowMinutes 同值。
	agyFiveHourWindowMinutes = agy.QuotaWindow5hMinutes
	agyWeeklyWindowMinutes   = agy.QuotaWindowWeekMinutes
	// agyWeeklyThresholdMinutes 是 Node 的周窗口判据（> 360 分钟）。
	agyWeeklyThresholdMinutes = agy.QuotaWeeklyThresholdMinutes
)

// agyWeeklyResetInPattern 对应 Node 的 /days?|\bd\b/i。
var agyWeeklyResetInPattern = regexp.MustCompile(`(?i)days?|\bd\b`)

// QuotaObservation 是一个 (模型池, 窗口) 额度桶的观测，字段与 Node 同名。
type QuotaObservation struct {
	QuotaKey          string
	WindowLabel       string
	WindowMinutes     int64
	RemainingPct      *float64
	ExpectedResetAtMS int64
	PlanType          string
	CapturedAtMS      int64
}

// quotaObservationBucket 是聚合中的桶（Node agyBuckets 的 value）。
type quotaObservationBucket struct {
	quotaKey          string
	windowLabel       string
	windowMinutes     int64
	remainingPct      *float64
	expectedResetAtMS int64
}

func mergeObservationBucket(
	buckets map[string]*quotaObservationBucket,
	order *[]string,
	quotaKey string,
	windowLabel string,
	windowMinutes int64,
	remainingPct *float64,
	expectedResetAtMS int64,
) *quotaObservationBucket {
	bucket := buckets[quotaKey]
	if bucket == nil {
		bucket = &quotaObservationBucket{
			quotaKey:      quotaKey,
			windowLabel:   windowLabel,
			windowMinutes: windowMinutes,
		}
		buckets[quotaKey] = bucket
		*order = append(*order, quotaKey)
	}
	// 同一个池同一个窗口：取最低剩余与最晚重置（Node 的 merge 规则）。
	if remainingPct != nil && (bucket.remainingPct == nil || *remainingPct < *bucket.remainingPct) {
		copied := *remainingPct
		bucket.remainingPct = &copied
	}
	if expectedResetAtMS > 0 && expectedResetAtMS > bucket.expectedResetAtMS {
		bucket.expectedResetAtMS = expectedResetAtMS
	}
	return bucket
}

// BuildQuotaObservations 复刻 Node AgyQuotaResetStrategy.extractObservations，
// 并优先使用展示文档里的 quotaGroups（完整 5h + Weekly 四桶口径）；缺失或旧快照
// 时自动回退到 models[] 聚合，同时允许 models[] 为缺 resetAtMs 的非满额摘要桶补齐重置时刻。
//
// capturedAtMS 是本次采集时刻；它决定窗口类型，也写进每条观测。传 0 时行为与
// Node 用 0 一致（resetAt > 0 会被判成周窗口），调用方应传文档的 capturedAt。
func BuildQuotaObservations(payload []byte, capturedAtMS int64) []QuotaObservation {
	document, ok := parseUsageDocument(payload)
	if !ok {
		return nil
	}
	planType := snapshotPlanType(firstNonEmpty(
		readText(firstField(document.account, "subscriptionTier")),
		readText(firstField(document.account, "planType")),
		readText(firstField(document.object, "subscriptionTier")),
		readText(firstField(document.object, "planType")),
	))
	buckets := make(map[string]*quotaObservationBucket, 4)
	order := make([]string, 0, 4)
	fromSummary := make(map[string]bool, 4)

	if summaryGroups, isArray := splitArray(document.object["quotaGroups"]); isArray {
		for _, rawGroup := range summaryGroups {
			groupObj := rawObject(rawGroup)
			if groupObj == nil {
				continue
			}
			poolKey := strings.ToLower(readText(firstField(groupObj, "key")))
			if poolKey == "" {
				poolKey = quotaSummaryGroupKey(readText(firstField(groupObj, "displayName")))
			}
			groupBuckets, hasBuckets := splitArray(groupObj["buckets"])
			if !hasBuckets {
				continue
			}
			for _, rawBucket := range groupBuckets {
				bucketObj := rawObject(rawBucket)
				if bucketObj == nil {
					continue
				}
				windowKey := quotaSummaryWindow(readText(firstField(bucketObj, "window")))
				quotaKey, windowLabel, windowMinutes, valid := agy.CanonicalQuotaBucketForWindow(poolKey, windowKey)
				if !valid {
					continue
				}
				remainingPct := strictJSONNumber(firstField(bucketObj, "remainingPct"))
				if remainingPct != nil {
					clamped := math.Max(0, math.Min(100, *remainingPct))
					remainingPct = &clamped
				}
				expectedResetAtMS := int64(0)
				if value, ok := jsNumber(firstField(bucketObj, "resetAtMs")); ok && value > 0 {
					expectedResetAtMS = int64(math.Trunc(value))
				}
				if remainingPct == nil && expectedResetAtMS == 0 {
					continue
				}
				mergeObservationBucket(buckets, &order, quotaKey, windowLabel, windowMinutes, remainingPct, expectedResetAtMS)
				fromSummary[quotaKey] = true
			}
		}
	}

	for _, raw := range document.models {
		model := rawObject(raw)
		if model == nil {
			continue
		}
		modelID := strings.ToLower(readText(firstField(model, "model")))
		if modelID == "" {
			continue
		}
		poolKey, _ := agy.ResolveQuotaPool(modelID)
		// Node 只认真正的 JSON number：字符串形式的 remainingPct 在这条路径里是「未知」，
		// 与文档读取路径（Number() 强转）刻意不同。
		remainingPct := strictJSONNumber(firstField(model, "remainingPct"))
		if remainingPct != nil {
			clamped := math.Max(0, math.Min(100, *remainingPct))
			remainingPct = &clamped
		}
		expectedResetAtMS := int64(0)
		if value, ok := jsNumber(firstField(model, "resetAtMs")); ok && value > 0 {
			expectedResetAtMS = int64(math.Trunc(value))
		}
		isWeekly := false
		if expectedResetAtMS > 0 && expectedResetAtMS > capturedAtMS {
			diffMinutes := int64(math.Ceil(float64(expectedResetAtMS-capturedAtMS) / 60000))
			isWeekly = diffMinutes > agyWeeklyThresholdMinutes
		} else if resetIn := readText(firstField(model, "resetIn")); resetIn != "" &&
			agyWeeklyResetInPattern.MatchString(resetIn) {
			isWeekly = true
		}
		windowKey := agy.QuotaWindow5hKey
		if isWeekly {
			windowKey = agy.QuotaWindowWeekKey
		}
		quotaKey, windowLabel, windowMinutes, _ := agy.CanonicalQuotaBucketForWindow(poolKey, windowKey)
		if fromSummary[quotaKey] {
			bucket := buckets[quotaKey]
			if bucket != nil &&
				bucket.expectedResetAtMS == 0 &&
				bucket.remainingPct != nil &&
				*bucket.remainingPct < 100 &&
				expectedResetAtMS > 0 {
				bucket.expectedResetAtMS = expectedResetAtMS
			}
			continue
		}
		mergeObservationBucket(buckets, &order, quotaKey, windowLabel, windowMinutes, remainingPct, expectedResetAtMS)
	}

	observations := make([]QuotaObservation, 0, len(order))
	for _, key := range order {
		bucket := buckets[key]
		if bucket.remainingPct == nil && bucket.expectedResetAtMS == 0 {
			continue
		}
		observations = append(observations, QuotaObservation{
			QuotaKey:          bucket.quotaKey,
			WindowLabel:       bucket.windowLabel,
			WindowMinutes:     bucket.windowMinutes,
			RemainingPct:      bucket.remainingPct,
			ExpectedResetAtMS: bucket.expectedResetAtMS,
			PlanType:          planType,
			CapturedAtMS:      capturedAtMS,
		})
	}
	return observations
}

// BuildQuotaWindowSamples converts an AGY usage snapshot (and optional display document)
// into canonical pool×window samples for quota history and reset detection.
func BuildQuotaWindowSamples(
	snapshot usagecore.Snapshot,
	document *usagecore.Document,
) []usagecore.QuotaWindowSample {
	capturedAtMS := snapshot.CapturedAt().UnixMilli()
	if capturedAtMS <= 0 {
		return nil
	}
	if document != nil && len(document.Payload()) > 0 {
		observations := BuildQuotaObservations(document.Payload(), capturedAtMS)
		if len(observations) > 0 {
			samples := make([]usagecore.QuotaWindowSample, 0, len(observations))
			for _, obs := range observations {
				samples = append(samples, usagecore.QuotaWindowSample{
					QuotaKey:          obs.QuotaKey,
					WindowLabel:       obs.WindowLabel,
					WindowMinutes:     obs.WindowMinutes,
					RemainingPct:      obs.RemainingPct,
					ExpectedResetAtMS: obs.ExpectedResetAtMS,
					CapturedAtMS:      capturedAtMS,
					PlanType:          firstNonEmpty(obs.PlanType, snapshot.PlanType()),
				})
			}
			return samples
		}
	}

	buckets := make(map[string]*quotaObservationBucket, 4)
	order := make([]string, 0, 4)
	for _, entry := range snapshot.Entries() {
		if entry.Kind() != usagecore.KindWindow {
			continue
		}
		bucketName := strings.TrimSpace(entry.Bucket())
		if bucketName == "" {
			continue
		}
		quotaKey, windowLabel, windowMinutes := agy.CanonicalQuotaBucket(bucketName, entry.WindowSeconds()/60)
		var remainingPct *float64
		if basisPoints, known := entry.RemainingBasisPoints(); known {
			value := float64(basisPoints) / 100
			remainingPct = &value
		}
		expectedResetAtMS := int64(0)
		if resetAt := entry.ResetAt(); !resetAt.IsZero() {
			expectedResetAtMS = resetAt.UnixMilli()
		}
		mergeObservationBucket(buckets, &order, quotaKey, windowLabel, windowMinutes, remainingPct, expectedResetAtMS)
	}
	samples := make([]usagecore.QuotaWindowSample, 0, len(order))
	for _, key := range order {
		bucket := buckets[key]
		if bucket.remainingPct == nil && bucket.expectedResetAtMS == 0 {
			continue
		}
		samples = append(samples, usagecore.QuotaWindowSample{
			QuotaKey:          bucket.quotaKey,
			WindowLabel:       bucket.windowLabel,
			WindowMinutes:     bucket.windowMinutes,
			RemainingPct:      bucket.remainingPct,
			ExpectedResetAtMS: bucket.expectedResetAtMS,
			CapturedAtMS:      capturedAtMS,
			PlanType:          snapshot.PlanType(),
		})
	}
	return samples
}

// strictJSONNumber 只在字段是 JSON number 时返回数值（Node typeof === 'number'）。
func strictJSONNumber(payload json.RawMessage) *float64 {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] == '"' || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	value, ok := jsNumber(trimmed)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

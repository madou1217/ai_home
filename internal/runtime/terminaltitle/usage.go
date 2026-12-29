package terminaltitle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/accounts/agy"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// UsageSnapshot is the read model behind the usage and account frames.
type UsageSnapshot struct {
	Frames []UsageFrame
	Email  string
	Plan   string
}

// MissingUsage reports the benign "no snapshot yet" errors. Callers treat it
// as an empty fact, not a failure.
func MissingUsage(err error) bool {
	return err == nil || errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist)
}

// ReadUsageSnapshot reads the latest account_usage_snapshots row. It never
// refreshes quota or performs network I/O; the server owns snapshot capture.
func ReadUsageSnapshot(ctx context.Context, home, accountRef string) (UsageSnapshot, error) {
	ref := strings.TrimSpace(accountRef)
	home = strings.TrimSpace(home)
	if ref == "" || home == "" {
		return UsageSnapshot{}, nil
	}
	databasePath, err := appstate.DatabasePath(home)
	if err != nil {
		return UsageSnapshot{}, err
	}
	readCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	db, err := appstate.OpenReadOnly(readCtx, databasePath)
	if err != nil {
		if MissingUsage(err) {
			return UsageSnapshot{}, nil
		}
		return UsageSnapshot{}, err
	}
	defer db.Close()

	var raw string
	if err := db.QueryRowContext(readCtx,
		`SELECT payload_json FROM account_usage_snapshots WHERE account_ref = ? ORDER BY captured_at_ms DESC LIMIT 1`,
		ref,
	).Scan(&raw); err != nil {
		if MissingUsage(err) {
			return UsageSnapshot{}, nil
		}
		return UsageSnapshot{}, err
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return UsageSnapshot{}, err
	}
	return snapshotFromPayload(doc), nil
}

func snapshotFromPayload(doc map[string]any) UsageSnapshot {
	snapshot := UsageSnapshot{}
	if isAGYUsageDocument(doc) {
		snapshot.Frames = agyPoolUsageFrames(doc)
	} else {
		for _, name := range []string{"windows", "entries", "models"} {
			values, _ := doc[name].([]any)
			for _, value := range values {
				entry, ok := value.(map[string]any)
				if !ok {
					continue
				}
				pct, known := entry["remainingPct"].(float64)
				if !known {
					continue
				}
				label, _ := entry["label"].(string)
				if strings.TrimSpace(label) == "" {
					label, _ = entry["window"].(string)
				}
				if strings.TrimSpace(label) == "" {
					label, _ = entry["bucket"].(string)
				}
				reset, _ := entry["resetIn"].(string)
				remaining := pct
				snapshot.Frames = append(snapshot.Frames, UsageFrame{
					Label:        strings.TrimSpace(label),
					RemainingPct: &remaining,
					ResetIn:      strings.TrimSpace(reset),
				})
				if len(snapshot.Frames) >= 8 {
					break
				}
			}
		}
	}
	if len(snapshot.Frames) == 0 {
		if pct, ok := doc["remainingPct"].(float64); ok {
			remaining := pct
			snapshot.Frames = append(snapshot.Frames, UsageFrame{RemainingPct: &remaining})
		}
	}
	if account, ok := doc["account"].(map[string]any); ok {
		snapshot.Email, _ = account["email"].(string)
		snapshot.Plan, _ = account["planType"].(string)
		if strings.TrimSpace(snapshot.Plan) == "" {
			snapshot.Plan, _ = account["planName"].(string)
		}
	}
	snapshot.Email = strings.TrimSpace(snapshot.Email)
	snapshot.Plan = strings.TrimSpace(snapshot.Plan)
	return snapshot
}

func isAGYUsageDocument(doc map[string]any) bool {
	kind, _ := doc["kind"].(string)
	if strings.EqualFold(strings.TrimSpace(kind), "agy_code_assist_quota") {
		return true
	}
	groups, _ := doc["quotaGroups"].([]any)
	for _, raw := range groups {
		group, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		key, _ := group["key"].(string)
		if strings.EqualFold(strings.TrimSpace(key), agy.QuotaPoolGemini) ||
			strings.EqualFold(strings.TrimSpace(key), agy.QuotaPoolClaudeGPT) {
			return true
		}
	}
	return false
}

// agyUsageBucket aggregates one pool × window bucket using the same merge rule as
// AGY quota observations: quotaGroups summary is authoritative for percentage,
// models[] only fills missing buckets and backfills missing reset timestamps.
type agyUsageBucket struct {
	label       string
	pct         *float64
	resetAtMS   int64
	resetIn     string
	fromSummary bool
}

func agyPoolUsageFrames(doc map[string]any) []UsageFrame {
	nowMs := time.Now().UnixMilli()
	capturedAtMS := int64(numberValue(doc["capturedAt"]))
	if capturedAtMS <= 0 {
		capturedAtMS = nowMs
	}
	buckets := make(map[string]*agyUsageBucket, 4)
	order := [][2]string{
		{agy.QuotaPoolGemini, agy.QuotaWindow5hKey},
		{agy.QuotaPoolClaudeGPT, agy.QuotaWindow5hKey},
		{agy.QuotaPoolGemini, agy.QuotaWindowWeekKey},
		{agy.QuotaPoolClaudeGPT, agy.QuotaWindowWeekKey},
	}
	bucketFor := func(poolKey, windowKey string) *agyUsageBucket {
		key := poolKey + ":" + windowKey
		b := buckets[key]
		if b == nil {
			b = &agyUsageBucket{label: agyPoolWindowLabel(poolKey, windowKey)}
			buckets[key] = b
		}
		return b
	}
	mergePctAndReset := func(b *agyUsageBucket, pct float64, hasPct bool, resetAtMS int64) {
		if hasPct {
			clamped := pct
			if clamped < 0 {
				clamped = 0
			}
			if clamped > 100 {
				clamped = 100
			}
			if b.pct == nil || clamped < *b.pct {
				v := clamped
				b.pct = &v
			}
		}
		if resetAtMS > b.resetAtMS {
			b.resetAtMS = resetAtMS
		}
	}

	groups, _ := doc["quotaGroups"].([]any)
	for _, rawGroup := range groups {
		group, ok := rawGroup.(map[string]any)
		if !ok {
			continue
		}
		poolKey, _ := group["key"].(string)
		poolKey = strings.ToLower(strings.TrimSpace(poolKey))
		if poolKey != agy.QuotaPoolGemini && poolKey != agy.QuotaPoolClaudeGPT {
			displayName, _ := group["displayName"].(string)
			poolKey, _ = agy.ResolveQuotaPool(displayName)
		}
		entries, _ := group["buckets"].([]any)
		for _, rawBucket := range entries {
			entry, ok := rawBucket.(map[string]any)
			if !ok {
				continue
			}
			windowKey := agyWindowKey(entry["window"])
			if windowKey == "" {
				continue
			}
			pct, hasPct := entry["remainingPct"].(float64)
			resetAtMS := int64(numberValue(entry["resetAtMs"]))
			if !hasPct && resetAtMS <= 0 {
				continue
			}
			b := bucketFor(poolKey, windowKey)
			mergePctAndReset(b, pct, hasPct, resetAtMS)
			if reset, ok := entry["resetIn"].(string); ok && strings.TrimSpace(reset) != "" {
				b.resetIn = strings.TrimSpace(reset)
			}
			b.fromSummary = true
		}
	}

	models, _ := doc["models"].([]any)
	for _, rawModel := range models {
		entry, ok := rawModel.(map[string]any)
		if !ok {
			continue
		}
		modelID := firstNonEmptyString(entry["model"], entry["bucket"], entry["id"])
		if modelID == "" {
			continue
		}
		poolKey, _ := agy.ResolveQuotaPool(modelID)
		pct, hasPct := entry["remainingPct"].(float64)
		resetAtMS := int64(numberValue(entry["resetAtMs"]))
		if !hasPct && resetAtMS <= 0 {
			continue
		}
		windowKey := agyWindowKey(entry["window"])
		if windowKey == "" {
			windowMinutes := int64(0)
			if resetAtMS > capturedAtMS {
				windowMinutes = (resetAtMS - capturedAtMS + 59999) / 60000
			}
			quotaKey, _, _ := agy.CanonicalQuotaBucket(modelID, windowMinutes)
			if strings.HasSuffix(quotaKey, "_"+agy.QuotaWindowWeekKey) {
				windowKey = agy.QuotaWindowWeekKey
			} else {
				windowKey = agy.QuotaWindow5hKey
			}
		}
		b := bucketFor(poolKey, windowKey)
		resetIn, _ := entry["resetIn"].(string)
		if b.fromSummary {
			if b.resetAtMS == 0 && b.resetIn == "" {
				b.resetAtMS = resetAtMS
				b.resetIn = strings.TrimSpace(resetIn)
			}
			continue
		}
		mergePctAndReset(b, pct, hasPct, resetAtMS)
		if b.resetIn == "" && strings.TrimSpace(resetIn) != "" {
			b.resetIn = strings.TrimSpace(resetIn)
		}
	}

	frames := make([]UsageFrame, 0, len(order))
	for _, pair := range order {
		b := buckets[pair[0]+":"+pair[1]]
		if b == nil || (b.pct == nil && b.resetAtMS <= 0) {
			continue
		}
		entry := UsageFrame{Label: b.label, RemainingPct: b.pct}
		if resetIn := agyResetInText(b.resetAtMS, nowMs, b.resetIn); resetIn != "" {
			entry.ResetIn = resetIn
		}
		frames = append(frames, entry)
	}
	return frames
}

func agyPoolWindowLabel(poolKey, windowKey string) string {
	pool := ""
	switch poolKey {
	case agy.QuotaPoolGemini:
		pool = "Gemini"
	case agy.QuotaPoolClaudeGPT:
		pool = "Claude & GPT"
	}
	if pool == "" {
		return strings.TrimSpace(windowKey)
	}
	if windowKey == agy.QuotaWindowWeekKey {
		return pool + " Weekly"
	}
	return pool + " 5h"
}

func agyWindowKey(value any) string {
	s, _ := value.(string)
	switch strings.ToLower(strings.TrimSpace(s)) {
	case agy.QuotaWindow5hKey, "hourly":
		return agy.QuotaWindow5hKey
	case agy.QuotaWindowWeekKey, "weekly":
		return agy.QuotaWindowWeekKey
	}
	return ""
}

func agyResetInText(resetAtMS, nowMs int64, fallback string) string {
	if resetAtMS > nowMs {
		minutes := (resetAtMS - nowMs + 59999) / 60000
		hours := minutes / 60
		rem := minutes % 60
		switch {
		case hours > 0 && rem > 0:
			return fmt.Sprintf("%dh %dm", hours, rem)
		case hours > 0:
			return fmt.Sprintf("%dh", hours)
		case rem > 0:
			return fmt.Sprintf("%dm", rem)
		}
	}
	return strings.TrimSpace(fallback)
}

func numberValue(value any) float64 {
	v, _ := value.(float64)
	return v
}

func firstNonEmptyString(values ...any) string {
	for _, value := range values {
		if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

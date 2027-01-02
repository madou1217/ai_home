package sqliteaccount

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/core/accounts/agy"
	usagecore "github.com/madou1217/ai_home/core/accountusage"
	agyusage "github.com/madou1217/ai_home/internal/adapters/agy/usage"
)

const canonicalAgyQuotaKeysSQL = `('rate_limit:gemini_5h','rate_limit:gemini_week','rate_limit:claude_gpt_5h','rate_limit:claude_gpt_week')`

// consolidateLegacyAgyQuotaHistory folds legacy per-model AGY quota rows
// into the 4 canonical pool×window buckets, repairs misclassified final-6h
// weekly samples/events, backfills missed weekly cycle rollovers, and seeds
// missing weekly detector states once on startup.
func (store *Store) consolidateLegacyAgyQuotaHistory(ctx context.Context) error {
	if store == nil || store.db == nil || ctx == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	needsMigration, err := store.hasLegacyAgyQuotaRows(ctx)
	if err != nil {
		return err
	}
	if !needsMigration {
		return nil
	}

	store.routingWrites.Lock()
	defer store.routingWrites.Unlock()

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始 AGY 额度历史归并事务失败: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := consolidateLegacyAgyWindowSamples(ctx, tx); err != nil {
		return err
	}
	if err := consolidateLegacyAgyResetEvents(ctx, tx); err != nil {
		return err
	}
	if err := backfillMissedAgyWeeklyResetEvents(ctx, tx); err != nil {
		return err
	}
	if err := consolidateLegacyAgyDetectorStates(ctx, tx); err != nil {
		return err
	}
	if err := seedMissingAgyWeeklyDetectorStates(ctx, tx); err != nil {
		return err
	}
	if err := store.replayLatestAgyUsageSnapshots(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交 AGY 额度历史归并事务失败: %w", err)
	}
	return nil
}

func (store *Store) hasLegacyAgyQuotaRows(ctx context.Context) (bool, error) {
	query := `
		SELECT
			EXISTS(
				SELECT 1 FROM account_quota_reset_events
				WHERE provider_id = 'agy'
				  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
				  AND quota_key NOT IN ` + canonicalAgyQuotaKeysSQL + `
				LIMIT 1
			),
			EXISTS(
				SELECT 1 FROM account_quota_detector_state
				WHERE provider_id = 'agy'
				  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
				  AND quota_key NOT IN ` + canonicalAgyQuotaKeysSQL + `
				LIMIT 1
			),
			EXISTS(
				SELECT 1 FROM account_quota_window_samples
				WHERE provider_id = 'agy'
				  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
				  AND quota_key NOT IN ` + canonicalAgyQuotaKeysSQL + `
				LIMIT 1
			),
			EXISTS(
				SELECT 1 FROM (
					SELECT account_ref,
					       CASE
						       WHEN quota_key IN ('rate_limit:claude_gpt_5h','rate_limit:claude_gpt_week') THEN 'claude_gpt'
						       ELSE 'gemini'
					       END AS pool,
					       expected_reset_at_ms
					FROM account_quota_window_samples
					WHERE provider_id = 'agy'
					  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
					  AND quota_key IN ('rate_limit:gemini_5h','rate_limit:gemini_week','rate_limit:claude_gpt_5h','rate_limit:claude_gpt_week')
					  AND expected_reset_at_ms > 0
					GROUP BY account_ref, pool, expected_reset_at_ms
					HAVING COUNT(DISTINCT quota_key) > 1
				)
				LIMIT 1
			),
			EXISTS(
				SELECT 1 FROM account_quota_reset_events e
				WHERE e.provider_id = 'agy'
				  AND e.account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
				  AND e.quota_key IN ('rate_limit:gemini_5h','rate_limit:claude_gpt_5h')
				  AND e.event_kind = 'replenishment'
				  AND e.previous_expected_reset_at_ms > e.occurred_at_ms + 360 * 60 * 1000
				LIMIT 1
			),
			EXISTS(
				SELECT 1 FROM (
					SELECT account_ref, quota_key, expected_reset_at_ms,
					       MIN(remaining_pct) AS min_pct,
					       MAX(captured_at_ms) AS last_cap
					FROM account_quota_window_samples
					WHERE provider_id = 'agy'
					  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
					  AND quota_key IN ('rate_limit:gemini_week','rate_limit:claude_gpt_week')
					  AND expected_reset_at_ms > 0
					GROUP BY account_ref, quota_key, expected_reset_at_ms
					HAVING MIN(remaining_pct) < 99.5
					   AND ABS(MAX(captured_at_ms) - (expected_reset_at_ms - 10080 * 60000)) > 90000
				) w
				WHERE EXISTS (
					SELECT 1 FROM account_quota_window_samples after_s
					WHERE after_s.provider_id = 'agy'
					  AND after_s.account_ref = w.account_ref
					  AND after_s.quota_key IN (
						CASE WHEN w.quota_key = 'rate_limit:claude_gpt_week' THEN 'rate_limit:claude_gpt_5h' ELSE 'rate_limit:gemini_5h' END,
						w.quota_key
					  )
					  AND after_s.captured_at_ms >= w.expected_reset_at_ms - 180000
					  AND (after_s.expected_reset_at_ms != w.expected_reset_at_ms OR after_s.remaining_pct >= 99.5)
				)
				AND NOT EXISTS (
					SELECT 1 FROM account_quota_reset_events ev
					WHERE ev.provider_id = 'agy'
					  AND ev.account_ref = w.account_ref
					  AND ev.quota_key = w.quota_key
					  AND (
						ABS(ev.occurred_at_ms - w.expected_reset_at_ms) <= 12 * 3600 * 1000
						OR ev.previous_expected_reset_at_ms = w.expected_reset_at_ms
					  )
				)
				LIMIT 1
			),
			EXISTS(
				SELECT 1 FROM (
					SELECT DISTINCT account_ref, quota_key
					FROM account_quota_window_samples
					WHERE provider_id = 'agy'
					  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
					  AND quota_key IN ('rate_limit:gemini_week','rate_limit:claude_gpt_week')
				) ws
				WHERE NOT EXISTS (
					SELECT 1 FROM account_quota_detector_state ds
					WHERE ds.account_ref = ws.account_ref
					  AND ds.quota_key = ws.quota_key
				)
				LIMIT 1
			)`
	var (
		hasEvents, hasDetectors, hasSamples       int
		hasMislabeled5h, hasCrossWindowEvents     int
		hasMissedWeeklyRollover, hasMissingWeekly int
	)
	if err := store.db.QueryRowContext(ctx, query).Scan(
		&hasEvents,
		&hasDetectors,
		&hasSamples,
		&hasMislabeled5h,
		&hasCrossWindowEvents,
		&hasMissedWeeklyRollover,
		&hasMissingWeekly,
	); err != nil {
		return false, fmt.Errorf("检查旧版 AGY 额度历史失败: %w", err)
	}
	return hasEvents != 0 ||
		hasDetectors != 0 ||
		hasSamples != 0 ||
		hasMislabeled5h != 0 ||
		hasCrossWindowEvents != 0 ||
		hasMissedWeeklyRollover != 0 ||
		hasMissingWeekly != 0, nil
}

type agyEventGroupKey struct {
	accountRef     string
	quotaKey       string
	occurredAtMS   int64
	eventKind      string
	classification string
}

type agyMergedResetEvent struct {
	key                       agyEventGroupKey
	windowLabel               string
	windowMinutes             int64
	cause                     string
	previousRemainingPct      *float64
	currentRemainingPct       *float64
	previousExpectedResetAtMS int64
	exhaustedAtMS             *int64
	detectedAtMS              int64
	earlyDurationMS           int64
	createdAtMS               int64
}

func consolidateLegacyAgyResetEvents(ctx context.Context, tx *sql.Tx) error {
	existingQuery := `
		SELECT account_ref, quota_key, occurred_at_ms, event_kind, classification
		FROM account_quota_reset_events
		WHERE provider_id = 'agy'
		  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
		  AND quota_key IN ` + canonicalAgyQuotaKeysSQL + `
		  AND NOT (
			quota_key IN ('rate_limit:gemini_5h','rate_limit:claude_gpt_5h')
			AND event_kind = 'replenishment'
			AND previous_expected_reset_at_ms > occurred_at_ms + 360 * 60 * 1000
		  )`
	existingRows, err := tx.QueryContext(ctx, existingQuery)
	if err != nil {
		return fmt.Errorf("读取既有 AGY 归并重置事件失败: %w", err)
	}
	existing := make(map[agyEventGroupKey]struct{})
	for existingRows.Next() {
		var key agyEventGroupKey
		if err := existingRows.Scan(
			&key.accountRef,
			&key.quotaKey,
			&key.occurredAtMS,
			&key.eventKind,
			&key.classification,
		); err != nil {
			_ = existingRows.Close()
			return fmt.Errorf("解析既有 AGY 归并重置事件失败: %w", err)
		}
		existing[key] = struct{}{}
	}
	if err := existingRows.Err(); err != nil {
		_ = existingRows.Close()
		return fmt.Errorf("遍历既有 AGY 归并重置事件失败: %w", err)
	}
	if err := existingRows.Close(); err != nil {
		return fmt.Errorf("关闭既有 AGY 归并重置事件游标失败: %w", err)
	}

	legacyQuery := `
		SELECT account_ref, quota_key, window_minutes, event_kind, classification, cause,
		       previous_remaining_pct, current_remaining_pct, previous_expected_reset_at_ms,
		       exhausted_at_ms, occurred_at_ms, detected_at_ms, early_duration_ms, created_at_ms
		FROM account_quota_reset_events
		WHERE provider_id = 'agy'
		  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
		  AND (
			quota_key NOT IN ` + canonicalAgyQuotaKeysSQL + `
			OR (
				quota_key IN ('rate_limit:gemini_5h','rate_limit:claude_gpt_5h')
				AND event_kind = 'replenishment'
				AND previous_expected_reset_at_ms > occurred_at_ms + 360 * 60 * 1000
			)
		  )
		ORDER BY occurred_at_ms ASC, event_id ASC`
	rows, err := tx.QueryContext(ctx, legacyQuery)
	if err != nil {
		return fmt.Errorf("读取旧版 AGY 重置事件失败: %w", err)
	}
	type rawEventRow struct {
		accountRef, quotaKey, eventKind, classification, cause string
		windowMinutes, prevResetAtMS                           int64
		occurredAtMS, detectedAtMS, earlyDurationMS            int64
		createdAtMS                                            int64
		prevPct, curPct                                        sql.NullFloat64
		exhaustedAt                                            sql.NullInt64
	}
	rawRows := make([]rawEventRow, 0, 64)
	for rows.Next() {
		var r rawEventRow
		if err := rows.Scan(
			&r.accountRef,
			&r.quotaKey,
			&r.windowMinutes,
			&r.eventKind,
			&r.classification,
			&r.cause,
			&r.prevPct,
			&r.curPct,
			&r.prevResetAtMS,
			&r.exhaustedAt,
			&r.occurredAtMS,
			&r.detectedAtMS,
			&r.earlyDurationMS,
			&r.createdAtMS,
		); err != nil {
			_ = rows.Close()
			return fmt.Errorf("解析旧版 AGY 重置事件失败: %w", err)
		}
		rawRows = append(rawRows, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("遍历旧版 AGY 重置事件失败: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("关闭旧版 AGY 重置事件游标失败: %w", err)
	}

	mergedMap := make(map[agyEventGroupKey]*agyMergedResetEvent)
	order := make([]agyEventGroupKey, 0, len(rawRows))
	for _, r := range rawRows {
		effectiveMinutes := r.windowMinutes
		if r.eventKind == usagecore.QuotaResetKindReplenishment &&
			r.windowMinutes <= agy.QuotaWeeklyThresholdMinutes &&
			r.prevResetAtMS > r.occurredAtMS+agy.QuotaWeeklyThresholdMinutes*60*1000 {
			poolKey, _ := agy.ResolveQuotaPool(r.quotaKey)
			weekQuotaKey, _, _, _ := agy.CanonicalQuotaBucketForWindow(poolKey, agy.QuotaWindowWeekKey)
			var stillRunning int
			err := tx.QueryRowContext(ctx, `
				SELECT EXISTS(
					SELECT 1 FROM account_quota_window_samples
					WHERE provider_id = 'agy'
					  AND account_ref = ?
					  AND quota_key = ?
					  AND expected_reset_at_ms = ?
					  AND captured_at_ms > ?
					  AND remaining_pct < 99.5
					LIMIT 1
				)`,
				r.accountRef,
				weekQuotaKey,
				r.prevResetAtMS,
				r.occurredAtMS,
			).Scan(&stillRunning)
			if err != nil {
				return fmt.Errorf("核对跨窗口 AGY 重置事件失败: %w", err)
			}
			if stillRunning != 0 {
				// False cross-window blip: the underlying weekly window stayed consumed afterward.
				continue
			}
			effectiveMinutes = agy.QuotaWindowWeekMinutes
		}

		canonicalKey, canonicalLabel, canonicalMinutes := agy.CanonicalQuotaBucket(r.quotaKey, effectiveMinutes)
		groupKey := agyEventGroupKey{
			accountRef:     r.accountRef,
			quotaKey:       canonicalKey,
			occurredAtMS:   r.occurredAtMS,
			eventKind:      r.eventKind,
			classification: r.classification,
		}
		if _, alreadyExists := existing[groupKey]; alreadyExists {
			continue
		}
		item := mergedMap[groupKey]
		if item == nil {
			item = &agyMergedResetEvent{
				key:                       groupKey,
				windowLabel:               canonicalLabel,
				windowMinutes:             canonicalMinutes,
				cause:                     r.cause,
				previousExpectedResetAtMS: r.prevResetAtMS,
				detectedAtMS:              r.detectedAtMS,
				earlyDurationMS:           r.earlyDurationMS,
				createdAtMS:               r.createdAtMS,
			}
			if r.prevPct.Valid {
				v := r.prevPct.Float64
				item.previousRemainingPct = &v
			}
			if r.curPct.Valid {
				v := r.curPct.Float64
				item.currentRemainingPct = &v
			}
			if r.exhaustedAt.Valid {
				v := r.exhaustedAt.Int64
				item.exhaustedAtMS = &v
			}
			mergedMap[groupKey] = item
			order = append(order, groupKey)
			continue
		}
		if strings.TrimSpace(item.cause) == "" && strings.TrimSpace(r.cause) != "" {
			item.cause = r.cause
		}
		if r.prevPct.Valid && (item.previousRemainingPct == nil || r.prevPct.Float64 < *item.previousRemainingPct) {
			v := r.prevPct.Float64
			item.previousRemainingPct = &v
		}
		if r.curPct.Valid && (item.currentRemainingPct == nil || r.curPct.Float64 < *item.currentRemainingPct) {
			v := r.curPct.Float64
			item.currentRemainingPct = &v
		}
		if r.prevResetAtMS > item.previousExpectedResetAtMS {
			item.previousExpectedResetAtMS = r.prevResetAtMS
		}
		if r.exhaustedAt.Valid && (item.exhaustedAtMS == nil || r.exhaustedAt.Int64 < *item.exhaustedAtMS) {
			v := r.exhaustedAt.Int64
			item.exhaustedAtMS = &v
		}
		if r.detectedAtMS > item.detectedAtMS {
			item.detectedAtMS = r.detectedAtMS
		}
		if r.earlyDurationMS > item.earlyDurationMS {
			item.earlyDurationMS = r.earlyDurationMS
		}
		if r.createdAtMS < item.createdAtMS {
			item.createdAtMS = r.createdAtMS
		}
	}

	deleteSQL := `
		DELETE FROM account_quota_reset_events
		WHERE provider_id = 'agy'
		  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
		  AND (
			quota_key NOT IN ` + canonicalAgyQuotaKeysSQL + `
			OR (
				quota_key IN ('rate_limit:gemini_5h','rate_limit:claude_gpt_5h')
				AND event_kind = 'replenishment'
				AND previous_expected_reset_at_ms > occurred_at_ms + 360 * 60 * 1000
			)
		  )`
	if _, err := tx.ExecContext(ctx, deleteSQL); err != nil {
		return fmt.Errorf("清理旧版 AGY 重置事件失败: %w", err)
	}

	if len(order) > 0 {
		const insertSQL = `
			INSERT INTO account_quota_reset_events (
				event_key, account_ref, provider_id, quota_key, window_label,
				window_minutes, event_kind, classification, cause,
				previous_remaining_pct, current_remaining_pct,
				previous_expected_reset_at_ms, exhausted_at_ms,
				occurred_at_ms, detected_at_ms, early_duration_ms, created_at_ms
			) VALUES (?, ?, 'agy', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (event_key) DO NOTHING`
		prepared, err := tx.PrepareContext(ctx, insertSQL)
		if err != nil {
			return fmt.Errorf("准备 AGY 归并重置事件写入失败: %w", err)
		}
		defer func() { _ = prepared.Close() }()
		for _, key := range order {
			item := mergedMap[key]
			suffix := fmt.Sprintf("agy-pool-v1:%d:%s:%s", key.occurredAtMS, key.eventKind, key.classification)
			eventKey := agyMigratedEventKey(key.accountRef, key.quotaKey, suffix)
			if _, err := prepared.ExecContext(
				ctx,
				eventKey,
				key.accountRef,
				key.quotaKey,
				item.windowLabel,
				item.windowMinutes,
				key.eventKind,
				key.classification,
				item.cause,
				nullableFloat(item.previousRemainingPct),
				nullableFloat(item.currentRemainingPct),
				item.previousExpectedResetAtMS,
				nullableInt64(item.exhaustedAtMS),
				key.occurredAtMS,
				item.detectedAtMS,
				item.earlyDurationMS,
				item.createdAtMS,
			); err != nil {
				return fmt.Errorf("写入 AGY 归并重置事件失败: %w", err)
			}
		}
	}
	return nil
}

func backfillMissedAgyWeeklyResetEvents(ctx context.Context, tx *sql.Tx) error {
	const windowsQuery = `
		SELECT account_ref, quota_key, expected_reset_at_ms,
		       MIN(remaining_pct), MAX(captured_at_ms),
		       MIN(CASE WHEN remaining_pct <= 5.0 THEN captured_at_ms END)
		FROM account_quota_window_samples
		WHERE provider_id = 'agy'
		  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
		  AND quota_key IN ('rate_limit:gemini_week','rate_limit:claude_gpt_week')
		  AND expected_reset_at_ms > 0
		GROUP BY account_ref, quota_key, expected_reset_at_ms
		ORDER BY account_ref, quota_key, expected_reset_at_ms`
	rows, err := tx.QueryContext(ctx, windowsQuery)
	if err != nil {
		return fmt.Errorf("读取 AGY 周窗口汇总失败: %w", err)
	}
	type weeklyWindowRow struct {
		accountRef, quotaKey string
		resetAtMS, lastCap   int64
		minPct               sql.NullFloat64
		exhaustedAt          sql.NullInt64
	}
	candidates := make([]weeklyWindowRow, 0, 16)
	for rows.Next() {
		var w weeklyWindowRow
		if err := rows.Scan(
			&w.accountRef,
			&w.quotaKey,
			&w.resetAtMS,
			&w.minPct,
			&w.lastCap,
			&w.exhaustedAt,
		); err != nil {
			_ = rows.Close()
			return fmt.Errorf("解析 AGY 周窗口汇总失败: %w", err)
		}
		candidates = append(candidates, w)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("遍历 AGY 周窗口汇总失败: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("关闭 AGY 周窗口汇总游标失败: %w", err)
	}

	const insertSQL = `
		INSERT INTO account_quota_reset_events (
			event_key, account_ref, provider_id, quota_key, window_label,
			window_minutes, event_kind, classification, cause,
			previous_remaining_pct, current_remaining_pct,
			previous_expected_reset_at_ms, exhausted_at_ms,
			occurred_at_ms, detected_at_ms, early_duration_ms, created_at_ms
		) VALUES (?, ?, 'agy', ?, ?, ?, ?, 'natural', 'scheduled', ?, ?, ?, ?, ?, ?, 0, ?)
		ON CONFLICT (event_key) DO NOTHING`
	for _, w := range candidates {
		if !w.minPct.Valid || w.minPct.Float64 >= usagecore.QuotaReplenishedThresholdPct {
			continue
		}
		if usagecore.IsPhantomSample(w.lastCap, w.resetAtMS, agy.QuotaWindowWeekMinutes) {
			continue
		}
		var exists int
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM account_quota_reset_events
				WHERE provider_id = 'agy'
				  AND account_ref = ?
				  AND quota_key = ?
				  AND (
					ABS(occurred_at_ms - ?) <= 12 * 3600 * 1000
					OR previous_expected_reset_at_ms = ?
				  )
				LIMIT 1
			)`,
			w.accountRef,
			w.quotaKey,
			w.resetAtMS,
			w.resetAtMS,
		).Scan(&exists); err != nil {
			return fmt.Errorf("检查 AGY 周重置事件去重失败: %w", err)
		}
		if exists != 0 {
			continue
		}

		poolKey, _ := agy.ResolveQuotaPool(w.quotaKey)
		h5QuotaKey, _, _, _ := agy.CanonicalQuotaBucketForWindow(poolKey, agy.QuotaWindow5hKey)
		var (
			afterKey string
			afterCap int64
			afterPct sql.NullFloat64
		)
		err := tx.QueryRowContext(ctx, `
			SELECT quota_key, captured_at_ms, remaining_pct
			FROM account_quota_window_samples
			WHERE provider_id = 'agy'
			  AND account_ref = ?
			  AND quota_key IN (?, ?)
			  AND captured_at_ms >= ?
			  AND (expected_reset_at_ms != ? OR remaining_pct >= 99.5)
			ORDER BY captured_at_ms ASC
			LIMIT 1`,
			w.accountRef,
			h5QuotaKey,
			w.quotaKey,
			w.resetAtMS-usagecore.QuotaResetToleranceMS,
			w.resetAtMS,
		).Scan(&afterKey, &afterCap, &afterPct)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return fmt.Errorf("查询 AGY 周重置后样本失败: %w", err)
		}

		var prevPct sql.NullFloat64
		if err := tx.QueryRowContext(ctx, `
			SELECT remaining_pct
			FROM account_quota_window_samples
			WHERE provider_id = 'agy'
			  AND account_ref = ?
			  AND quota_key = ?
			  AND expected_reset_at_ms = ?
			  AND captured_at_ms = ?
			LIMIT 1`,
			w.accountRef,
			w.quotaKey,
			w.resetAtMS,
			w.lastCap,
		).Scan(&prevPct); err != nil && err != sql.ErrNoRows {
			return fmt.Errorf("查询 AGY 周重置前余量失败: %w", err)
		}

		currentPct := 100.0
		if afterKey == w.quotaKey && afterPct.Valid {
			currentPct = afterPct.Float64
		}
		var prevPtr *float64
		if prevPct.Valid {
			v := prevPct.Float64
			prevPtr = &v
		}
		var exhaustedPtr *int64
		if w.exhaustedAt.Valid {
			v := w.exhaustedAt.Int64
			exhaustedPtr = &v
		}
		_, windowLabel, windowMinutes := agy.CanonicalQuotaBucket(w.quotaKey, agy.QuotaWindowWeekMinutes)
		eventKey := agyMigratedEventKey(w.accountRef, w.quotaKey, fmt.Sprintf("week-backfill-v1:%d", w.resetAtMS))
		if _, err := tx.ExecContext(
			ctx,
			insertSQL,
			eventKey,
			w.accountRef,
			w.quotaKey,
			windowLabel,
			windowMinutes,
			usagecore.QuotaResetKindCycleRollover,
			nullableFloat(prevPtr),
			currentPct,
			w.resetAtMS,
			nullableInt64(exhaustedPtr),
			w.resetAtMS,
			afterCap,
			afterCap,
		); err != nil {
			return fmt.Errorf("回填 AGY 周重置事件失败: %w", err)
		}
	}
	return nil
}

type agyDetectorGroupKey struct {
	accountRef string
	quotaKey   string
}

type agyMergedDetectorState struct {
	accountRef            string
	quotaKey              string
	lastRemainingPct      *float64
	lastExpectedResetAtMS int64
	lastCapturedAtMS      int64
	isArmed               int64
	rearmGeneration       int64
	exhaustedAtMS         *int64
	updatedAtMS           int64
}

func consolidateLegacyAgyDetectorStates(ctx context.Context, tx *sql.Tx) error {
	query := `
		SELECT account_ref, quota_key, last_remaining_pct, last_expected_reset_at_ms,
		       last_captured_at_ms, is_armed, rearm_generation, exhausted_at_ms, updated_at_ms
		FROM account_quota_detector_state
		WHERE provider_id = 'agy'
		  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
		  AND quota_key NOT IN ` + canonicalAgyQuotaKeysSQL
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("读取旧版 AGY 检测基线失败: %w", err)
	}
	mergedMap := make(map[agyDetectorGroupKey]*agyMergedDetectorState)
	order := make([]agyDetectorGroupKey, 0, 8)
	for rows.Next() {
		var (
			accountRef, quotaKey                  string
			lastPct                               sql.NullFloat64
			lastResetAtMS, lastCapturedAtMS       int64
			isArmed, rearmGeneration, updatedAtMS int64
			exhaustedAt                           sql.NullInt64
		)
		if err := rows.Scan(
			&accountRef,
			&quotaKey,
			&lastPct,
			&lastResetAtMS,
			&lastCapturedAtMS,
			&isArmed,
			&rearmGeneration,
			&exhaustedAt,
			&updatedAtMS,
		); err != nil {
			_ = rows.Close()
			return fmt.Errorf("解析旧版 AGY 检测基线失败: %w", err)
		}
		windowMinutes := agy.QuotaWindow5hMinutes
		if lastResetAtMS > lastCapturedAtMS &&
			lastResetAtMS-lastCapturedAtMS > agy.QuotaWeeklyThresholdMinutes*60*1000 {
			windowMinutes = agy.QuotaWindowWeekMinutes
		}
		canonicalKey, _, _ := agy.CanonicalQuotaBucket(quotaKey, windowMinutes)
		groupKey := agyDetectorGroupKey{
			accountRef: accountRef,
			quotaKey:   canonicalKey,
		}
		current := mergedMap[groupKey]
		var pctPtr *float64
		if lastPct.Valid {
			v := lastPct.Float64
			pctPtr = &v
		}
		var exhaustedPtr *int64
		if exhaustedAt.Valid {
			v := exhaustedAt.Int64
			exhaustedPtr = &v
		}
		if current == nil || lastCapturedAtMS > current.lastCapturedAtMS {
			mergedMap[groupKey] = &agyMergedDetectorState{
				accountRef:            accountRef,
				quotaKey:              canonicalKey,
				lastRemainingPct:      pctPtr,
				lastExpectedResetAtMS: lastResetAtMS,
				lastCapturedAtMS:      lastCapturedAtMS,
				isArmed:               isArmed,
				rearmGeneration:       rearmGeneration,
				exhaustedAtMS:         exhaustedPtr,
				updatedAtMS:           updatedAtMS,
			}
			if current == nil {
				order = append(order, groupKey)
			}
			continue
		}
		if lastCapturedAtMS < current.lastCapturedAtMS {
			continue
		}
		// Same last_captured_at_ms tie-breaker: min remaining, max resetAt, OR armed,
		// max rearmGeneration, min non-nil exhaustedAt, max updatedAt.
		if pctPtr != nil && (current.lastRemainingPct == nil || *pctPtr < *current.lastRemainingPct) {
			current.lastRemainingPct = pctPtr
		}
		if lastResetAtMS > current.lastExpectedResetAtMS {
			current.lastExpectedResetAtMS = lastResetAtMS
		}
		if isArmed != 0 {
			current.isArmed = 1
		}
		if rearmGeneration > current.rearmGeneration {
			current.rearmGeneration = rearmGeneration
		}
		if exhaustedPtr != nil && (current.exhaustedAtMS == nil || *exhaustedPtr < *current.exhaustedAtMS) {
			current.exhaustedAtMS = exhaustedPtr
		}
		if updatedAtMS > current.updatedAtMS {
			current.updatedAtMS = updatedAtMS
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("遍历旧版 AGY 检测基线失败: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("关闭旧版 AGY 检测基线游标失败: %w", err)
	}

	if len(order) > 0 {
		const upsertSQL = `
			INSERT INTO account_quota_detector_state (
				account_ref, quota_key, provider_id, last_remaining_pct,
				last_expected_reset_at_ms, last_captured_at_ms, is_armed,
				rearm_generation, exhausted_at_ms, updated_at_ms
			) VALUES (?, ?, 'agy', ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (account_ref, quota_key) DO UPDATE SET
				provider_id = excluded.provider_id,
				last_remaining_pct = excluded.last_remaining_pct,
				last_expected_reset_at_ms = excluded.last_expected_reset_at_ms,
				last_captured_at_ms = excluded.last_captured_at_ms,
				is_armed = excluded.is_armed,
				rearm_generation = excluded.rearm_generation,
				exhausted_at_ms = excluded.exhausted_at_ms,
				updated_at_ms = excluded.updated_at_ms
			WHERE excluded.last_captured_at_ms > account_quota_detector_state.last_captured_at_ms`
		prepared, err := tx.PrepareContext(ctx, upsertSQL)
		if err != nil {
			return fmt.Errorf("准备 AGY 检测基线归并写入失败: %w", err)
		}
		defer func() { _ = prepared.Close() }()
		for _, key := range order {
			item := mergedMap[key]
			if _, err := prepared.ExecContext(
				ctx,
				item.accountRef,
				item.quotaKey,
				nullableFloat(item.lastRemainingPct),
				item.lastExpectedResetAtMS,
				item.lastCapturedAtMS,
				item.isArmed,
				item.rearmGeneration,
				nullableInt64(item.exhaustedAtMS),
				item.updatedAtMS,
			); err != nil {
				return fmt.Errorf("写入 AGY 检测基线归并失败: %w", err)
			}
		}
	}

	deleteSQL := `
		DELETE FROM account_quota_detector_state
		WHERE provider_id = 'agy'
		  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
		  AND quota_key NOT IN ` + canonicalAgyQuotaKeysSQL
	if _, err := tx.ExecContext(ctx, deleteSQL); err != nil {
		return fmt.Errorf("清理旧版 AGY 检测基线失败: %w", err)
	}
	return nil
}

func seedMissingAgyWeeklyDetectorStates(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT ws.account_ref, ws.quota_key
		FROM account_quota_window_samples ws
		WHERE ws.provider_id = 'agy'
		  AND ws.account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
		  AND ws.quota_key IN ('rate_limit:gemini_week','rate_limit:claude_gpt_week')
		  AND NOT EXISTS (
			SELECT 1 FROM account_quota_detector_state ds
			WHERE ds.account_ref = ws.account_ref
			  AND ds.quota_key = ws.quota_key
		  )`)
	if err != nil {
		return fmt.Errorf("查询缺失的 AGY 周检测基线失败: %w", err)
	}
	targets := make([]agyDetectorGroupKey, 0, 4)
	for rows.Next() {
		var t agyDetectorGroupKey
		if err := rows.Scan(&t.accountRef, &t.quotaKey); err != nil {
			_ = rows.Close()
			return fmt.Errorf("解析缺失的 AGY 周检测基线失败: %w", err)
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("遍历缺失的 AGY 周检测基线失败: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("关闭缺失的 AGY 周检测基线游标失败: %w", err)
	}

	for _, t := range targets {
		var (
			lastPct                  sql.NullFloat64
			lastResetAt, lastCapMS   int64
		)
		err := tx.QueryRowContext(ctx, `
			SELECT remaining_pct, expected_reset_at_ms, captured_at_ms
			FROM account_quota_window_samples
			WHERE provider_id = 'agy'
			  AND account_ref = ?
			  AND quota_key = ?
			ORDER BY captured_at_ms DESC
			LIMIT 1`,
			t.accountRef,
			t.quotaKey,
		).Scan(&lastPct, &lastResetAt, &lastCapMS)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return fmt.Errorf("读取 AGY 周检测基线种子失败: %w", err)
		}
		var exhaustedAt sql.NullInt64
		if lastResetAt > 0 {
			if err := tx.QueryRowContext(ctx, `
				SELECT MIN(captured_at_ms)
				FROM account_quota_window_samples
				WHERE provider_id = 'agy'
				  AND account_ref = ?
				  AND quota_key = ?
				  AND expected_reset_at_ms = ?
				  AND remaining_pct <= 5.0`,
				t.accountRef,
				t.quotaKey,
				lastResetAt,
			).Scan(&exhaustedAt); err != nil {
				return fmt.Errorf("查询 AGY 周耗尽时刻失败: %w", err)
			}
		}
		state := usagecore.QuotaDetectorState{
			LastExpectedResetAtMS: lastResetAt,
			LastCapturedAtMS:      lastCapMS,
		}
		if lastPct.Valid {
			v := lastPct.Float64
			state.LastRemainingPct = &v
			if v < 100 {
				state.IsArmed = true
				state.RearmGeneration = 1
			}
		}
		if exhaustedAt.Valid {
			v := exhaustedAt.Int64
			state.ExhaustedAtMS = &v
		}
		if err := upsertQuotaDetectorState(ctx, tx, t.accountRef, agy.ProviderID, t.quotaKey, state); err != nil {
			return err
		}
	}
	return nil
}

func (store *Store) replayLatestAgyUsageSnapshots(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT account_ref, captured_at_ms, payload_json
		FROM account_usage_snapshots
		WHERE provider_id = 'agy'
		  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')`)
	if err != nil {
		return fmt.Errorf("读取 AGY 最新额度快照失败: %w", err)
	}
	type snapshotRow struct {
		accountRef   string
		capturedAtMS int64
		payload      string
	}
	snapshots := make([]snapshotRow, 0, 4)
	for rows.Next() {
		var s snapshotRow
		if err := rows.Scan(&s.accountRef, &s.capturedAtMS, &s.payload); err != nil {
			_ = rows.Close()
			return fmt.Errorf("解析 AGY 最新额度快照失败: %w", err)
		}
		snapshots = append(snapshots, s)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("遍历 AGY 最新额度快照失败: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("关闭 AGY 最新额度快照游标失败: %w", err)
	}

	const insertSampleSQL = `
		INSERT INTO account_quota_window_samples (
			account_ref, provider_id, quota_key, window_label, window_minutes,
			remaining_pct, expected_reset_at_ms, captured_at_ms, captured_bucket,
			plan_type, created_at_ms
		) VALUES (?, 'agy', ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (account_ref, quota_key, window_minutes, captured_bucket)
		DO NOTHING`
	for _, snap := range snapshots {
		if snap.capturedAtMS <= 0 || strings.TrimSpace(snap.payload) == "" {
			continue
		}
		observations := agyusage.BuildQuotaObservations([]byte(snap.payload), snap.capturedAtMS)
		capturedBucket := snap.capturedAtMS - snap.capturedAtMS%QuotaWindowSampleBucketMS
		for _, obs := range observations {
			sample := usagecore.QuotaWindowSample{
				QuotaKey:          obs.QuotaKey,
				WindowLabel:       obs.WindowLabel,
				WindowMinutes:     obs.WindowMinutes,
				RemainingPct:      obs.RemainingPct,
				ExpectedResetAtMS: obs.ExpectedResetAtMS,
				CapturedAtMS:      snap.capturedAtMS,
				PlanType:          obs.PlanType,
			}
			if err := store.advanceQuotaDetectorValues(ctx, tx, snap.accountRef, agy.ProviderID, sample); err != nil {
				return err
			}
			if sample.WindowMinutes <= 0 || sample.ExpectedResetAtMS <= 0 {
				continue
			}
			if _, err := tx.ExecContext(
				ctx,
				insertSampleSQL,
				snap.accountRef,
				sample.QuotaKey,
				sample.WindowLabel,
				sample.WindowMinutes,
				nullableFloat(sample.RemainingPct),
				sample.ExpectedResetAtMS,
				sample.CapturedAtMS,
				capturedBucket,
				sample.PlanType,
				sample.CapturedAtMS,
			); err != nil {
				return fmt.Errorf("回放 AGY 最新额度快照采样失败: %w", err)
			}
		}
	}
	return nil
}

func consolidateLegacyAgyWindowSamples(ctx context.Context, tx *sql.Tx) error {
	insertSQL := `
		WITH weekly_resets AS (
			SELECT DISTINCT
				account_ref,
				CASE
					WHEN lower(quota_key) LIKE '%claude%' OR lower(quota_key) LIKE '%gpt%' THEN 'claude_gpt'
					ELSE 'gemini'
				END AS pool,
				expected_reset_at_ms
			FROM account_quota_window_samples
			WHERE provider_id = 'agy'
			  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
			  AND expected_reset_at_ms > 0
			  AND (
				window_minutes > 360
				OR quota_key IN ('rate_limit:gemini_week','rate_limit:claude_gpt_week')
			  )
		),
		classified AS (
			SELECT
				s.account_ref,
				CASE
					WHEN lower(s.quota_key) LIKE '%claude%' OR lower(s.quota_key) LIKE '%gpt%' THEN 'claude_gpt'
					ELSE 'gemini'
				END AS pool,
				CASE
					WHEN s.window_minutes > 360 OR wr.expected_reset_at_ms IS NOT NULL THEN 'week'
					ELSE '5h'
				END AS win_key,
				s.remaining_pct,
				s.expected_reset_at_ms,
				s.captured_at_ms,
				s.captured_bucket,
				s.plan_type,
				s.created_at_ms
			FROM account_quota_window_samples s
			LEFT JOIN weekly_resets wr
			  ON wr.account_ref = s.account_ref
			 AND wr.pool = CASE
				WHEN lower(s.quota_key) LIKE '%claude%' OR lower(s.quota_key) LIKE '%gpt%' THEN 'claude_gpt'
				ELSE 'gemini'
			 END
			 AND wr.expected_reset_at_ms = s.expected_reset_at_ms
			WHERE s.provider_id = 'agy'
			  AND s.account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
			  AND (
				s.quota_key NOT IN ` + canonicalAgyQuotaKeysSQL + `
				OR (
					s.quota_key IN ('rate_limit:gemini_5h','rate_limit:claude_gpt_5h')
					AND wr.expected_reset_at_ms IS NOT NULL
				)
			  )
		)
		INSERT INTO account_quota_window_samples (
			account_ref, provider_id, quota_key, window_label, window_minutes,
			remaining_pct, expected_reset_at_ms, captured_at_ms, captured_bucket,
			plan_type, created_at_ms
		)
		SELECT
			account_ref,
			'agy',
			CASE
				WHEN pool = 'claude_gpt' AND win_key = 'week' THEN 'rate_limit:claude_gpt_week'
				WHEN pool = 'claude_gpt' THEN 'rate_limit:claude_gpt_5h'
				WHEN win_key = 'week' THEN 'rate_limit:gemini_week'
				ELSE 'rate_limit:gemini_5h'
			END AS canonical_quota_key,
			CASE
				WHEN pool = 'claude_gpt' AND win_key = 'week' THEN 'Claude & GPT 模型池 (Weekly)'
				WHEN pool = 'claude_gpt' THEN 'Claude & GPT 模型池 (5h)'
				WHEN win_key = 'week' THEN 'Gemini 模型池 (Weekly)'
				ELSE 'Gemini 模型池 (5h)'
			END AS canonical_window_label,
			CASE
				WHEN win_key = 'week' THEN 10080
				ELSE 300
			END AS canonical_window_minutes,
			MIN(remaining_pct),
			MAX(expected_reset_at_ms),
			MIN(captured_at_ms),
			captured_bucket,
			MAX(plan_type),
			MIN(created_at_ms)
		FROM classified
		GROUP BY account_ref, canonical_quota_key, canonical_window_minutes, captured_bucket
		ON CONFLICT (account_ref, quota_key, window_minutes, captured_bucket) DO NOTHING`
	if _, err := tx.ExecContext(ctx, insertSQL); err != nil {
		return fmt.Errorf("归并旧版 AGY 窗口采样失败: %w", err)
	}
	deleteSQL := `
		WITH weekly_resets AS (
			SELECT DISTINCT
				account_ref,
				CASE
					WHEN lower(quota_key) LIKE '%claude%' OR lower(quota_key) LIKE '%gpt%' THEN 'claude_gpt'
					ELSE 'gemini'
				END AS pool,
				expected_reset_at_ms
			FROM account_quota_window_samples
			WHERE provider_id = 'agy'
			  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
			  AND expected_reset_at_ms > 0
			  AND (
				window_minutes > 360
				OR quota_key IN ('rate_limit:gemini_week','rate_limit:claude_gpt_week')
			  )
		)
		DELETE FROM account_quota_window_samples
		WHERE provider_id = 'agy'
		  AND account_ref IN (SELECT account_ref FROM accounts WHERE provider_id = 'agy')
		  AND (
			quota_key NOT IN ` + canonicalAgyQuotaKeysSQL + `
			OR (
				quota_key IN ('rate_limit:gemini_5h','rate_limit:claude_gpt_5h')
				AND expected_reset_at_ms > 0
				AND EXISTS (
					SELECT 1 FROM weekly_resets wr
					WHERE wr.account_ref = account_quota_window_samples.account_ref
					  AND wr.pool = CASE
						WHEN account_quota_window_samples.quota_key = 'rate_limit:claude_gpt_5h' THEN 'claude_gpt'
						ELSE 'gemini'
					  END
					  AND wr.expected_reset_at_ms = account_quota_window_samples.expected_reset_at_ms
				)
			)
		  )`
	if _, err := tx.ExecContext(ctx, deleteSQL); err != nil {
		return fmt.Errorf("清理旧版 AGY 窗口采样失败: %w", err)
	}
	return nil
}

func agyMigratedEventKey(accountRef, quotaKey, suffix string) string {
	digest := sha256.Sum256([]byte(strings.Join(
		[]string{accountRef, agy.ProviderID, quotaKey, "migrated", suffix},
		":",
	)))
	return hex.EncodeToString(digest[:])[:32]
}

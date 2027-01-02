package main

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// of_usage_fast.go：面向 OpenFactory 终端工作台（侧栏迷你波形、账号卡 7 日波形、
// 用量交互看板）的极速只读用量聚合器。直接从 aih.db 既有小时级 rollup 表读取
// 真实聚合数据（<10ms，零写锁、零全量重扫），数据缺失时诚实返回空态而不造假数据。

type ofAccountUsageSeries struct {
	Provider    string
	AccountRef  string
	DailyFresh  []float64
	DailyTotal  []float64
	FreshTotal  int64
	CacheTotal  int64
	TotalTokens int64
	TodayFresh  int64
	TodayTotal  int64
	Calls       int64
	CostUSD     float64
}

type ofUsageProviderItem struct {
	Provider   string
	Calls      int64
	Fresh      int64
	Cache      int64
	Reasoning  int64
	Total      int64
	CostUSD    float64
	DailyFresh []float64
	DailyTotal []float64
}

type ofUsageModelItem struct {
	Provider string
	Model    string
	Calls    int64
	Fresh    int64
	Cache    int64
	Total    int64
	CostUSD  float64
}

type ofUsageProjectItem struct {
	Project string
	Calls   int64
	Fresh   int64
	Cache   int64
	Total   int64
	CostUSD float64
}

type ofUsageSessionItem struct {
	SessionID string
	Provider  string
	Model     string
	Project   string
	Calls     int64
	Fresh     int64
	Cache     int64
	Total     int64
	CostUSD   float64
	LastTS    int64
}

type ofFastUsageSnapshot struct {
	Days           int
	DayKeys        []string
	DailyFresh     []float64
	DailyCache     []float64
	DailyTotal     []float64
	PrevFresh      int64
	PrevTotal      int64
	TotalCalls     int64
	TotalFresh     int64
	TotalCache     int64
	TotalReasoning int64
	TotalTokens      int64
	TotalCostUSD     float64
	DistinctSessions int
	Hourly           [7][24]int64
	HourlyDayKeys  [7]string
	HasHourly      bool
	ByProvider     []ofUsageProviderItem
	ByAccount      map[string]ofAccountUsageSeries
	ByModel        []ofUsageModelItem
	ByProject      []ofUsageProjectItem
	TopSessions    []ofUsageSessionItem
	LatestHourMS   int64
	HasData        bool
	LoadedAt       time.Time
}

func ofLocalDayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// loadFastUsageSnapshot 读取最近 days 天（1 / 7 / 30）的真实小时级聚合数据。
// 同步收集上一周期对比、7×24 分时热力图、按账号 7 日序列、按 Provider / Model / Project / Session 分布。
func loadFastUsageSnapshot(ctx context.Context, aiHome string, days int, providerFilter, modelFilter string, now time.Time) ofFastUsageSnapshot {
	if days != 1 && days != 7 && days != 30 {
		days = 7
	}
	todayStart := ofLocalDayStart(now)
	snap := ofFastUsageSnapshot{
		Days:       days,
		DayKeys:    make([]string, days),
		DailyFresh: make([]float64, days),
		DailyCache: make([]float64, days),
		DailyTotal: make([]float64, days),
		ByAccount:  make(map[string]ofAccountUsageSeries),
		LoadedAt:   now,
	}
	dayIndex := make(map[string]int, days)
	for i := 0; i < days; i++ {
		d := todayStart.AddDate(0, 0, -(days-1)+i)
		key := d.Format("2006-01-02")
		snap.DayKeys[i] = key
		dayIndex[key] = i
	}
	hourDayIndex := make(map[string]int, 7)
	for i := 0; i < 7; i++ {
		d := todayStart.AddDate(0, 0, -(6 - i))
		key := d.Format("2006-01-02")
		snap.HourlyDayKeys[i] = key
		hourDayIndex[key] = i
	}

	if strings.TrimSpace(aiHome) == "" {
		return snap
	}
	dbPath, err := appstate.DatabasePath(aiHome)
	if err != nil {
		return snap
	}
	db, err := appstate.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return snap
	}
	defer db.Close()

	// 查询窗口覆盖：当前周期 + 上一对照周期 + 近 7 天分时热力图。
	currStart := todayStart.AddDate(0, 0, -(days - 1))
	prevStart := currStart.AddDate(0, 0, -days)
	hourStart := todayStart.AddDate(0, 0, -6)
	queryStart := prevStart
	if hourStart.Before(queryStart) {
		queryStart = hourStart
	}
	// 向前宽余 1 小时兼容时区整点对齐。
	minHourMS := queryStart.Add(-time.Hour).UnixMilli()
	currStartMS := currStart.UnixMilli()
	prevStartMS := prevStart.UnixMilli()
	todayStartMS := todayStart.UnixMilli()
	provNeedle := strings.ToLower(strings.TrimSpace(providerFilter))
	modelNeedle := strings.ToLower(strings.TrimSpace(modelFilter))

	// 1. 主小时聚合表：model_usage_rollup_hourly_model
	q := `SELECT hour_ms, provider, model, account_ref, calls,
		input_tokens, output_tokens, cache_read_input_tokens, cache_creation_input_tokens,
		reasoning_output_tokens, total_tokens, cost_usd
		FROM model_usage_rollup_hourly_model
		WHERE hour_ms >= ?`
	args := []any{minHourMS}
	if provNeedle != "" {
		q += " AND LOWER(provider) = ?"
		args = append(args, provNeedle)
	}
	if modelNeedle != "" {
		q += " AND LOWER(model) = ?"
		args = append(args, modelNeedle)
	}

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return snap
	}
	defer rows.Close()

	provMap := make(map[string]*ofUsageProviderItem)
	modelMap := make(map[string]*ofUsageModelItem)
	acctMap := make(map[string]*ofAccountUsageSeries)

	for rows.Next() {
		var hourMS, calls, inTok, outTok, cacheRead, cacheCreate, reasonTok, totalTok int64
		var provider, model, acctRef string
		var costUSD float64
		if scanErr := rows.Scan(
			&hourMS, &provider, &model, &acctRef, &calls,
			&inTok, &outTok, &cacheRead, &cacheCreate,
			&reasonTok, &totalTok, &costUSD,
		); scanErr != nil {
			continue
		}
		if hourMS > snap.LatestHourMS {
			snap.LatestHourMS = hourMS
		}
		t := time.UnixMilli(hourMS).In(now.Location())
		dayKey := t.Format("2006-01-02")
		cache := cacheRead + cacheCreate
		fresh := inTok + outTok
		if totalTok <= 0 {
			totalTok = fresh + cache + reasonTok
		}
		if fresh <= 0 && totalTok > cache {
			fresh = totalTok - cache
		}

		// 7×24 分时热力图（基于近 7 天真实小时桶）
		if hi, ok := hourDayIndex[dayKey]; ok && totalTok > 0 {
			hr := t.Hour()
			if hr >= 0 && hr < 24 {
				snap.Hourly[hi][hr] += fresh
				if fresh <= 0 {
					snap.Hourly[hi][hr] += totalTok
				}
				snap.HasHourly = true
			}
		}

		// 按账号 7 日波形序列（始终统计近 7 天，供账号卡片与侧栏复用）
		if hi, ok := hourDayIndex[dayKey]; ok && strings.TrimSpace(acctRef) != "" {
			key := strings.ToLower(strings.TrimSpace(provider)) + ":" + strings.TrimSpace(acctRef)
			entry := acctMap[key]
			if entry == nil {
				entry = &ofAccountUsageSeries{
					Provider:   strings.ToLower(strings.TrimSpace(provider)),
					AccountRef: strings.TrimSpace(acctRef),
					DailyFresh: make([]float64, 7),
					DailyTotal: make([]float64, 7),
				}
				acctMap[key] = entry
			}
			entry.DailyFresh[hi] += float64(fresh)
			entry.DailyTotal[hi] += float64(totalTok)
			entry.FreshTotal += fresh
			entry.CacheTotal += cache
			entry.TotalTokens += totalTok
			entry.Calls += calls
			entry.CostUSD += costUSD
			if hourMS >= todayStartMS {
				entry.TodayFresh += fresh
				entry.TodayTotal += totalTok
			}
		}

		// 上一对比周期
		if hourMS >= prevStartMS && hourMS < currStartMS {
			snap.PrevFresh += fresh
			snap.PrevTotal += totalTok
			continue
		}

		// 当前周期
		idx, inRange := dayIndex[dayKey]
		if !inRange {
			continue
		}
		snap.HasData = true
		snap.TotalCalls += calls
		snap.TotalFresh += fresh
		snap.TotalCache += cache
		snap.TotalReasoning += reasonTok
		snap.TotalTokens += totalTok
		snap.TotalCostUSD += costUSD
		snap.DailyFresh[idx] += float64(fresh)
		snap.DailyCache[idx] += float64(cache)
		snap.DailyTotal[idx] += float64(totalTok)

		pKey := strings.ToLower(strings.TrimSpace(provider))
		if pKey == "" {
			pKey = "unknown"
		}
		pi := provMap[pKey]
		if pi == nil {
			pi = &ofUsageProviderItem{
				Provider:   pKey,
				DailyFresh: make([]float64, days),
				DailyTotal: make([]float64, days),
			}
			provMap[pKey] = pi
		}
		pi.Calls += calls
		pi.Fresh += fresh
		pi.Cache += cache
		pi.Reasoning += reasonTok
		pi.Total += totalTok
		pi.CostUSD += costUSD
		pi.DailyFresh[idx] += float64(fresh)
		pi.DailyTotal[idx] += float64(totalTok)

		mName := strings.TrimSpace(model)
		if mName == "" {
			mName = "unknown"
		}
		mKey := pKey + "\x00" + mName
		mi := modelMap[mKey]
		if mi == nil {
			mi = &ofUsageModelItem{Provider: pKey, Model: mName}
			modelMap[mKey] = mi
		}
		mi.Calls += calls
		mi.Fresh += fresh
		mi.Cache += cache
		mi.Total += totalTok
		mi.CostUSD += costUSD
	}

	for key, v := range acctMap {
		snap.ByAccount[key] = *v
		if _, exists := snap.ByAccount[v.AccountRef]; !exists {
			snap.ByAccount[v.AccountRef] = *v
		}
	}
	for _, v := range provMap {
		snap.ByProvider = append(snap.ByProvider, *v)
	}
	sort.Slice(snap.ByProvider, func(i, j int) bool {
		if snap.ByProvider[i].Total != snap.ByProvider[j].Total {
			return snap.ByProvider[i].Total > snap.ByProvider[j].Total
		}
		return snap.ByProvider[i].Provider < snap.ByProvider[j].Provider
	})
	for _, v := range modelMap {
		snap.ByModel = append(snap.ByModel, *v)
	}
	sort.Slice(snap.ByModel, func(i, j int) bool {
		if snap.ByModel[i].Total != snap.ByModel[j].Total {
			return snap.ByModel[i].Total > snap.ByModel[j].Total
		}
		return snap.ByModel[i].Model < snap.ByModel[j].Model
	})

	// 2. 会话与项目聚合表：model_usage_rollup_hourly_session
	sq := `SELECT session_id, provider, model, max_project, max_cwd, calls,
		input_tokens, output_tokens, cache_read_input_tokens, cache_creation_input_tokens,
		total_tokens, cost_usd, max_timestamp_ms
		FROM model_usage_rollup_hourly_session
		WHERE hour_ms >= ?`
	sArgs := []any{currStart.Add(-time.Hour).UnixMilli()}
	if provNeedle != "" {
		sq += " AND LOWER(provider) = ?"
		sArgs = append(sArgs, provNeedle)
	}
	if modelNeedle != "" {
		sq += " AND LOWER(model) = ?"
		sArgs = append(sArgs, modelNeedle)
	}
	if sRows, sErr := db.QueryContext(ctx, sq, sArgs...); sErr == nil {
		defer sRows.Close()
		projMap := make(map[string]*ofUsageProjectItem)
		sessMap := make(map[string]*ofUsageSessionItem)
		for sRows.Next() {
			var sid, provider, model, proj, cwd string
			var calls, inTok, outTok, cRead, cCreate, totTok, maxTS int64
			var costUSD float64
			if err := sRows.Scan(&sid, &provider, &model, &proj, &cwd, &calls, &inTok, &outTok, &cRead, &cCreate, &totTok, &costUSD, &maxTS); err != nil {
				continue
			}
			t := time.UnixMilli(maxTS).In(now.Location())
			if maxTS > 0 {
				if _, ok := dayIndex[t.Format("2006-01-02")]; !ok {
					continue
				}
			}
			fresh := inTok + outTok
			cache := cRead + cCreate
			if totTok <= 0 {
				totTok = fresh + cache
			}
			pName := strings.TrimSpace(proj)
			if pName == "" && strings.TrimSpace(cwd) != "" {
				pName = filepath.Base(strings.TrimSpace(cwd))
			}
			if pName == "" || pName == "." || pName == "/" {
				pName = "未标注项目"
			}
			pi := projMap[pName]
			if pi == nil {
				pi = &ofUsageProjectItem{Project: pName}
				projMap[pName] = pi
			}
			pi.Calls += calls
			pi.Fresh += fresh
			pi.Cache += cache
			pi.Total += totTok
			pi.CostUSD += costUSD

			if strings.TrimSpace(sid) != "" {
				sKey := strings.ToLower(strings.TrimSpace(provider)) + ":" + sid
				si := sessMap[sKey]
				if si == nil {
					si = &ofUsageSessionItem{
						SessionID: sid,
						Provider:  strings.ToLower(strings.TrimSpace(provider)),
						Model:     strings.TrimSpace(model),
						Project:   pName,
					}
					sessMap[sKey] = si
				}
				si.Calls += calls
				si.Fresh += fresh
				si.Cache += cache
				si.Total += totTok
				si.CostUSD += costUSD
				if maxTS > si.LastTS {
					si.LastTS = maxTS
					if strings.TrimSpace(model) != "" {
						si.Model = strings.TrimSpace(model)
					}
				}
			}
		}
		for _, v := range projMap {
			snap.ByProject = append(snap.ByProject, *v)
		}
		sort.Slice(snap.ByProject, func(i, j int) bool {
			return snap.ByProject[i].Total > snap.ByProject[j].Total
		})
		snap.DistinctSessions = len(sessMap)
		for _, v := range sessMap {
			snap.TopSessions = append(snap.TopSessions, *v)
		}
		sort.Slice(snap.TopSessions, func(i, j int) bool {
			return snap.TopSessions[i].Total > snap.TopSessions[j].Total
		})
		if len(snap.TopSessions) > 40 {
			snap.TopSessions = snap.TopSessions[:40]
		}
	}
	return snap
}

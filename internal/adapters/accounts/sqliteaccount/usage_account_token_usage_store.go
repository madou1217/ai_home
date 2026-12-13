package sqliteaccount

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
)

// QueryAccountTokenUsage 读取单账号的 token 事实，并按 day/week/month/total 聚合。
//
// 账号页不区分会话，完整 UTC 日可以复用账本的事务内汇总。按本地窗口切分的日子
// 仍取明细；两种来源都交给 core/usageledger 做窗口判断、模型归并和排序。
//
// to 同时是窗口锚点：调用方用 to 表达「截至此刻的今天/本周/本月」，
// 这样回看历史日期时也能得到那一天的日/周/月，而不是永远按当前时间切。
//
// tzOffsetMinutes 是调用方的本地偏移（本地时间 = UTC + 偏移），窗口按该偏移下的
// 日历切分；账本仍是 UTC 毫秒，偏移只影响边界换算。越界偏移返回 ErrInvalidQuery。
func (store *Store) QueryAccountTokenUsage(
	ctx context.Context,
	query usageledger.Query,
	tzOffsetMinutes int,
) (usageledger.AccountTokenUsage, error) {
	// 这是按账号的端点：没有 AccountRef 就会把整库用量算进一个账号，
	// 宁可报无效查询也不返回看起来合理的错数。
	if store == nil || store.db == nil || ctx == nil || !query.AccountRef.IsValid() {
		return usageledger.AccountTokenUsage{}, usageledger.ErrInvalidQuery
	}
	if err := query.Validate(); err != nil {
		return usageledger.AccountTokenUsage{}, err
	}
	windows, err := usageledger.ResolveAccountTokenUsageWindows(query.To, tzOffsetMinutes)
	if err != nil {
		return usageledger.AccountTokenUsage{}, err
	}
	records, err := store.accountLedgerRecords(ctx, query, windows)
	if err != nil {
		return usageledger.AccountTokenUsage{}, err
	}
	// Native Direct 会话只在本地 transcript 里，网关账本没有它的行；扫描器已按
	// provider hook 的会话归属给这些行补了 account_ref，这里并入同一份聚合。
	native, err := store.readScannedAccountUsageRecords(ctx, query)
	if err != nil {
		return usageledger.AccountTokenUsage{}, err
	}
	if len(native) > 0 {
		records = append(records, native...)
	}
	return usageledger.AggregateAccountTokenUsage(records, query, windows), nil
}

// accountLedgerRecords 在同一条 SQL 中读取互斥区间，避免跨查询遇到并发记账导致重复或漏计。
func (store *Store) accountLedgerRecords(ctx context.Context, query usageledger.Query, windows usageledger.AccountTokenUsageWindows) ([]usageledger.Record, error) {
	// OpenReadOnly 不保证旧库已初始化汇总表或维护触发器。
	if !store.ledgerDailyReady {
		return store.readUsageRecords(ctx, query)
	}
	// 明细只存非负整数毫秒；左端向上取整，右端保留原闭区间语义。
	from := max(int64(0), query.From.UnixMilli())
	if time.UnixMilli(from).Before(query.From) {
		from++
	}
	to := query.To.UnixMilli()
	if from > to {
		return nil, nil
	}
	cuts := []int64{windows.DayStart.UnixMilli(), windows.WeekStart.UnixMilli(), windows.MonthStart.UnixMilli()}
	slices.Sort(cuts)
	var parts []string
	var args []any
	add := func(lo, hi int64, daily bool) {
		if lo > hi {
			return
		}
		stmt, values := usageRecordSelect(query, lo, hi, daily)
		parts = append(parts, stmt)
		args = append(args, values...)
	}
	for _, end := range append(cuts, to+1) {
		if end <= from {
			continue
		}
		first, last := fullDayWindow(from, end-1)
		if first < last {
			add(from, first-1, false)
			add(first, last-1, true)
			add(last, end-1, false)
		} else {
			add(from, end-1, false)
		}
		from = end
	}
	return store.queryUsageRecords(ctx, strings.Join(parts, " UNION ALL "), args...)
}

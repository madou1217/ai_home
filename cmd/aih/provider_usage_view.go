package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	usagecore "github.com/madou1217/ai_home/core/accountusage"
	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
)

// provider_usage_view.go：aih <provider> usage 的 OpenFactory 视图（仅彩色 TTY）。
// 同一账号里剩余比例、窗口、重置时间都相同的模型合并成一行（厂商符号 + 模型族 + 细线额度条），
// 模型名放在下方暗色小字；没有快照或读取失败的账号收进一张「暂无额度快照」卡片。

// providerUsageItem 是一次全量扫描里单个账号的结果。
type providerUsageItem struct {
	account     managementapi.AccountView
	displayName string
	result      managementapi.UsageResult
	ok          bool
	cached      bool
	err         error
}

// usageGroup 是合并后的一行额度：同族、同剩余、同窗口、同重置时间。
type usageGroup struct {
	family string
	label  string
	models []string
	pct    float64
	known  bool
	window int64
	reset  time.Time
	credit bool
	bucket string
}

func (item providerUsageItem) identity() string {
	for _, v := range []string{item.account.DisplayName, item.displayName, item.account.Email} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return "未命名"
}

// groupUsageEntries 把快照条目按 (模型族, 剩余, 窗口, 重置) 合并；credits 只在没有窗口条目时展示。
func groupUsageEntries(entries []usagecore.Entry) []usageGroup {
	hasWindow := false
	for _, e := range entries {
		if e.Kind() != usagecore.KindCredits && usageEntryName(e) != "" {
			hasWindow = true
			break
		}
	}
	index := map[string]int{}
	groups := make([]usageGroup, 0, len(entries))
	for _, e := range entries {
		name := usageEntryName(e)
		credit := e.Kind() == usagecore.KindCredits || strings.EqualFold(name, "credits")
		if name == "" || (credit && hasWindow) {
			continue
		}
		bp, known := e.RemainingBasisPoints()
		family, model := usageFamilyOf(e, name)
		key := fmt.Sprintf("%s|%v|%d|%d|%d", family, known, bp, e.WindowSeconds(), e.ResetAt().Unix())
		if family == "" {
			key = "bucket:" + name
		}
		if at, ok := index[key]; ok {
			groups[at].models = append(groups[at].models, model)
			continue
		}
		label := name
		switch {
		case family != "":
			label = ofBrandOf(family).name
		case credit:
			label = "Credits"
		case e.WindowSeconds() > 0:
			label = usageWindowName(e.WindowSeconds()) + "窗口"
		}
		g := usageGroup{
			family: family,
			label:  label,
			pct:    float64(bp) / 100,
			known:  known,
			window: e.WindowSeconds(),
			reset:  e.ResetAt(),
			credit: credit,
			bucket: name,
		}
		if family != "" {
			g.bucket = ""
		}
		if family != "" {
			g.models = []string{model}
		}
		index[key] = len(groups)
		groups = append(groups, g)
	}
	return groups
}

func usageEntryName(e usagecore.Entry) string {
	if b := strings.TrimSpace(e.Bucket()); b != "" {
		return b
	}
	if id := strings.TrimSpace(e.LimitID()); id != "" {
		return id
	}
	return strings.TrimSpace(e.LimitName())
}

// usageFamilyOf 识别模型族（claude-opus-… → claude）；识别不了的返回空，按桶名单独成行。
func usageFamilyOf(e usagecore.Entry, name string) (string, string) {
	head, rest, found := strings.Cut(strings.ToLower(name), "-")
	if !found && e.Scope() != usagecore.ScopeModelFamily {
		return "", name
	}
	switch head {
	case "claude", "gemini", "gpt", "grok", "kimi", "qwen", "deepseek", "glm", "o3", "o4":
	default:
		return "", name
	}
	brand := head
	switch head {
	case "gpt", "o3", "o4":
		brand = "codex"
	}
	if rest == "" {
		rest = name
	}
	return brand, rest
}

// usageWindowName：窗口长度的中文短名。
func usageWindowName(seconds int64) string {
	switch {
	case seconds <= 0:
		return ""
	case seconds%(7*86400) == 0 && seconds/(7*86400) == 1:
		return "每周"
	case seconds%86400 == 0 && seconds >= 28*86400 && seconds <= 31*86400:
		return "每月"
	case seconds%86400 == 0:
		return fmt.Sprintf("%d 天", seconds/86400)
	case seconds%3600 == 0:
		return fmt.Sprintf("%d 小时", seconds/3600)
	default:
		return fmt.Sprintf("%d 分钟", seconds/60)
	}
}

// usageUntil：重置时间的相对说明。
func usageUntil(at time.Time, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := at.Sub(now)
	switch {
	case d <= 0:
		return "已重置"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟后重置", int(d.Minutes())+1)
	case d < 48*time.Hour:
		return fmt.Sprintf("%d 小时后重置", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天后重置", int(d.Hours()/24))
	}
}

// usageAgo：快照时间的相对说明。
func usageAgo(at time.Time, now time.Time) string {
	if at.IsZero() {
		return "时间未知"
	}
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
}

// usageTidyError 去掉错误链里的 API 前缀，只留给人看的那句话。
func usageTidyError(err error) string {
	if err == nil {
		return "暂无快照"
	}
	msg := strings.TrimSpace(err.Error())
	if i := strings.LastIndex(msg, ": "); i >= 0 && i+2 < len(msg) {
		msg = msg[i+2:]
	}
	return msg
}

// usageGroupRows 渲染一组额度为卡片内的一到多行。
func usageGroupRows(p pickerPalette, g usageGroup, provider string, width int, now time.Time, expand bool) []string {
	family := g.family
	if family == "" {
		family = provider
	}
	sign := ofMark(p, family)
	labelW := 14
	if width < 64 {
		labelW = 10
	}
	countW := 12
	if width < 64 {
		countW = 0
	}
	resetW := 0
	switch {
	case width >= 90:
		resetW = 22
	case width >= 72:
		resetW = 12
	}
	pctW := 6
	// sign+空格 2，各列之间 2 空格：标签、数量、额度条、百分比、重置。
	meterW := width - 2 - (labelW + 2) - pctW - 2
	if countW > 0 {
		meterW -= countW + 2
	}
	if resetW > 0 {
		meterW -= resetW + 2
	}
	if meterW < 6 {
		meterW = 6
	}
	count := ""
	switch {
	case len(g.models) > 1:
		count = ofDimText(p, fmt.Sprintf("%d 个模型", len(g.models)))
	case len(g.models) == 1:
		count = ofDimText(p, g.models[0])
	case g.label != g.bucket && g.bucket != "":
		count = ofDimText(p, g.bucket)
	}
	meter := ofRaw(p, strings.Repeat("─", meterW), ofLineRGB(p))
	pct := ofLeft(ofDimText(p, "未知"), pctW)
	if g.known {
		from, to := ofHeat(g.pct, family)
		meter = ofMeter(p, g.pct, meterW, from, to)
		pct = ofLeft(usagePercent(p, g.pct), pctW)
	}
	line := sign + " " + ofPad(ofCut(ofBold(p, g.label), labelW), labelW) + "  "
	if countW > 0 {
		line += ofPad(ofCut(count, countW), countW) + "  "
	}
	line += meter + "  " + pct
	if resetW > 0 {
		info := usageUntil(g.reset, now)
		if w := usageWindowName(g.window); w != "" && len(g.models) > 0 && resetW >= 20 {
			if info != "" {
				info = w + " · " + info
			} else {
				info = w
			}
		}
		line += "  " + ofLeft(ofDimText(p, ofCut(info, resetW)), resetW)
	}
	rows := []string{line}
	reset := "重置：上游未提供"
	if !g.reset.IsZero() {
		reset = "↻ 重置 " + g.reset.In(now.Location()).Format("01-02 15:04 MST") + " · " + usageUntil(g.reset, now)
	}
	rows = append(rows, usageWrapNames(p, []string{reset}, width, "  ")...)
	if len(g.models) > 1 {
		names := strings.Join(g.models, " · ")
		indent := "  "
		if !expand {
			rows = append(rows, indent+ofDimText(p, ofCut(names, width-2)))
		} else {
			rows = append(rows, usageWrapNames(p, g.models, width-2, indent)...)
		}
	}
	return rows
}

// usageWrapNames 把模型名按宽度折成多行暗色小字（单账号详情用，不截断）。
func usageWrapNames(p pickerPalette, names []string, width int, indent string) []string {
	lines := terminalWrap(strings.Join(names, " · "), maxInt(1, width-ofSize(indent)))
	for i, line := range lines {
		lines[i] = indent + ofDimText(p, line)
	}
	return lines
}

func usageAccountTitle(p pickerPalette, item providerUsageItem) (string, string, ofTone) {
	snapshot := item.result.Snapshot()
	title := fmt.Sprintf("#%d  %s", item.account.CLIAccountID.Int64(), item.identity())
	if plan := snapshot.PlanType(); plan != "" {
		title += "  " + titleCase(plan)
	}
	tone := ofToneDim
	meta := ""
	if !item.account.Enabled {
		meta += ofDimText(p, "停用 · ")
	}
	if item.cached {
		meta += ofInk(p, "缓存快照 · ", ofWarn)
	}
	if min := snapshot.MinRemaining(); min.Known {
		pct := float64(min.BasisPoints) / 100
		meta += ofDimText(p, "剩余 ") + usagePercent(p, pct)
		if pct <= 10 && item.account.Enabled {
			tone = ofToneWarn
		}
	} else {
		meta += ofDimText(p, "剩余未知")
	}
	return title, meta, tone
}

// renderProviderUsageHUD 渲染全量账号额度页；非彩色 TTY 返回 false 交给纯文本输出。
func renderProviderUsageHUD(runtime commandRuntime, providerID string, items []providerUsageItem) bool {
	brand := ofBrandOf(providerID)
	h, ok := newCLIHUD(runtime, brand.name+" 额度", "")
	if !ok {
		return false
	}
	p := h.p
	now := time.Now()

	var ready, missing []providerUsageItem
	tight, healthy := 0, 0
	var tightest *providerUsageItem
	tightestPct := 101.0
	var latest time.Time
	for i := range items {
		item := items[i]
		if !item.ok {
			missing = append(missing, item)
			continue
		}
		ready = append(ready, item)
		snap := item.result.Snapshot()
		if snap.CapturedAt().After(latest) {
			latest = snap.CapturedAt()
		}
		if min := snap.MinRemaining(); min.Known {
			pct := float64(min.BasisPoints) / 100
			if pct <= 25 {
				tight++
			} else {
				healthy++
			}
			if item.account.Enabled && pct < tightestPct {
				tightestPct = pct
				tightest = &items[i]
			}
		}
	}

	stats := []string{ofInk(p, "●", ofGood) + " " + fmt.Sprintf("%d 充足", healthy)}
	if tight > 0 {
		stats = append(stats, ofInk(p, "●", ofWarn)+" "+ofInk(p, fmt.Sprintf("%d 紧张", tight), ofWarn))
	}
	if len(missing) > 0 {
		stats = append(stats, ofInk(p, "●", ofDim)+" "+fmt.Sprintf("%d 无快照", len(missing)))
	}
	h.lines[0] = ofTopMark(brand.name+" 额度", strings.Join(stats, "   "))

	headline := ofInk(p, brand.sign, brand.color) + " " + ofBold(p, brand.name+" 额度")
	switch {
	case tightest != nil && tightestPct <= 25:
		headline += "  " + ofPill(p, fmt.Sprintf("#%d 仅剩 %s%%", tightest.account.CLIAccountID.Int64(), trimPct(tightestPct)), ofWarn)
	case len(ready) > 0:
		headline += "  " + ofPill(p, "全部充足", ofGood)
	}
	sub := fmt.Sprintf("%d 个账号", len(items))
	if len(missing) > 0 {
		sub += fmt.Sprintf(" · %d 个暂无快照", len(missing))
	}
	if !latest.IsZero() {
		sub += " · 快照 " + usageAgo(latest, now)
	}
	h.Lead(headline)
	h.Lead(ofDimText(p, sub))

	if len(items) == 0 {
		h.Section("账号", "")
		h.Row(ofDimText(p, "还没有 "+brand.name+" 账号"))
	}

	for _, item := range ready {
		title, meta, tone := usageAccountTitle(p, item)
		h.SectionTone(title, meta, tone)
		groups := groupUsageEntries(item.result.Snapshot().Entries())
		if len(groups) == 0 {
			h.Row(ofDimText(p, "快照里没有额度条目"))
			continue
		}
		for _, g := range groups {
			for _, row := range usageGroupRows(p, g, providerID, h.inner, now, false) {
				h.Row(row)
			}
		}
	}

	if len(missing) > 0 {
		h.Section(fmt.Sprintf("暂无额度快照, %d", len(missing)), "")
		idW := 0
		for _, item := range missing {
			idW = maxInt(idW, displayWidth(fmt.Sprintf("#%d", item.account.CLIAccountID.Int64())))
		}
		for _, item := range missing {
			left := ofInk(p, "○", ofDim) + " " + ofPad(ofBold(p, fmt.Sprintf("#%d", item.account.CLIAccountID.Int64())), idW) + "  " + item.identity()
			if !item.account.Enabled {
				left += "  " + ofDimText(p, "停用")
			}
			h.Row(ofEnds(left, ofDimText(p, usageTidyError(item.err)), h.inner))
		}
	}

	h.KeycapFooter([][2]string{
		{"aih " + providerID + " usage <id>", "账号详情"},
		{"--refresh", "刷新快照"},
		{"aih ls", "账号池"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderProviderAccountUsageHUD 渲染单账号额度详情：合并行 + 完整模型名 + 明细单位。
func renderProviderAccountUsageHUD(
	runtime commandRuntime,
	providerID string,
	account *managementapi.AccountView,
	result managementapi.UsageResult,
	document *managementapi.UsageDocument,
) bool {
	brand := ofBrandOf(providerID)
	snapshot := result.Snapshot()
	h, ok := newCLIHUD(runtime, brand.name+" 额度", "")
	if !ok {
		return false
	}
	p := h.p
	now := time.Now()
	item := providerUsageItem{result: result, ok: true}
	who := string(snapshot.AccountRef())
	if account != nil {
		item.account = *account
		who = fmt.Sprintf("#%d  %s", account.CLIAccountID.Int64(), item.identity())
	} else {
		item.account.Enabled = true
	}
	stale := ofInk(p, "●", ofGood) + " 快照新鲜"
	if result.Stale() {
		stale = ofInk(p, "●", ofWarn) + " " + ofInk(p, "快照过期", ofWarn)
	}
	h.lines[0] = ofTopMark(brand.name+" 额度", stale)

	headline := ofInk(p, brand.sign, brand.color) + " " + ofBold(p, who)
	if plan := snapshot.PlanType(); plan != "" {
		headline += "  " + ofPill(p, titleCase(plan), ofPink)
	}
	if min := snapshot.MinRemaining(); min.Known {
		pct := float64(min.BasisPoints) / 100
		tone := ofGood
		if pct <= 25 {
			tone = ofWarn
		}
		headline += "  " + ofPill(p, "最低剩余 "+trimPct(pct)+"%", tone)
	}
	h.Lead(headline)
	h.Lead(ofDimText(p, fmt.Sprintf("来源 %s · 快照 %s", snapshot.Source(), usageAgo(snapshot.CapturedAt(), now))))

	groups := groupUsageEntries(snapshot.Entries())
	captured := ""
	if at := snapshot.CapturedAt(); !at.IsZero() {
		captured = "快照于 " + at.Local().Format("01-02 15:04")
	}
	h.Section(fmt.Sprintf("额度, %d", len(groups)), ofDimText(p, captured))
	if len(groups) == 0 {
		h.Row(ofDimText(p, "快照里没有额度条目"))
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].known != groups[j].known {
			return groups[i].known
		}
		return groups[i].pct < groups[j].pct
	})
	for i, g := range groups {
		if i > 0 && len(groups[i-1].models) > 1 {
			h.Row("")
		}
		for _, row := range usageGroupRows(p, g, providerID, h.inner, now, true) {
			h.Row(row)
		}
	}

	if document != nil {
		if details := usageDocumentRows(p, *document, h.inner); len(details) > 0 {
			h.Section("计量明细", "")
			for _, row := range details {
				h.Row(row)
			}
		}
	}

	id := string(snapshot.AccountRef())
	if account != nil {
		id = fmt.Sprint(account.CLIAccountID.Int64())
	}
	h.KeycapFooter([][2]string{
		{"aih " + providerID + " usage " + id + " --refresh", "刷新"},
		{"aih " + providerID + " usage", "全部账号"},
		{"aih ls", "账号池"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// usagePercent：剩余百分比（低于 10% 保留一位小数），紧张时转暖色。
func usagePercent(p pickerPalette, v float64) string {
	text := trimPct(v) + "%"
	switch {
	case v <= 10:
		return ofInk(p, text, ofBad)
	case v <= 25:
		return ofInk(p, text, ofWarn)
	default:
		return ofBold(p, text)
	}
}

func trimPct(v float64) string {
	if v >= 10 {
		return fmt.Sprintf("%d", int(v))
	}
	s := fmt.Sprintf("%.1f", v)
	return strings.TrimSuffix(s, ".0")
}

// usageDocumentRows：完整快照里带计量单位的条目（剩余 / 总量 单位）。
func usageDocumentRows(p pickerPalette, document managementapi.UsageDocument, width int) []string {
	var payload struct {
		Entries []struct {
			Bucket         string   `json:"bucket"`
			RemainingPct   *float64 `json:"remainingPct"`
			TotalUnits     *float64 `json:"totalUnits"`
			RemainingUnits *float64 `json:"remainingUnits"`
			UnitType       string   `json:"unitType"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(document.Payload, &payload); err != nil {
		return nil
	}
	var rows []string
	for _, e := range payload.Entries {
		if e.Bucket == "" || (e.TotalUnits == nil && e.RemainingUnits == nil) {
			continue
		}
		unit := e.UnitType
		if unit == "" {
			unit = "credits"
		}
		amount := ofBold(p, formatUsageUnit(e.RemainingUnits)) + ofDimText(p, " / "+formatUsageUnit(e.TotalUnits)+" "+unit)
		right := ""
		if e.RemainingPct != nil {
			right = usagePercent(p, *e.RemainingPct)
		}
		rows = append(rows, ofEnds(ofPad(e.Bucket, 24)+"  "+amount, right, width))
	}
	return rows
}

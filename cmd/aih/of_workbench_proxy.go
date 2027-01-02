package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

// of_workbench_proxy.go：`aih proxy pool` 与 `aih proxy regions` 的 OpenFactory × 宋瓷全屏交互工作台。
// 支持按代理池/地区类型 Tab 筛选、/ 多词实时检索、左右双圆角详情卡、y 一键复制 `aih exec --proxy=...` 命令与 r 实时刷新。

func buildProxyPoolWorkbenchSpec(runtime commandRuntime, view *managementproxy.PoolPage) *ofWorkbenchSpec {
	poolLabels := make(map[string]string, len(view.Pools))
	tabs := []ofWorkbenchTab{{Key: "", Label: "全部"}}
	for _, pool := range view.Pools {
		label := displayEgressName(pool.Name)
		if pool.GroupName != "" {
			label = displayEgressName(pool.GroupName) + " / " + label
		}
		poolLabels[pool.ID] = label
		if len(tabs) < 6 {
			tabs = append(tabs, ofWorkbenchTab{Key: pool.ID, Label: ofCut(displayEgressName(pool.Name), 12)})
		}
	}

	activeLabel := "未选定"
	activeRGB := ofDim
	laneText := "—"
	laneSub := "内核未运行"
	if view.Status != nil && view.Status.Ready {
		if view.Status.ActiveNodeLabel != "" {
			activeLabel = ofCut(terminalRegionLabel(displayEgressName(view.Status.ActiveNodeLabel)), 20)
			activeRGB = ofGood
		}
		if view.Status.LaneCount != nil && view.Status.LaneSlots != nil {
			laneText = fmt.Sprintf("%d/%d", *view.Status.LaneCount, *view.Status.LaneSlots)
			laneSub = "当前并发车道"
		} else {
			laneSub = "内核运行中"
		}
	}

	readyCount, coolCount, blockCount := 0, 0, 0
	blocks := make([]ofTone, 0, minInt(len(view.Nodes), 18))
	items := make([]ofWorkbenchItem, 0, len(view.Nodes))

	for _, n := range view.Nodes {
		node := n
		isActive := view.Status != nil && view.Status.ActiveNodeID == node.ID
		icon, iconRGB := "●", ofGood
		badge, badgeRGB := "可用", ofGood
		tone := ofToneGood
		switch {
		case node.Blocked:
			blockCount++
			icon, iconRGB = "✕", ofBad
			badge, badgeRGB = "已拦截", ofBad
			tone = ofToneBad
		case node.Cooling:
			coolCount++
			icon, iconRGB = "◐", ofWarn
			badge, badgeRGB = "冷却中", ofWarn
			tone = ofToneWarn
		default:
			readyCount++
			if isActive {
				icon, iconRGB = "★", ofPink
				badge, badgeRGB = "全局出口", ofPink
				tone = ofTonePink
			}
		}
		if len(blocks) < 18 {
			blocks = append(blocks, tone)
		}

		var pNames []string
		primaryCat := ""
		for _, pid := range node.PoolIDs {
			if primaryCat == "" {
				primaryCat = pid
			}
			if lbl := poolLabels[pid]; lbl != "" {
				pNames = append(pNames, lbl)
			}
		}
		if len(pNames) == 0 {
			pNames = []string{"默认池"}
		}
		label := terminalRegionLabel(displayEgressName(node.Label))
		cmdStr := fmt.Sprintf("aih exec --proxy=%s -- ", node.ID)

		items = append(items, ofWorkbenchItem{
			ID:         node.ID,
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      label,
			Subtitle:   node.ID + " · " + strings.Join(pNames, " / "),
			Badge:      badge,
			BadgeRGB:   badgeRGB,
			Category:   primaryCat,
			SearchText: node.ID + " " + label + " " + strings.Join(pNames, " "),
			CopyText:   cmdStr,
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				var out []string
				out = append(out, ofInk(p, icon, iconRGB)+" "+ofBold(p, ofCut(label, w-3)))
				out = append(out, ofDimText(p, ofCut(node.ID, w)), "")
				out = append(out, ofDimText(p, "节点状态"), ofInk(p, badge, badgeRGB), "")
				out = append(out, ofDimText(p, "归属代理池"))
				for _, pn := range pNames {
					out = append(out, "  · "+ofCut(pn, maxInt(8, w-4)))
				}
				if view.Status != nil && view.Status.ActiveNodeID != "" {
					out = append(out, "", ofDimText(p, "当前全局出口"), ofCut(terminalRegionLabel(displayEgressName(view.Status.ActiveNodeLabel)), w))
				}
				out = append(out, "", ofDimText(p, "按节点直连命令（y 复制）"))
				for _, line := range terminalWrap(cmdStr+"<命令>", maxInt(12, w)) {
					out = append(out, ofInk(p, line, ofPink))
				}
				return out
			},
		})
	}

	totalNodes := len(view.Nodes)
	if view.Pagination != nil && view.Pagination.Total > totalNodes {
		totalNodes = view.Pagination.Total
	}
	sub := fmt.Sprintf("只读代理池快照 · %d 个池 · %d 个可用节点", len(view.Pools), readyCount)
	if coolCount > 0 || blockCount > 0 {
		sub += fmt.Sprintf(" · %d 冷却 · %d 拦截", coolCount, blockCount)
	}

	return &ofWorkbenchSpec{
		PageName:     "代理池",
		WindowTitle:  "aih · 代理池工作台",
		Heading:      "代理出口池 · Proxy Pool",
		Subtitle:     sub,
		StatusBlocks: blocks,
		TopStats: []ofStat{
			{dot: ofGood, words: fmt.Sprintf("%d 可用", readyCount)},
			{dot: ofPink, words: fmt.Sprintf("%d 池", len(view.Pools))},
		},
		Tiles: []ofTileSpec{
			{Title: "全局出口", Value: activeLabel, Sub: ofDimText(newPickerPalette(), "当前默认出口"), ValueRGB: activeRGB, HasColor: true},
			{Title: "并发车道", Value: laneText, Sub: ofDimText(newPickerPalette(), laneSub), ValueRGB: ofPink, HasColor: true},
			{Title: "节点总数", Value: fmt.Sprint(totalNodes), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("%d 可用 · %d 冷却", readyCount, coolCount)), ValueRGB: ofGood, HasColor: true},
			{Title: "代理池数", Value: fmt.Sprint(len(view.Pools)), Sub: ofDimText(newPickerPalette(), "Tab 按池筛选"), ValueRGB: ofDeep, HasColor: true},
		},
		Tabs:        tabs,
		ListTitle:   "出口节点",
		DetailTitle: "节点详情与用法",
		EmptyText:   "当前代理池暂无匹配节点",
		CopyHint:    "复制代理命令",
		Items:       items,
		OnRefresh: func(ctx context.Context) (*ofWorkbenchSpec, error) {
			client, err := managementProxyClient(runtime)
			if err != nil {
				return nil, err
			}
			next, err := client.PoolPage(ctx, "", "", 1)
			if err != nil {
				return nil, err
			}
			return buildProxyPoolWorkbenchSpec(runtime, next), nil
		},
	}
}

func runProxyPoolWorkbench(ctx context.Context, runtime commandRuntime, view *managementproxy.PoolPage) (bool, error) {
	if !canRunOFWorkbench(runtime) {
		return false, nil
	}
	spec := buildProxyPoolWorkbenchSpec(runtime, view)
	return true, runOFWorkbench(ctx, runtime, spec)
}

func runProxyRegionsWorkbench(
	ctx context.Context,
	runtime commandRuntime,
	countries []string,
	cityCodes []string,
	countryCounts map[string]int,
	cityCounts map[string]int,
	candidatesAvailable bool,
	candidateCount int,
) (bool, error) {
	if !canRunOFWorkbench(runtime) {
		return false, nil
	}
	activeCountries := 0
	for _, c := range countries {
		if countryCounts[c] > 0 {
			activeCountries++
		}
	}
	activeCities := 0
	for _, c := range cityCodes {
		if cityCounts[c] > 0 {
			activeCities++
		}
	}

	items := make([]ofWorkbenchItem, 0, len(countries)+len(cityCodes))
	// 先按可用出口数降序，再按代码升序，让有出口的热门地区自然排在最前
	sortedCountries := append([]string(nil), countries...)
	sort.SliceStable(sortedCountries, func(i, j int) bool {
		ci, cj := countryCounts[sortedCountries[i]], countryCounts[sortedCountries[j]]
		if ci != cj {
			return ci > cj
		}
		return sortedCountries[i] < sortedCountries[j]
	})
	for _, code := range sortedCountries {
		cc := code
		cnt := countryCounts[cc]
		name := proxyregion.CountryName(cc)
		icon, iconRGB := "○", ofDim
		badge, badgeRGB := "0 出口", ofDim
		cat := "country"
		tone := ofToneDim
		if cnt > 0 {
			icon, iconRGB = "●", ofGood
			badge, badgeRGB = fmt.Sprintf("%d 出口", cnt), ofGood
			cat = "available"
			tone = ofToneGood
		}
		cmdStr := fmt.Sprintf("aih exec --proxy=%s -- ", strings.ToLower(cc))
		items = append(items, ofWorkbenchItem{
			ID:         strings.ToLower(cc),
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      fmt.Sprintf("%s  %s", strings.ToUpper(cc), name),
			Subtitle:   "ISO 3166-1 国家码",
			Badge:      badge,
			BadgeRGB:   badgeRGB,
			Category:   cat,
			SearchText: cc + " " + name + " country 国家",
			CopyText:   cmdStr,
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				return []string{
					ofInk(p, icon, iconRGB) + " " + ofBold(p, fmt.Sprintf("%s · %s", strings.ToUpper(cc), name)),
					ofDimText(p, "ISO 3166-1 alpha-2 国家码"),
					"",
					ofDimText(p, "当前可用出口数"),
					ofBold(p, ofInk(p, fmt.Sprintf("%d 个候选节点", cnt), iconRGB)),
					"",
					ofDimText(p, "按国家选择出口命令（y 复制）"),
					ofInk(p, ofCut(cmdStr+"<命令>", w), ofPink),
				}
			},
		})
	}

	sortedCities := append([]string(nil), cityCodes...)
	sort.SliceStable(sortedCities, func(i, j int) bool {
		ci, cj := cityCounts[sortedCities[i]], cityCounts[sortedCities[j]]
		if ci != cj {
			return ci > cj
		}
		return sortedCities[i] < sortedCities[j]
	})
	for _, code := range sortedCities {
		cc := code
		cnt := cityCounts[cc]
		info, _ := proxyregion.CityInfo(cc)
		cName := info.Name
		if cName == "" {
			cName = strings.ToUpper(cc)
		}
		icon, iconRGB := "○", ofDim
		badge, badgeRGB := "0 出口", ofDim
		tone := ofToneDim
		if cnt > 0 {
			icon, iconRGB = "◆", ofPink
			badge, badgeRGB = fmt.Sprintf("%d 出口", cnt), ofPink
			tone = ofTonePink
		}
		cmdStr := fmt.Sprintf("aih exec --proxy=%s -- ", strings.ToLower(cc))
		items = append(items, ofWorkbenchItem{
			ID:         strings.ToLower(cc),
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      fmt.Sprintf("%s  %s", strings.ToUpper(cc), cName),
			Subtitle:   "IATA 城市码 · " + strings.ToUpper(info.Country),
			Badge:      badge,
			BadgeRGB:   badgeRGB,
			Category:   "city",
			SearchText: cc + " " + cName + " " + info.Country + " city iata 城市",
			CopyText:   cmdStr,
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				return []string{
					ofInk(p, icon, iconRGB) + " " + ofBold(p, fmt.Sprintf("%s · %s", strings.ToUpper(cc), cName)),
					ofDimText(p, "IATA 3 字城市码 · 所属国家 "+strings.ToUpper(info.Country)),
					"",
					ofDimText(p, "当前可用出口数"),
					ofBold(p, ofInk(p, fmt.Sprintf("%d 个候选节点", cnt), iconRGB)),
					"",
					ofDimText(p, "按城市选择出口命令（y 复制）"),
					ofInk(p, ofCut(cmdStr+"<命令>", w), ofPink),
				}
			},
		})
	}

	sub := "按 / 搜索国家/城市中文名或代码 · y 复制代理启动命令"
	if !candidatesAvailable {
		sub = "离线码表模式（未连接本机 AIH Server）· " + sub
	}
	spec := &ofWorkbenchSpec{
		PageName:    "代理地区码",
		WindowTitle: "aih · 代理地区码表",
		Heading:     "代理地区与城市码 · Proxy Regions",
		Subtitle:    sub,
		TopStats: []ofStat{
			{dot: ofGood, words: fmt.Sprintf("%d 可用候选", candidateCount)},
			{dot: ofPink, words: fmt.Sprintf("%d 有出口国家", activeCountries)},
		},
		Tiles: []ofTileSpec{
			{Title: "可用候选", Value: fmt.Sprint(candidateCount), Sub: ofDimText(newPickerPalette(), "当前代理池出口"), ValueRGB: ofGood, HasColor: true},
			{Title: "有出口国家", Value: fmt.Sprint(activeCountries), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("共 %d 国家码", len(countries))), ValueRGB: ofPink, HasColor: true},
			{Title: "有出口城市", Value: fmt.Sprint(activeCities), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("展示 %d 城市码", len(cityCodes))), ValueRGB: ofDeep, HasColor: true},
			{Title: "筛选提示", Value: "us / jp / hk", Sub: ofDimText(newPickerPalette(), "支持中英文搜索"), ValueRGB: [3]int{120, 180, 255}, HasColor: true},
		},
		Tabs: []ofWorkbenchTab{
			{Key: "", Label: "全部"},
			{Key: "available", Label: "有出口国家"},
			{Key: "city", Label: "城市码"},
			{Key: "country", Label: "其余国家"},
		},
		ListTitle:   "地区与城市码",
		DetailTitle: "地区详情与快捷命令",
		EmptyText:   "没有匹配的地区或城市码",
		CopyHint:    "复制代理命令",
		Items:       items,
	}
	return true, runOFWorkbench(ctx, runtime, spec)
}

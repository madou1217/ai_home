package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/internal/host/aihaccount"
	"github.com/madou1217/ai_home/internal/runtime/nativeresources"
)

// of_views_misc.go：aih account list / skill list / mcp list / agent 的 OpenFactory 视图（仅彩色 TTY）。

// renderAccountListHUD：按 Provider 分卡片列出账号（状态点、#id、身份、套餐、认证方式）。
func renderAccountListHUD(runtime commandRuntime, result aihaccount.ListResult) bool {
	h, ok := newCLIHUD(runtime, "账号列表", "")
	if !ok {
		return false
	}
	p := h.p
	groups := map[string][]aihaccount.AccountView{}
	order := []string{}
	enabled := 0
	for _, account := range result.Accounts {
		if _, seen := groups[account.ProviderID]; !seen {
			order = append(order, account.ProviderID)
		}
		groups[account.ProviderID] = append(groups[account.ProviderID], account)
		if account.Enabled {
			enabled++
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return len(groups[order[i]]) > len(groups[order[j]]) })
	disabled := len(result.Accounts) - enabled
	stats := ofInk(p, "●", ofGood) + fmt.Sprintf(" %d 启用", enabled)
	if disabled > 0 {
		stats += "   " + ofInk(p, "●", ofDim) + fmt.Sprintf(" %d 停用", disabled)
	}
	h.lines[0] = ofTopMark("账号列表", stats)
	h.Lead(ofBold(p, "账号") + "  " + ofPill(p, fmt.Sprintf("%d 个", len(result.Accounts)), ofPink))
	h.Lead(ofDimText(p, fmt.Sprintf("%d 个 Provider · 来自目标 Server 的公开投影，不含凭据", len(order))))
	if len(result.Accounts) == 0 {
		h.Section("账号", "")
		h.Row(ofDimText(p, "当前账号库没有账号 · aih <provider> login 添加"))
	}
	for _, provider := range order {
		list := groups[provider]
		brand := ofBrandOf(provider)
		on := 0
		for _, a := range list {
			if a.Enabled {
				on++
			}
		}
		h.Section(fmt.Sprintf("%s %s, %d", brand.sign, brand.name, len(list)), ofDimText(p, fmt.Sprintf("%d 启用", on)))
		idW := 0
		for _, a := range list {
			idW = maxInt(idW, len(fmt.Sprintf("#%d", a.CLIAccountID)))
		}
		for _, a := range list {
			dot := ofInk(p, "●", ofGood)
			if !a.Enabled {
				dot = ofInk(p, "○", ofDim)
			}
			who := strings.TrimSpace(a.Email)
			if who == "" {
				who = strings.TrimSpace(a.DisplayName)
			}
			if who == "" {
				who = ofDimText(p, "未命名")
			}
			id := ofPad(ofBold(p, fmt.Sprintf("#%d", a.CLIAccountID)), idW)
			left := dot + " " + id + "  " + who
			plan := accountSubscriptionLabel(a)
			right := ofDimText(p, accountAuthLabel(a))
			if plan != "" && plan != "-" && plan != "unknown" {
				right = ofInk(p, titleCase(plan), ofText) + ofDimText(p, " · ") + right
			}
			if !a.Enabled {
				right = ofDimText(p, "停用 · ") + right
			}
			h.Row(ofEnds(left, right, h.inner))
		}
	}
	pairs := [][2]string{{"aih account show <provider:id>", "详情"}, {"aih <provider> usage", "额度"}, {"aih ls", "账号池"}}
	if result.HasMore {
		pairs = append([][2]string{{fmt.Sprintf("aih account list --limit %d --after %s", result.Limit, result.NextAfterRef), "下一页"}}, pairs...)
	}
	h.KeycapFooter(pairs)
	h.WriteTo(runtime.stdout)
	return true
}

// renderSkillListHUD：按 skill 分卡片，行内是投影到的 Provider 与目标路径；末尾列出各 Provider 能力。
func renderSkillListHUD(
	ctx context.Context,
	runtime commandRuntime,
	service *nativeresources.Service,
	provider string,
	revision int,
	resources []nativeresources.ManagedRecord,
) bool {
	h, ok := newCLIHUD(runtime, "Skills", "")
	if !ok {
		return false
	}
	p := h.p
	byID := map[string][]nativeresources.ManagedRecord{}
	order := []string{}
	enabled := 0
	for _, record := range resources {
		if _, seen := byID[record.ID]; !seen {
			order = append(order, record.ID)
		}
		byID[record.ID] = append(byID[record.ID], record)
		if record.Enabled {
			enabled++
		}
	}
	h.lines[0] = ofTopMark("Skills", ofDimText(p, fmt.Sprintf("revision %d", revision)))
	h.Lead(ofBold(p, "Skills") + "  " + ofPill(p, fmt.Sprintf("%d 个", len(order)), ofPink))
	h.Lead(ofDimText(p, fmt.Sprintf("%d 处投影 · %d 处启用", len(resources), enabled)))
	if len(resources) == 0 {
		h.Section("Skills", "")
		h.Row(ofDimText(p, "没有受管 skill"))
	}
	for _, id := range order {
		list := byID[id]
		h.Section(id, ofDimText(p, fmt.Sprintf("%d 个 Provider", len(list))))
		nameW := 0
		for _, r := range list {
			nameW = maxInt(nameW, displayWidth(ofBrandOf(r.Provider).name))
		}
		for _, r := range list {
			brand := ofBrandOf(r.Provider)
			mode := r.Projection
			if strings.TrimSpace(mode) == "" {
				mode = r.Mode
			}
			state := ofPill(p, mode, ofGood)
			if !r.Enabled {
				state = ofDimText(p, "停用 · "+mode)
			} else if mode != "native" {
				state = ofPill(p, mode, ofDim)
			}
			left := ofInk(p, brand.sign, brand.color) + " " + ofPad(brand.name, nameW) + "  " + ofDimText(p, ofTildePath(r.Target))
			h.Row(ofEnds(ofCut(left, h.inner-displayWidth(stripANSI(state))-2), state, h.inner))
		}
	}
	if states, err := service.SkillProviderStates(ctx); err == nil && len(states) > 0 {
		keys := make([]string, 0, len(states))
		for key := range states {
			if provider == "" || key == provider {
				keys = append(keys, key)
			}
		}
		sortStrings(keys)
		h.Section("Provider 能力", "")
		for _, key := range keys {
			capability := states[key]
			brand := ofBrandOf(key)
			stateText := ofInk(p, capability.State, ofGood)
			if capability.State != "supported" {
				stateText = ofInk(p, capability.State, ofWarn)
			}
			right := stateText
			if strings.TrimSpace(capability.Reason) != "" {
				right = ofDimText(p, capability.Reason+" · ") + stateText
			}
			h.Row(ofEnds(ofInk(p, brand.sign, brand.color)+" "+brand.name, right, h.inner))
		}
	}
	h.KeycapFooter([][2]string{{"aih skill doctor", "体检"}, {"aih skill --help", "全部用法"}})
	h.WriteTo(runtime.stdout)
	return true
}

// ofTildePath 把家目录缩写为 ~。
func ofTildePath(path string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(path, home) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

// renderAgentAdaptersHUD：每个 Provider 一行，候选适配器按顺序列出，ready 绿色、planned 暗色。
func renderAgentAdaptersHUD(runtime commandRuntime) bool {
	h, ok := newCLIHUD(runtime, "Agent 适配层", "")
	if !ok {
		return false
	}
	p := h.p
	rows := describeAllAgentProviders()
	ready := 0
	for _, row := range rows {
		for _, c := range row.Candidates {
			if c.Implemented {
				ready++
				break
			}
		}
	}
	h.lines[0] = ofTopMark("Agent 适配层", ofInk(p, "●", ofGood)+fmt.Sprintf(" %d 可用", ready)+"   "+ofInk(p, "●", ofDim)+fmt.Sprintf(" %d 规划中", len(rows)-ready))
	h.Lead(ofBold(p, "会话适配器") + "  " + ofPill(p, fmt.Sprintf("%d 个 Provider", len(rows)), ofPink))
	h.Lead(ofDimText(p, "TUI harness 的会话从哪来：按顺序尝试候选适配器，第一个可用的生效"))
	byPhase := map[int][]agentProviderView{}
	phases := []int{}
	for _, row := range rows {
		if _, seen := byPhase[row.Phase]; !seen {
			phases = append(phases, row.Phase)
		}
		byPhase[row.Phase] = append(byPhase[row.Phase], row)
	}
	sort.Ints(phases)
	for _, phase := range phases {
		list := byPhase[phase]
		h.Section(fmt.Sprintf("阶段 %d, %d", phase, len(list)), "")
		nameW := 0
		for _, row := range list {
			nameW = maxInt(nameW, displayWidth(ofBrandOf(row.Provider).name))
		}
		for _, row := range list {
			brand := ofBrandOf(row.Provider)
			parts := make([]string, 0, len(row.Candidates))
			for _, c := range row.Candidates {
				if c.Implemented {
					parts = append(parts, ofInk(p, c.AdapterID, ofGood))
				} else {
					parts = append(parts, ofDimText(p, c.AdapterID))
				}
			}
			h.Row(ofInk(p, brand.sign, brand.color) + " " + ofPad(ofBold(p, brand.name), nameW) + "  " + strings.Join(parts, ofDimText(p, " → ")))
		}
	}
	if len(agentExcludedHarnesses) > 0 {
		h.Section("不登记", ofDimText(p, "不在本层范围内"))
		for _, row := range agentExcludedHarnesses {
			brand := ofBrandOf(row.Provider)
			h.Row(ofEnds(ofInk(p, brand.sign, brand.color)+" "+brand.name, ofDimText(p, row.Reason), h.inner))
		}
	}
	h.KeycapFooter([][2]string{{"aih agent capabilities <provider>", "能力详情"}, {"aih agent --help", "用法"}})
	h.WriteTo(runtime.stdout)
	return true
}

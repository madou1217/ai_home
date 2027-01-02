package main

import (
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/harnessrun"
)

func modelQuickLaunchCmd(model harnessrun.ListedModel) string {
	prov := "claude"
	if len(model.Providers) > 0 && strings.TrimSpace(model.Providers[0]) != "" {
		prov = strings.TrimSpace(model.Providers[0])
	}
	return fmt.Sprintf("aih %s --model %s", prov, lsCleanLine(model.ID))
}

// modelsBrowserDetails 渲染右侧旗舰级「模型档案与能力矩阵」面板：
// 顶部 L1 大字号感模型标识 + 厂商胶囊 → 素瓷细线 → 2×2 可视化能力矩阵 + 推理档位步进条 → 账号池覆盖 → 底部固定快捷调用命令条。
func modelsBrowserDetails(p pickerPalette, m *modelsBrowserModel, model *harnessrun.ListedModel, width, room int) []string {
	if model == nil {
		out := make([]string, maxInt(3, room))
		out[0] = ofDimText(p, "当前筛选条件下没有匹配的模型")
		out[2] = ofWhisperText(p, "按 Esc 重置全部筛选，或按 0 切换回「全部」厂商")
		return out
	}

	primaryP := ""
	if len(model.Providers) > 0 {
		primaryP = model.Providers[0]
	}
	b := ofBrandOf(primaryP)

	out := make([]string, 0, maxInt(16, room))

	// 1. Hero 模型标识区（高视觉优先级 + 呼吸留白）
	var provBadges []string
	for i, pv := range model.Providers {
		if i >= 3 {
			provBadges = append(provBadges, ofWhisperText(p, fmt.Sprintf("+%d", len(model.Providers)-3)))
			break
		}
		pb := ofBrandOf(pv)
		provBadges = append(provBadges, ofPill(p, pb.sign+" "+pb.name, pb.color))
	}
	srcTag := ofWhisperText(p, "只读缓存")
	if m.origin != nil {
		srcTag = ofDimText(p, m.origin.Name)
	}
	out = append(out, ofEnds(strings.Join(provBadges, " "), srcTag, width), "")

	// 模型全名（L1 Hero Bold，独立成行给予大字号视觉重心）
	for i, wl := range terminalWrap(lsCleanLine(model.ID), maxInt(12, width-6)) {
		if i >= 2 {
			break
		}
		prefix := "     "
		if i == 0 {
			prefix = ofBrandBadge(p, primaryP) + " "
		}
		out = append(out, prefix+ofHeroInk(p, wl))
	}
	metaParts := []string{}
	if model.OwnedBy != "" {
		metaParts = append(metaParts, "归属 "+model.OwnedBy)
	}
	if len(model.AccountRefs) > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d 个可用池账号", len(model.AccountRefs)))
	}
	if len(metaParts) > 0 {
		out = append(out, "     "+ofDimText(p, ofCut(strings.Join(metaParts, " · "), maxInt(10, width-5))))
	}
	out = append(out, "", ofRuleLine(p, width), "")

	// 2. 可视化能力矩阵（2×2 整齐排布，一目了然）
	hasTextIn := modelHasModality(*model, true, "text") || model.Modalities == nil
	hasVision := modelHasModality(*model, true, "image")
	hasImgOut := modelHasModality(*model, false, "image")
	hasReason := len(model.ReasoningEfforts) > 0

	out = append(out, ofInk(p, "能力矩阵", ofPink)+"  "+ofWhisperText(p, "CAPABILITIES"))
	cellStatus := func(label string, ok bool, okText, offText string, rgb [3]int) string {
		if ok {
			return ofDimText(p, label) + "  " + ofInk(p, "●", rgb) + " " + ofBold(p, ofInk(p, okText, rgb))
		}
		return ofDimText(p, label) + "  " + ofWhisperText(p, "○ "+offText)
	}
	c1 := cellStatus("文本对话", hasTextIn, "支持", "不支持", ofGood)
	c2 := cellStatus("图片视觉", hasVision, "支持多模态", "仅文本", ofGood)
	c3 := cellStatus("图像生成", hasImgOut, "支持生图", "不支持", ofWarn)
	rsnLabel := "不支持"
	if hasReason {
		rsnLabel = fmt.Sprintf("%d 档位", len(model.ReasoningEfforts))
	}
	c4 := cellStatus("深度推理", hasReason, rsnLabel, "标准模式", ofDeep)

	if width >= 46 {
		half := width / 2
		out = append(out,
			ofPad(c1, half)+c2,
			ofPad(c3, half)+c4,
		)
	} else {
		out = append(out, c1, c2, c3, c4)
	}

	// 推理档位步进胶囊
	if hasReason {
		var effortPills []string
		for _, ef := range model.ReasoningEfforts {
			effortPills = append(effortPills, ofPill(p, lsCleanLine(ef), ofDeep))
		}
		out = append(out, "", ofDimText(p, "推理档位  ")+ofCut(strings.Join(effortPills, " "), maxInt(10, width-10)))
	}

	// 输入/输出完整模态（若存在音频/视频等扩展模态）
	if model.Modalities != nil {
		inStr := strings.Join(model.Modalities.Input, " · ")
		outStr := strings.Join(model.Modalities.Output, " · ")
		if inStr != "" || outStr != "" {
			out = append(out, ofWhisperText(p, fmt.Sprintf("模态明细  输入 [%s]  →  输出 [%s]", nonEmptyOr(inStr, "text"), nonEmptyOr(outStr, "text"))))
		}
	}

	out = append(out, "", ofRuleLine(p, width), "")

	// 3. 池账号覆盖（结构化进度条 + 精简芯片，避免 29 个哈希刷屏）
	acctN := len(model.AccountRefs)
	out = append(out, ofEnds(
		ofInk(p, "账号池覆盖", ofPink)+"  "+ofWhisperText(p, "ACCOUNT POOL"),
		ofBold(p, fmt.Sprintf("%d 个账号", acctN)),
		width,
	))
	if acctN == 0 {
		out = append(out, ofDimText(p, "全局聚合目录条目（未绑定特定账号引用）"))
	} else {
		poolPct := mathMinFloat(100, float64(acctN)*14)
		meterW := maxInt(12, minInt(28, width/2))
		out = append(out, ofMeter(p, poolPct, meterW, b.from, b.to)+"  "+ofDimText(p, fmt.Sprintf("共 %d 个账号可调度此模型", acctN)))
		showMax := 4
		if room >= 24 {
			showMax = 6
		}
		var chips []string
		for i, ref := range model.AccountRefs {
			if i >= showMax {
				chips = append(chips, ofWhisperText(p, fmt.Sprintf("+%d 个账号", acctN-showMax)))
				break
			}
			shortRef := lsCleanLine(ref)
			if len(shortRef) > 18 {
				shortRef = shortRef[:10] + "…" + shortRef[len(shortRef)-6:]
			}
			chips = append(chips, ofGhostChip(p, shortRef))
		}
		// 智能折行放置芯片
		curLine := ""
		for _, ch := range chips {
			if curLine == "" {
				curLine = ch
			} else if ofSize(curLine)+1+ofSize(ch) <= width {
				curLine += " " + ch
			} else {
				out = append(out, curLine)
				curLine = ch
			}
		}
		if curLine != "" {
			out = append(out, curLine)
		}
	}

	// 读取范围 / Server 来源
	if m.origin != nil || m.result.Harness != "" || m.result.AccountRef != "" {
		scopeParts := []string{}
		if m.origin != nil {
			scopeParts = append(scopeParts, m.origin.Name)
		}
		if m.result.Harness != "" {
			scopeParts = append(scopeParts, "Harness:"+m.result.Harness)
		}
		if m.result.AccountRef != "" {
			scopeParts = append(scopeParts, m.result.AccountRef)
		}
		out = append(out, "", ofWhisperText(p, "来源范围  "+strings.Join(scopeParts, " · ")))
	}

	// 4. 底部固定快捷调用命令条
	cmdStr := modelQuickLaunchCmd(*model)
	cmdLine := ofInk(p, "❯ ", ofPink) + ofHeroInk(p, ofCut(cmdStr, maxInt(10, width-2)))
	tipLine := ofWhisperText(p, "y 复制模型 ID · c 复制调用命令 · 只读缓存不改变默认模型")

	if room > 0 {
		for len(out) < room-3 {
			out = append(out, "")
		}
	} else {
		out = append(out, "")
	}
	out = append(out, ofRuleLine(p, width), cmdLine, ofCut(tipLine, width))
	return out
}

func modelsBrowserHelp(p pickerPalette, width int, back bool) []string {
	exit := "关闭工作台并干净退屏"
	if back {
		exit = "返回 Server 选择页"
	}
	items := [][2]string{
		{"Tab / [ ]", "左右切换 Provider 厂商分段标签"},
		{"0 / 1-9", "秒切「全部」或前 9 个主力 Provider 厂商"},
		{"i / r / g", "一键叠加过滤：图片视觉 / 深度推理 / 图像生成"},
		{"v", "切换「◫ 分栏档案 / ⊞ 2列卡片网格」视图"},
		{"o", "循环排序：默认序 / 名称 A-Z / 池账号数 ↓"},
		{"/ / 粘贴", "按模型 ID、Provider、归属、能力、账号多词实时搜索"},
		{"y / c", "y 复制纯模型 ID · c 复制完整 aih 调用命令"},
		{"Enter / 双击", "打开全屏模型档案详览；Esc 返回"},
		{"Ctrl+K / 顶栏", "零退出直达概览/账号/会话/用量/应用/代理/续聊"},
		{"Esc / q", "逐级关闭浮层 → 清空筛选 → " + exit},
	}
	lines := make([]string, 0, len(items)+2)
	for _, item := range items {
		lines = append(lines, ofPad(ofHeroInk(p, item[0]), 18)+ofInk(p, ofCut(item[1], maxInt(10, width-18)), ofText))
	}
	return lines
}

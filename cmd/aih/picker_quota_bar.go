package main

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// 本文件实现 P2-4「紧凑用量细横条」：仅在本地已有服务端缓存的额度快照时渲染。
// terminaltitle.ReadUsageSnapshot 只读本地 aih.db（不发起网络请求、不刷新额度），
// 没有快照或读取失败时返回空 map，调用方完全不渲染横条、不占位、不造伪数据。

type pickerUsageFact struct {
	label     string
	remainPct float64
}

func loadPickerUsageFacts(ctx context.Context, aiHomeDir string, rows []persistent.SessionRow) map[string]pickerUsageFact {
	if strings.TrimSpace(aiHomeDir) == "" || len(rows) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	refs := make([]string, 0, len(rows))
	for _, row := range rows {
		ref := strings.TrimSpace(row.AccountRef)
		if ref != "" && !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	if len(refs) > 40 {
		refs = refs[:40]
	}
	facts := make(map[string]pickerUsageFact)
	for _, ref := range refs {
		select {
		case <-ctx.Done():
			return facts
		default:
		}
		uCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		snap, err := terminaltitle.ReadUsageSnapshot(uCtx, aiHomeDir, ref)
		cancel()
		if err != nil {
			continue
		}
		for _, frame := range snap.Frames {
			if frame.RemainingPct == nil {
				continue
			}
			pct := *frame.RemainingPct
			if math.IsNaN(pct) || math.IsInf(pct, 0) {
				continue
			}
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			label := strings.TrimSpace(frame.Label)
			if label == "" {
				label = "额度"
			}
			facts[ref] = pickerUsageFact{label: label, remainPct: pct}
			break
		}
	}
	return facts
}

// pickerUsageBar 渲染固定宽度（cells 列）细横条：实块 ▰ 与空块 ▱ 合计恰好 cells 个显示列。
func pickerUsageBar(remainPct float64, cells int, p pickerPalette) string {
	if cells < 3 {
		cells = 3
	}
	if remainPct < 0 {
		remainPct = 0
	}
	if remainPct > 100 {
		remainPct = 100
	}
	filled := int(math.Round(remainPct / 100 * float64(cells)))
	if filled < 0 {
		filled = 0
	}
	if filled > cells {
		filled = cells
	}
	barSGR := p.fgPrefix([3]int{248, 113, 113}, 203, 31)
	switch {
	case remainPct >= 50:
		barSGR = p.fgPrefix([3]int{74, 222, 128}, 78, 32)
	case remainPct >= 20:
		barSGR = p.fgPrefix([3]int{251, 191, 36}, 214, 33)
	}
	emptySGR := p.fgPrefix([3]int{108, 118, 132}, 240, 90)
	return p.seg(strings.Repeat("▰", filled), barSGR, false) +
		p.seg(strings.Repeat("▱", cells-filled), emptySGR, false)
}

func formatPickerUsageSummary(fact pickerUsageFact, p pickerPalette) string {
	label := strings.TrimSpace(fact.label)
	if label == "" {
		label = "额度"
	}
	pct := int(math.Round(fact.remainPct))
	labelSGR := p.fgPrefix([3]int{176, 194, 216}, 110, 36)
	return p.seg(label+" 余", labelSGR, false) + " " +
		pickerUsageBar(fact.remainPct, 8, p) + " " +
		p.seg(fmt.Sprint(pct)+"%", p.fgPrefix([3]int{230, 238, 248}, 255, 97), true)
}

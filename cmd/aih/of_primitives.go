package main

import (
	"math"
	"strings"
	"time"
)

// of_primitives.go：OpenFactory（AgentlyLabs/OpenFactory src/draw.mjs）核心布局与绘图原语：
// - ofBeside / ofGrid：多卡片等高并排与响应式双栏网格（选中卡片高亮完整圆角边框，严禁左侧粗竖条）
// - ofCurve / ofCurves：平滑三次插值 + 边缘提亮的 2×4 Braille 点阵面积波形（单层与多层堆叠）
// - ofBlocks：紧凑语义状态块条（如 Doctor / Setup 总览）
// - ofTileRow：OpenFactory 风格 2 行数值 KPI 瓦片行
// - ofGrowFactor：页首进入时的有界三次缓出展开系数（静止后 0 帧重绘，尊重减弱动效）

const (
	ofCardGap        = 2
	ofGrowDuration   = 300 * time.Millisecond
	ofGridMinTwoCols = 84
)

var ofBrailleDots = [2][4]rune{
	{1, 2, 4, 64},
	{8, 16, 32, 128},
}

// ofCardSpec 描述一张可参与 ofBeside / ofGrid 排版的圆角卡片。
type ofCardSpec struct {
	Title    string
	Meta     string
	Tone     ofTone
	Selected bool
	Lines    func(innerWidth int) []string
}

// ofTileSpec 描述一张层级分明的 KPI 数值瓦片：
// 顶部退后眉标（Title）+ 可选右侧微标（Meta）→ 中段 L1 高对比粗体主数值（Value）+ 可选右置微图表（Right）→ 底部退后副说明（Sub）。
type ofTileSpec struct {
	Title    string
	Meta     string
	Value    string
	Right    string
	Sub      string
	Tone     ofTone
	ValueRGB [3]int
	HasColor bool
}

// ofGrowFactor 计算入场缓动系数（0.15 → 1.0，300ms Cubic Ease-Out）。
// 减弱动效或已过窗口时直接返回 1.0，确保静止后零字节刷新。
func ofGrowFactor(started, now time.Time) (float64, bool) {
	if !terminalMotionEnabled() || started.IsZero() {
		return 1.0, false
	}
	elapsed := now.Sub(started)
	if elapsed <= 0 {
		return 0.15, true
	}
	if elapsed >= ofGrowDuration {
		return 1.0, false
	}
	t := float64(elapsed) / float64(ofGrowDuration)
	ease := 1.0 - math.Pow(1.0-t, 3)
	return 0.15 + 0.85*ease, true
}

// ofCursor 统一选中游标（不引入左侧粗竖条，保持清爽语义）。
func ofCursor(p pickerPalette, selected bool) string {
	if selected {
		return ofInk(p, "▸ ", ofPink)
	}
	return "  "
}

// ofBeside 把若干张卡片水平并排，自动按最高卡片等高补齐，总宽度严格等于 width。
func ofBeside(p pickerPalette, width int, specs ...ofCardSpec) []string {
	n := len(specs)
	if n == 0 || width < 8 {
		return nil
	}
	each := (width - ofCardGap*(n-1)) / n
	if each < 8 {
		// 空间不足以并排时退回垂直堆叠。
		var stacked []string
		for i, spec := range specs {
			if i > 0 {
				stacked = append(stacked, "")
			}
			inner := maxInt(4, width-4)
			var body []string
			if spec.Lines != nil {
				body = spec.Lines(inner)
			}
			tone := spec.Tone
			if spec.Selected {
				tone = ofTonePink
			}
			stacked = append(stacked, ofCardMeta(p, spec.Title, spec.Meta, body, width, tone)...)
		}
		return stacked
	}
	widths := make([]int, n)
	inners := make([][]string, n)
	maxH := 0
	for i, spec := range specs {
		w := each
		if i == n-1 {
			w = width - (each+ofCardGap)*i
		}
		widths[i] = w
		var body []string
		if spec.Lines != nil {
			body = spec.Lines(maxInt(1, w-4))
		}
		inners[i] = body
		if len(body) > maxH {
			maxH = len(body)
		}
	}
	rendered := make([][]string, n)
	for i, spec := range specs {
		body := inners[i]
		if len(body) < maxH {
			padded := make([]string, maxH)
			copy(padded, body)
			body = padded
		}
		tone := spec.Tone
		if spec.Selected {
			tone = ofTonePink
		}
		rendered[i] = ofCardMeta(p, spec.Title, spec.Meta, body, widths[i], tone)
	}
	rows := len(rendered[0])
	out := make([]string, rows)
	gap := strings.Repeat(" ", ofCardGap)
	for r := 0; r < rows; r++ {
		var b strings.Builder
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteString(gap)
			}
			b.WriteString(ofPad(rendered[i][r], widths[i]))
		}
		out[r] = b.String()
	}
	return out
}

// ofGrid 在宽屏（>= minTwoCol）排成 2 列卡片网格，窄屏退回单列；
// 末尾落单卡片保持半宽，与上一行卡片左对齐且宽度一致（与 OpenFactory accountCards 一致）。
func ofGrid(p pickerPalette, width, minTwoCol int, specs ...ofCardSpec) []string {
	if len(specs) == 0 {
		return nil
	}
	if minTwoCol <= 0 {
		minTwoCol = ofGridMinTwoCols
	}
	if width < minTwoCol {
		out := make([]string, 0, len(specs)*6)
		for i, spec := range specs {
			if i > 0 {
				out = append(out, "")
			}
			out = append(out, ofBeside(p, width, spec)...)
		}
		return out
	}
	halfWidth := (width - ofCardGap) / 2
	out := make([]string, 0, ((len(specs)+1)/2)*7)
	for i := 0; i < len(specs); i += 2 {
		if i > 0 {
			out = append(out, "")
		}
		if i+1 < len(specs) {
			out = append(out, ofBeside(p, width, specs[i], specs[i+1])...)
		} else if len(specs) == 1 {
			out = append(out, ofBeside(p, width, specs[i])...)
		} else {
			out = append(out, ofBeside(p, halfWidth, specs[i])...)
		}
	}
	return out
}

// ofTileRow 渲染一排 OpenFactory 风格数值卡片（宽 >= 72 四列并排，否则两两折行）。
func ofTileRow(p pickerPalette, width int, tiles []ofTileSpec) []string {
	if len(tiles) == 0 {
		return nil
	}
	makeSpec := func(t ofTileSpec) ofCardSpec {
		return ofCardSpec{
			Title: t.Title,
			Meta:  t.Meta,
			Tone:  t.Tone,
			Lines: func(w int) []string {
				val := ofHeroInk(p, t.Value)
				if t.HasColor {
					val = ofBold(p, ofInk(p, t.Value, t.ValueRGB))
				}
				row1 := ofCut(val, w)
				if strings.TrimSpace(t.Right) != "" {
					row1 = ofEnds(val, t.Right, w)
				}
				if strings.TrimSpace(t.Sub) == "" {
					return []string{row1}
				}
				return []string{row1, ofCut(t.Sub, w)}
			},
		}
	}
	specs := make([]ofCardSpec, len(tiles))
	for i, t := range tiles {
		specs[i] = makeSpec(t)
	}
	if width >= 72 || len(specs) <= 2 {
		return ofBeside(p, width, specs...)
	}
	var out []string
	for i := 0; i < len(specs); i += 2 {
		if i > 0 {
			out = append(out, "")
		}
		end := minInt(len(specs), i+2)
		out = append(out, ofBeside(p, width, specs[i:end]...)...)
	}
	return out
}

// ofBlocks 渲染一行语义状态块条（每个项目一段 ━/─，按宽度自适应段长）。
func ofBlocks(p pickerPalette, tones []ofTone, width int) string {
	if len(tones) == 0 || width <= 0 {
		return ""
	}
	each := maxInt(1, minInt(4, width/len(tones)-1))
	parts := make([]string, 0, len(tones))
	for _, tone := range tones {
		if tone == ofToneDim {
			parts = append(parts, ofRaw(p, strings.Repeat("─", each), ofLineRGB(p)))
			continue
		}
		rgb, _ := ofToneRGB(tone)
		parts = append(parts, ofInk(p, strings.Repeat("━", each), rgb))
	}
	return ofCut(strings.Join(parts, " "), width)
}

func ofCurveShade(p pickerPalette, baseRGB [3]int, edge bool, rowRatio float64) [3]int {
	if edge {
		return ofRGB(p, baseRGB)
	}
	alpha := 0.24 + 0.30*rowRatio
	if p.lightBG {
		alpha = 0.28 + 0.32*rowRatio
	}
	return mixRGB(p.bgBase(), ofRGB(p, baseRGB), alpha)
}

// ofCurve 绘制 OpenFactory 风格平滑边缘提亮 Braille 波形曲线（2×4 子像素分辨率）。
// values 至少 1 项；maxVal <= 0 时自动取序列最大值。
func ofCurve(
	p pickerPalette,
	values []float64,
	width, height int,
	fromRGB, toRGB [3]int,
	grow, maxVal float64,
) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	if len(values) == 0 {
		out := make([]string, height)
		for i := range out {
			out[i] = strings.Repeat(" ", width)
		}
		return out
	}
	top := maxVal
	if top <= 0 {
		for _, v := range values {
			if v > top {
				top = v
			}
		}
	}
	if top <= 0 {
		top = 1
	}
	grow = clamp01(grow)
	subW := width * 2
	subH := height*4 - 1
	sample := func(x int) int {
		if len(values) == 1 {
			v := values[0]
			if v <= 0 {
				return -1
			}
			return int(math.Round((v / top) * float64(subH) * grow))
		}
		pos := float64(x) / float64(maxInt(1, subW-1)) * float64(len(values)-1)
		i := int(math.Floor(pos))
		if i >= len(values)-1 {
			v := values[len(values)-1]
			if v <= 0 {
				return -1
			}
			return int(math.Round((v / top) * float64(subH) * grow))
		}
		f := pos - float64(i)
		t := f * f * (3 - 2*f) // smoothstep
		val := values[i] + (values[i+1]-values[i])*t
		if val <= 0 {
			return -1
		}
		return int(math.Round((val / top) * float64(subH) * grow))
	}
	tops := make([]int, subW)
	for x := 0; x < subW; x++ {
		tops[x] = sample(x)
	}
	rows := make([]string, height)
	for y := 0; y < height; y++ {
		var b strings.Builder
		rowRatio := float64(height-y) / float64(height)
		for x := 0; x < width; x++ {
			var dots rune
			edge := false
			for dx := 0; dx < 2; dx++ {
				v := tops[x*2+dx]
				if v < 0 {
					continue
				}
				for dy := 0; dy < 4; dy++ {
					up := (height-y)*4 - 1 - dy
					if up <= v {
						dots |= ofBrailleDots[dx][dy]
						if up >= v-1 {
							edge = true
						}
					}
				}
			}
			if dots == 0 {
				b.WriteByte(' ')
				continue
			}
			ch := string(rune(0x2800) + dots)
			if p.depth == depthNone {
				b.WriteString(ch)
				continue
			}
			tx := 0.0
			if width > 1 {
				tx = float64(x) / float64(width-1)
			}
			grad := mixRGB(fromRGB, toRGB, tx)
			b.WriteString(ofRaw(p, ch, ofCurveShade(p, grad, edge, rowRatio)))
		}
		rows[y] = b.String()
	}
	return rows
}

// ofCurves 绘制多层堆叠平滑 Braille 面积曲线（series[0] 在最底层，每层顶边用自身色提亮）。
func ofCurves(
	p pickerPalette,
	series [][]float64,
	width, height int,
	colors [][2][3]int,
	grow float64,
) []string {
	if width <= 0 || height <= 0 || len(series) == 0 {
		return nil
	}
	n := len(series[0])
	if n == 0 {
		return nil
	}
	layers := len(series)
	stacked := make([][]float64, layers)
	top := 0.0
	for k := 0; k < layers; k++ {
		stacked[k] = make([]float64, n)
		for i := 0; i < n; i++ {
			v := 0.0
			if i < len(series[k]) && series[k][i] > 0 {
				v = series[k][i]
			}
			if k > 0 {
				v += stacked[k-1][i]
			}
			stacked[k][i] = v
			if v > top {
				top = v
			}
		}
	}
	if top <= 0 {
		return ofCurve(p, make([]float64, n), width, height, ofPink, ofDeep, grow, 1)
	}
	grow = clamp01(grow)
	subW := width * 2
	subH := height*4 - 1
	sampleAt := func(vals []float64, x int) int {
		if n == 1 {
			if vals[0] <= 0 {
				return -1
			}
			return int(math.Round((vals[0] / top) * float64(subH) * grow))
		}
		pos := float64(x) / float64(maxInt(1, subW-1)) * float64(n-1)
		i := int(math.Floor(pos))
		if i >= n-1 {
			if vals[n-1] <= 0 {
				return -1
			}
			return int(math.Round((vals[n-1] / top) * float64(subH) * grow))
		}
		f := pos - float64(i)
		t := f * f * (3 - 2*f)
		val := vals[i] + (vals[i+1]-vals[i])*t
		if val <= 0 {
			return -1
		}
		return int(math.Round((val / top) * float64(subH) * grow))
	}
	tops := make([][]int, subW)
	for x := 0; x < subW; x++ {
		tops[x] = make([]int, layers)
		for k := 0; k < layers; k++ {
			tops[x][k] = sampleAt(stacked[k], x)
		}
	}
	rows := make([]string, height)
	for y := 0; y < height; y++ {
		var b strings.Builder
		rowRatio := float64(height-y) / float64(height)
		for x := 0; x < width; x++ {
			var dots rune
			whose := 0
			edge := false
			for dx := 0; dx < 2; dx++ {
				col := tops[x*2+dx]
				highest := col[layers-1]
				if highest < 0 {
					continue
				}
				for dy := 0; dy < 4; dy++ {
					up := (height-y)*4 - 1 - dy
					if up > highest {
						continue
					}
					dots |= ofBrailleDots[dx][dy]
					k := 0
					for k < layers-1 && col[k] < up {
						k++
					}
					if k > whose {
						whose = k
					}
					if up >= col[k]-1 {
						edge = true
					}
				}
			}
			if dots == 0 {
				b.WriteByte(' ')
				continue
			}
			ch := string(rune(0x2800) + dots)
			if p.depth == depthNone {
				b.WriteString(ch)
				continue
			}
			pair := [2][3]int{ofPink, ofDeep}
			if whose < len(colors) {
				pair = colors[whose]
			}
			tx := 0.0
			if width > 1 {
				tx = float64(x) / float64(width-1)
			}
			grad := mixRGB(pair[0], pair[1], tx)
			b.WriteString(ofRaw(p, ch, ofCurveShade(p, grad, edge, rowRatio)))
		}
		rows[y] = b.String()
	}
	return rows
}

package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// of_hero_banner.go：裸命令 `aih` 驾驶舱的 3D 立体渐变「AI HOME」Hero Banner 与实时遥测面板。
// 深底呈现极光青→靛紫→绯霞三段对角渐变 + 立体倒角光影；
// 浅底呈现宋瓷墨青→汝窑天青→群青靛蓝三段釉色渐变 + 雅灰倒角，在白底终端同样棱角分明。

var ofCockpitLogo51 = []string{
	" █████╗ ██╗    ██╗  ██╗ ██████╗ ███╗   ███╗███████╗",
	"██╔══██╗██║    ██║  ██║██╔═══██╗████╗ ████║██╔════╝",
	"███████║██║    ███████║██║   ██║██╔████╔██║█████╗  ",
	"██╔══██║██║    ██╔══██║██║   ██║██║╚██╔╝██║██╔══╝  ",
	"██║  ██║██║    ██║  ██║╚██████╔╝██║ ╚═╝ ██║███████╗",
}

var ofCockpitLogoCompact = []string{
	"▄▀█ █   █ █ █▀█ █▀▄▀█ █▀▀",
	"█▀█ █   █▀█ █▄█ █ ▀ █ ██▄",
}

func ofLerp3RGB(c0, c1, c2 [3]int, t float64) [3]int {
	if t <= 0 {
		return c0
	}
	if t >= 1 {
		return c2
	}
	if t < 0.5 {
		u := t * 2
		return [3]int{
			int(float64(c0[0]) + (float64(c1[0])-float64(c0[0]))*u),
			int(float64(c0[1]) + (float64(c1[1])-float64(c0[1]))*u),
			int(float64(c0[2]) + (float64(c1[2])-float64(c0[2]))*u),
		}
	}
	u := (t - 0.5) * 2
	return [3]int{
		int(float64(c1[0]) + (float64(c2[0])-float64(c1[0]))*u),
		int(float64(c1[1]) + (float64(c2[1])-float64(c1[1]))*u),
		int(float64(c1[2]) + (float64(c2[2])-float64(c1[2]))*u),
	}
}

func renderSculptedHeroLogo(p pickerPalette, art []string) []string {
	var c0, c1, c2, bevel0, bevel1 [3]int
	if p.lightBG {
		// 宋瓷天青墨韵：深松烟青 → 汝窑天青 → 群青靛蓝
		c0 = [3]int{12, 74, 110}
		c1 = [3]int{15, 118, 110}
		c2 = [3]int{55, 48, 163}
		bevel0 = [3]int{148, 163, 184}
		bevel1 = [3]int{129, 140, 248}
	} else {
		// 暗底极光棱镜：电光青 → 幻影靛 → 霓虹兰
		c0 = [3]int{34, 211, 238}
		c1 = [3]int{129, 140, 248}
		c2 = [3]int{244, 114, 182}
		bevel0 = [3]int{56, 86, 128}
		bevel1 = [3]int{109, 68, 148}
	}

	out := make([]string, len(art))
	rows := maxInt(1, len(art))
	for r, line := range art {
		runes := []rune(line)
		cols := maxInt(1, len(runes))
		var sb strings.Builder
		for c, ch := range runes {
			if ch == ' ' {
				sb.WriteByte(' ')
				continue
			}
			// 对角渐变因子：从左上到右下流畅过渡
			t := (float64(c)/float64(cols))*0.78 + (float64(r)/float64(rows))*0.22
			var rgb [3]int
			bold := false
			switch ch {
			case '█', '▀', '▄':
				rgb = ofLerp3RGB(c0, c1, c2, t)
				bold = true
			default:
				// 3D 倒角阴影边（╔ ╗ ═ ║ ╚ ╝）
				rgb = ofLerp3RGB(bevel0, bevel1, bevel1, t)
			}
			if p.depth == depthTruecolor {
				if bold {
					sb.WriteString(fmt.Sprintf("\x1b[1;38;2;%d;%d;%dm%c\x1b[0m", rgb[0], rgb[1], rgb[2], ch))
				} else {
					sb.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm%c\x1b[0m", rgb[0], rgb[1], rgb[2], ch))
				}
			} else {
				sb.WriteString(ofInk(p, string(ch), rgb))
			}
		}
		out[r] = sb.String()
	}
	return out
}

// renderCockpitHeroBanner 渲染全宽圆角 Hero Banner 卡片，返回卡片行及右侧可点击区域的相对坐标。
func renderCockpitHeroBanner(p pickerPalette, width int, m *cockpitModel, now time.Time) (lines []string, proxyLineIdx, searchLineIdx, rightRelX, rightW int) {
	proxyLineIdx, searchLineIdx = -1, -1
	inner := maxInt(20, width-4)

	cmdCount := 65
	if m.catalog != nil && len(m.catalog.roots) > 0 {
		cmdCount = len(m.catalog.roots)
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "local"
	}

	// 构建右侧实时遥测 5 行（严格基于真实运行态数据）
	egressLbl, rttMS, egressOK := formatResidentEgressLabel(m.snap.resident, m.snap.proxy)
	buildRightPanel := func(rw int) []string {
		// Row 0: 标语 + LIVE 印章
		seal := ofPill(p, "● LIVE", ofGood)
		if m.loading && !m.snap.loaded {
			seal = ofPill(p, ofSpinner(p, m.animFrame)+" SYNC", ofPink)
		}
		tagline := ofBold(p, "⟐ AI CONTROL PLANE")
		if rw >= 36 {
			tagline += " " + ofDimText(p, "· 智枢总台")
		}
		r0 := ofEnds(ofCut(tagline, maxInt(8, rw-ofSize(seal)-1)), seal, rw)

		// Row 1: 实时代理出口 + RTT 延迟（点击直达 proxy pool）
		var r1 string
		if egressLbl != "" {
			rttPill := ""
			if rttMS > 0 {
				rttPill = ofPill(p, fmt.Sprintf("%dms", rttMS), rttToneRGB(rttMS, egressOK))
			} else if egressOK {
				rttPill = ofPill(p, "在线", ofGood)
			}
			protoTag := ""
			if m.snap.proxy.ActiveProtocol != "" && rw >= 40 {
				protoTag = " · " + m.snap.proxy.ActiveProtocol
			}
			left := ofInk(p, "◎ ", ofGood) + ofInk(p, ofCut(egressLbl+protoTag, maxInt(8, rw-ofSize(rttPill)-4)), ofText)
			r1 = ofEnds(left, rttPill, rw)
		} else {
			r1 = ofEnds(ofDimText(p, "○ 代理出口未启用 · 点击查看代理池"), ofDimText(p, "g"), rw)
		}

		// Row 2: 账号池实时健康脉冲块条（按可用宽度精确取整块数，绝不截断出省略号）
		summaryText := fmt.Sprintf("%d/%d 账号 · %d 会话", m.snap.sidebar.AccountsOK, m.snap.sidebar.AccountsTotal, m.snap.sidebar.SessionsRunning)
		maxBlocks := minInt(12, maxInt(0, (rw-displayWidth(summaryText)-3)/2))
		tones := make([]ofTone, 0, maxBlocks)
		for i, a := range m.snap.sidebar.Accounts {
			if i >= maxBlocks {
				break
			}
			switch a.State {
			case "bad":
				tones = append(tones, ofToneBad)
			case "warn":
				tones = append(tones, ofToneWarn)
			default:
				tones = append(tones, ofToneGood)
			}
		}
		var r2 string
		if len(tones) > 0 {
			blocks := ofBlocks(p, tones, maxBlocks*2)
			r2 = ofEnds(blocks, ofDimText(p, summaryText), rw)
		} else {
			r2 = ofDimText(p, ofCut(summaryText, rw))
		}

		// Row 3: 交互式命令搜索触发条（点击弹出 Ctrl+K 全局菜单）
		promptLabel := fmt.Sprintf("❯ 检索 %d 命令与 20 工作台… Ctrl+K", cmdCount)
		if rw < 38 {
			promptLabel = "❯ 搜索命令与工作台… Ctrl+K"
		}
		r3 := ofCut(ofPill(p, ofCut(promptLabel, maxInt(10, rw-2)), ofPink), rw)

		// Row 4: 主机与实时状态
		statusNote := host + " · 本机实时只读"
		if m.notice != "" {
			statusNote = m.notice
		} else if !m.snap.loadedAt.IsZero() {
			statusNote = fmt.Sprintf("%s · 同步 %s", host, m.snap.loadedAt.Format("15:04:05"))
		}
		r4 := ofEnds(ofDimText(p, ofCut(statusNote, maxInt(8, rw-8))), ofDimText(p, now.Format("15:04")), rw)
		return []string{r0, r1, r2, r3, r4}
	}

	var body []string
	if inner >= 80 {
		// 宽屏旗舰版式：左 51 列 3D 立体渐变 AI HOME + 3 列留白 + 右侧 5 行实时遥测面板
		logo := renderSculptedHeroLogo(p, ofCockpitLogo51)
		gapW := 3
		rightW = inner - 51 - gapW
		rightRelX = 2 + 51 + gapW
		rightRows := buildRightPanel(rightW)
		body = make([]string, 5)
		gap := strings.Repeat(" ", gapW)
		for i := 0; i < 5; i++ {
			body[i] = ofPad(logo[i], 51) + gap + ofPad(rightRows[i], rightW)
		}
		proxyLineIdx = 1 + 1  // card top border + row 1
		searchLineIdx = 1 + 3 // card top border + row 3
	} else if inner >= 54 {
		// 中屏版式：5 行 3D 立体渐变 AI HOME + 下方 2 行紧凑遥测与搜索条
		logo := renderSculptedHeroLogo(p, ofCockpitLogo51)
		body = append(body, logo...)
		rightW = inner
		rightRelX = 2
		rPanel := buildRightPanel(inner)
		body = append(body, rPanel[1], rPanel[3])
		proxyLineIdx = 1 + 5
		searchLineIdx = 1 + 6
	} else {
		// 窄屏版式：2 行精致渐变小标 + 搜索条
		logo := renderSculptedHeroLogo(p, ofCockpitLogoCompact)
		body = append(body, logo...)
		rightW = inner
		rightRelX = 2
		rPanel := buildRightPanel(inner)
		body = append(body, rPanel[3])
		searchLineIdx = 1 + 2
	}

	return ofCardMeta(p, "", "", body, width, ofTonePink), proxyLineIdx, searchLineIdx, rightRelX, rightW
}

package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/nettrace"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

// of_proxy_detail_view.go：旗舰级「代理节点与 AIH 请求链路观测台」（`aih proxy pool` → d / 双击 / l 实时流）。
// 提供：
//   1. 顶部端到端代理链路横幅（节点协议/延迟/出口 IP/地理/宿主机系统代理与 TUN/引擎实时吞吐）
//   2. 3 格分段子页签：节点总览 │ 实时连接 (N) │ AIH 请求追踪 (N) + 一键切换「当前节点 / 全池实况」
//   3. 实况连接表（mihomo /connections + inFlight，交叉归因到真实 aih app 进程与 AIH Provider 账号）
//   4. AIH Provider 请求追踪账本（network_traffic_traces，支持「仅看 AIH Provider」与「仅看走代理」一键过滤）

func (m *proxyCenterModel) filteredDetailConnections(node *proxyCenterNode) []enrichedPoolConn {
	if m.traffic == nil {
		return nil
	}
	if m.detailGlobal || node == nil {
		return m.traffic.Connections
	}
	out := make([]enrichedPoolConn, 0, len(m.traffic.Connections))
	for _, ec := range m.traffic.Connections {
		if connMatchesProxyNode(ec, node) {
			out = append(out, ec)
		}
	}
	return out
}

func (m *proxyCenterModel) filteredDetailTraces(node *proxyCenterNode) []nettrace.TraceRecord {
	if m.traffic == nil {
		return nil
	}
	out := make([]nettrace.TraceRecord, 0, len(m.traffic.Traces))
	for _, tr := range m.traffic.Traces {
		if !m.detailGlobal && node != nil && !traceMatchesProxyNode(tr, node) {
			continue
		}
		if m.detailOnlyAIH && !isAIHProviderTrace(tr) {
			continue
		}
		if m.detailOnlyProxy {
			mode := strings.ToLower(strings.TrimSpace(tr.EgressMode))
			if mode != "pool" && mode != "proxy" {
				continue
			}
		}
		out = append(out, tr)
	}
	return out
}

func (m *proxyCenterModel) detailItemCount() int {
	n := m.selectedNode()
	switch m.detailTab {
	case 1:
		inf := 0
		if m.traffic != nil && m.detailGlobal {
			inf = len(m.traffic.InFlight)
		}
		return inf + len(m.filteredDetailConnections(n))
	case 2:
		return len(m.filteredDetailTraces(n))
	default:
		return 0
	}
}

func (m *proxyCenterModel) moveDetailSelection(delta int) {
	total := m.detailItemCount()
	if total <= 0 {
		m.detailSelected, m.detailScroll = 0, 0
		return
	}
	next := m.detailSelected + delta
	if next < 0 {
		next = 0
	}
	if next >= total {
		next = total - 1
	}
	m.detailSelected = next
}

func (m *proxyCenterModel) renderInspectorView(
	p pickerPalette,
	n *proxyCenterNode,
	width, room, startY int,
) []string {
	out := make([]string, 0, room)

	conns := m.filteredDetailConnections(n)
	traces := m.filteredDetailTraces(n)

	// 1. 顶部端到端代理链横幅（4 行高）
	out = append(out, m.renderInspectorBanner(p, n, conns, traces, width)...)

	// 2. 分段子页签 + 范围/过滤芯片（全部可点击）
	out = append(out, "")
	subY := startY + len(out)
	connCount := len(conns)
	if m.detailGlobal && m.traffic != nil {
		connCount += len(m.traffic.InFlight)
	}
	subItems := []ofTabItem{
		{Label: "节点总览"},
		{Label: "实时连接", Count: fmt.Sprint(connCount), HasCount: true},
		{Label: "AIH 请求追踪", Count: fmt.Sprint(len(traces)), HasCount: true},
	}

	var rightChips []ofFilterChip
	scopeLbl := "当前节点 A"
	if m.detailGlobal {
		scopeLbl = "全池实况 A"
	}
	rightChips = append(rightChips, ofFilterChip{
		Icon:   "◎",
		Label:  scopeLbl,
		Action: "pd-toggle-scope",
		Active: m.detailGlobal,
		RGB:    ofPink,
	})
	if m.detailTab == 2 {
		rightChips = append(rightChips,
			ofFilterChip{Icon: "✦", Label: "仅 AIH p", Action: "pd-toggle-aih", Active: m.detailOnlyAIH, RGB: ofDeep},
			ofFilterChip{Icon: "⇄", Label: "仅代理 e", Action: "pd-toggle-proxy", Active: m.detailOnlyProxy, RGB: ofGood},
		)
	}
	chipsStr, _ := ofRenderFilterChips(p, rightChips, 0, subY)
	chipsW := ofSize(chipsStr)
	railW := width - chipsW - 2
	if railW < 30 {
		rightChips = rightChips[:1]
		chipsStr, _ = ofRenderFilterChips(p, rightChips, 0, subY)
		chipsW = ofSize(chipsStr)
		railW = maxInt(24, width-chipsW-2)
	}
	railStr, railHits := ofRenderTabRail(p, subItems, m.detailTab, railW, 3, subY, "pdtab")
	m.actionHits = append(m.actionHits, railHits...)
	chipStartX := 3 + width - chipsW
	chipsStr, chipHits := ofRenderFilterChips(p, rightChips, chipStartX, subY)
	m.actionHits = append(m.actionHits, chipHits...)
	out = append(out, ofEnds(railStr, chipsStr, width), "")

	bodyRoom := maxInt(6, room-len(out))
	switch m.detailTab {
	case 1:
		out = append(out, m.renderInspectorLiveFlows(p, n, conns, width, bodyRoom)...)
	case 2:
		out = append(out, m.renderInspectorTraces(p, n, traces, width, bodyRoom)...)
	default:
		out = append(out, m.renderInspectorOverview(p, n, conns, traces, width, bodyRoom)...)
	}

	if len(out) > room {
		out = out[:room]
	}
	return out
}

func (m *proxyCenterModel) renderInspectorBanner(
	p pickerPalette,
	n *proxyCenterNode,
	conns []enrichedPoolConn,
	traces []nettrace.TraceRecord,
	width int,
) []string {
	inner := maxInt(20, width-4)
	arrow := "  " + ofWhisperText(p, "──▶") + "  "
	metaStr := "实时观测"
	if m.trafficLoading {
		metaStr = "采集中…"
	} else if m.traffic != nil && !m.traffic.SampledAt.IsZero() {
		metaStr = "采样 " + m.traffic.SampledAt.Format("15:04:05")
	}

	if m.detailGlobal || n == nil {
		coreName := "mihomo / sing-box"
		var upBps, downBps int64
		inFlightN := 0
		sysInfo := ""
		if m.traffic != nil {
			if m.traffic.Host.PoolCore != "" {
				coreName = m.traffic.Host.PoolCore
			}
			upBps, downBps = m.traffic.Host.UploadBps, m.traffic.Host.DownloadBps
			inFlightN = len(m.traffic.InFlight)
			var envParts []string
			if m.traffic.Host.SystemProxyEnabled {
				envParts = append(envParts, "系统代理 "+m.traffic.Host.SystemProxyURL)
			}
			if m.traffic.Host.ExternalTUNState == "active" {
				envParts = append(envParts, "外部TUN "+nonEmptyOr(m.traffic.Host.ExternalTUNOwner, "active"))
			}
			sysInfo = strings.Join(envParts, " · ")
		}
		line1 := ofHeroInk(p, "◉ 全池实况链路") + arrow +
			ofPill(p, coreName, ofPink) + arrow +
			ofPill(p, fmt.Sprintf("%d 活跃连接 · %d 进行中", len(conns), inFlightN), ofGood) + arrow +
			ofInk(p, fmt.Sprintf("↑%s ↓%s", formatNetRate(float64(upBps)), formatNetRate(float64(downBps))), ofDeep)

		sumLeft := fmt.Sprintf("近期追踪 %d 条", len(traces))
		if m.traffic != nil && m.traffic.Summary.Total > 0 {
			sumLeft = fmt.Sprintf("账本累计 %s 条（成功 %s · 均 TTFB %dms）",
				formatCommaInt64(int64(m.traffic.Summary.Total)),
				formatCommaInt64(int64(m.traffic.Summary.Succeeded)),
				m.traffic.Summary.AvgTTFBMs,
			)
		}
		line2 := ofEnds(ofDimText(p, sumLeft), ofWhisperText(p, sysInfo), inner)
		return ofCardMeta(p, "代理引擎全池实况观测", metaStr, []string{ofCut(line1, inner), line2}, width, ofTonePink)
	}

	// 单节点链路横幅
	lanePart := ofGhostChip(p, "待分配车道")
	if len(n.Lanes) > 0 {
		ln := n.Lanes[0]
		lbl := fmt.Sprintf("L%d :%s", ln.Index, ln.Port)
		if len(n.Lanes) > 1 {
			lbl += fmt.Sprintf(" (+%d)", len(n.Lanes)-1)
		}
		lanePart = ofPill(p, lbl, ofPink)
	}
	nodeTxt := n.Label
	if n.Protocol != "" {
		nodeTxt += " · " + n.Protocol
	}
	if n.ProbeOK && n.LatencyMS > 0 {
		nodeTxt += fmt.Sprintf(" · %dms", n.LatencyMS)
	}
	nodeTone := ofGood
	cardTone := ofToneGood
	if n.Blocked {
		nodeTone, cardTone = ofBad, ofToneBad
	} else if n.Cooling {
		nodeTone, cardTone = ofWarn, ofToneWarn
	} else if n.Active {
		nodeTone, cardTone = ofPink, ofTonePink
	}
	nodePart := ofPill(p, ofCut(nodeTxt, 40), nodeTone)

	exitPart := ""
	targetPart := ""
	if len(conns) > 0 {
		c0 := conns[0].Conn
		if c0.ExitIP != "" {
			ex := c0.ExitIP
			if c0.Region != "" {
				ex += " (" + c0.Region + ")"
			}
			exitPart = ofInk(p, ex, ofGood)
		}
		th := nonEmptyOr(c0.TargetHost, c0.Destination)
		if len(conns) > 1 {
			th += fmt.Sprintf(" (+%d)", len(conns)-1)
		}
		targetPart = ofBold(p, ofCut(th, 28))
	} else if n.Server != "" {
		exitPart = ofDimText(p, fmt.Sprintf("%s:%d", n.Server, n.Port))
	}

	line1 := lanePart + arrow + nodePart
	if exitPart != "" {
		line1 += arrow + exitPart
	}
	if targetPart != "" && ofSize(line1)+ofSize(arrow)+ofSize(targetPart) <= inner {
		line1 += arrow + targetPart
	}

	left2 := fmt.Sprintf("该节点实况：%d 条活跃连接 · %d 条命中追踪", len(conns), len(traces))
	if m.traffic != nil && len(conns) == 0 && len(m.traffic.Connections) > 0 {
		left2 += fmt.Sprintf("（全池另有 %d 条活跃连接 · 按 A 切换全池）", len(m.traffic.Connections))
	}
	right2 := ""
	if m.traffic != nil && m.traffic.Host.PoolCore != "" {
		right2 = fmt.Sprintf("%s · 引擎 ↑%s ↓%s", m.traffic.Host.PoolCore, formatNetRate(float64(m.traffic.Host.UploadBps)), formatNetRate(float64(m.traffic.Host.DownloadBps)))
	}
	line2 := ofEnds(ofDimText(p, ofCut(left2, maxInt(16, inner-ofSize(right2)-2))), ofWhisperText(p, right2), inner)
	return ofCardMeta(p, "代理节点链路观测", metaStr, []string{ofCut(line1, inner), line2}, width, cardTone)
}

func (m *proxyCenterModel) renderInspectorOverview(
	p pickerPalette,
	n *proxyCenterNode,
	conns []enrichedPoolConn,
	traces []nettrace.TraceRecord,
	width, bodyRoom int,
) []string {
	if n == nil {
		return ofCard(p, "节点身份与承载车道", []string{ofDimText(p, "未选中节点 · 按 A 查看全池实时流")}, width, ofToneDim)
	}
	cardInner := maxInt(6, bodyRoom-2)
	cmdExec := fmt.Sprintf("aih exec --proxy=%s -- <命令>", n.ID)
	cmdApp := fmt.Sprintf("aih app \"Google Chrome\" --proxy=%s", n.ID)

	left := ofCardSpec{
		Title: "节点身份与承载车道",
		Tone:  ofTonePink,
		Lines: func(w int) []string {
			cc := n.CountryCode
			if cc == "" || cc == "UN" {
				if parsedCC, _ := proxyregion.ParseNodeLabel(n.Label); parsedCC != "" {
					cc = strings.ToUpper(parsedCC)
				}
			}
			out := []string{
				ofHeroInk(p, ofCut(n.Label, w)),
				ofWhisperText(p, n.ID+" · "+nonEmptyOr(n.Name, "node")),
				"",
				ofDimText(p, "传输协议 ") + ofInk(p, nonEmptyOr(n.Protocol, "—"), ofPink),
				ofDimText(p, "国家代码 ") + nonEmptyOr(cc, "—"),
			}
			if n.Server != "" {
				host := n.Server
				if n.Port > 0 {
					host = fmt.Sprintf("%s:%d", host, n.Port)
				}
				out = append(out, ofDimText(p, "节点地址 ")+ofCut(host, maxInt(8, w-10)))
			}
			if len(n.PoolNames) > 0 {
				out = append(out, ofDimText(p, "归属池   ")+ofCut(strings.Join(n.PoolNames, " / "), maxInt(8, w-10)))
			}
			if len(n.Lanes) > 0 {
				out = append(out, "", ofRuleLine(p, w), ofInk(p, "承载车道与绑定应用", ofPink))
				for _, ln := range n.Lanes {
					if len(out) >= cardInner {
						break
					}
					desc := fmt.Sprintf("Lane #%d :%s (%s) → %s", ln.Index, ln.Port, ln.Strategy, nonEmptyOr(ln.Upstream, "auto"))
					out = append(out, "  "+ofInk(p, ofCut(desc, maxInt(8, w-2)), ofGood))
				}
			}
			out = append(out, "", ofRuleLine(p, w),
				ofWhisperText(p, "命令行直连该节点 (y 复制)"),
				ofInk(p, ofCut(cmdExec, w), ofPink),
				ofWhisperText(p, ofCut(cmdApp, w)),
			)
			for len(out) < cardInner {
				out = append(out, "")
			}
			if len(out) > cardInner {
				out = out[:cardInner]
			}
			return out
		},
	}

	right := ofCardSpec{
		Title: "实时连接与 AIH 请求速览",
		Tone:  ofToneGood,
		Lines: func(w int) []string {
			out := []string{}
			switch {
			case n.Active:
				out = append(out, ofDimText(p, "当前状态 ")+ofPill(p, "★ 全局出口", ofPink))
			case n.Blocked:
				out = append(out, ofDimText(p, "当前状态 ")+ofPill(p, "已拦截 · "+formatProxyBlockReason(n.BlockedReason), ofBad))
			case n.Cooling:
				out = append(out, ofDimText(p, "当前状态 ")+ofPill(p, "冷却中", ofWarn))
			default:
				out = append(out, ofDimText(p, "当前状态 ")+ofPill(p, "● 可用", ofGood))
			}
			if n.ProbeOK && n.LatencyMS > 0 {
				rttLine := ofInk(p, fmt.Sprintf("%d ms", n.LatencyMS), rttToneRGB(n.LatencyMS, true))
				if n.HandshakeMS > 0 {
					rttLine += ofWhisperText(p, fmt.Sprintf(" · 握手 %d ms", n.HandshakeMS))
				}
				out = append(out, ofDimText(p, "实测延迟 ")+rttLine)
			} else if n.ProbeError != "" {
				out = append(out, ofDimText(p, "探活报错 ")+ofInk(p, ofCut(n.ProbeError, maxInt(8, w-10)), ofBad))
			}

			// 实时连接速览
			out = append(out, "", ofRuleLine(p, w), ofEnds(ofInk(p, "活跃代理连接", ofPink), ofWhisperText(p, "按 2 查看全量"), w))
			if m.trafficLoading && m.traffic == nil {
				out = append(out, ofSpinner(p, m.animFrame)+" "+ofDimText(p, "正在采样代理内核实况流…"))
			} else if len(conns) == 0 {
				out = append(out, ofDimText(p, "当前该节点无活跃连接（按 A 切全池可看所有活跃连接）"))
			} else {
				for i, ec := range conns {
					if i >= 4 || len(out) >= cardInner-4 {
						break
					}
					host := nonEmptyOr(ec.Conn.TargetHost, ec.Conn.Destination)
					left := ofInk(p, nonEmptyOr(ec.Conn.Lane, "LIVE"), ofGood) + " " + ofBold(p, ofCut(host, maxInt(10, w-28)))
					rightTxt := ofDimText(p, ofCut(ec.OriginText, 18))
					out = append(out, ofEnds(left, rightTxt, w))
				}
			}

			// 近期 AIH Provider 追踪速览
			out = append(out, "", ofRuleLine(p, w), ofEnds(ofInk(p, "近期 AIH 追踪", ofPink), ofWhisperText(p, "按 3 查看账本"), w))
			if len(traces) == 0 {
				out = append(out, ofDimText(p, "暂无命中该节点的近期追踪（按 3 + A 查看全池 AIH Provider 追踪）"))
			} else {
				for i, tr := range traces {
					if i >= 4 || len(out) >= cardInner {
						break
					}
					stTxt, stRGB := formatTraceStatusBadge(tr)
					orig := formatTraceOrigin(tr, m.accountLabels)
					host := nonEmptyOr(tr.TargetHost, tr.Endpoint)
					left := ofInk(p, stTxt, stRGB) + " " + ofInk(p, ofCut(orig, 16), ofPink) + " " + ofDimText(p, ofCut(host, maxInt(8, w-34)))
					dur := ""
					if tr.DurationMS > 0 {
						dur = fmt.Sprintf("%dms", tr.DurationMS)
					}
					out = append(out, ofEnds(left, ofWhisperText(p, dur), w))
				}
			}

			for len(out) < cardInner {
				out = append(out, "")
			}
			if len(out) > cardInner {
				out = out[:cardInner]
			}
			return out
		},
	}

	if width >= 94 {
		return ofBeside(p, width, left, right)
	}
	res := ofBeside(p, width, left)
	res = append(res, "")
	res = append(res, ofBeside(p, width, right)...)
	if len(res) > bodyRoom {
		res = res[:bodyRoom]
	}
	return res
}

func (m *proxyCenterModel) renderInspectorLiveFlows(
	p pickerPalette,
	n *proxyCenterNode,
	conns []enrichedPoolConn,
	width, bodyRoom int,
) []string {
	inner := maxInt(20, width-4)
	cardRoom := maxInt(5, bodyRoom-2)
	title := "实时代理连接（mihomo / sing-box）"
	meta := "当前节点"
	if m.detailGlobal || n == nil {
		meta = "全池实况"
	} else {
		meta = n.Label
	}
	if m.traffic == nil && m.trafficLoading {
		return ofCardMeta(p, title, meta, []string{ofSpinner(p, m.animFrame) + " " + ofDimText(p, "正在采集代理内核实时连接…")}, width, ofTonePink)
	}

	type liveRow struct {
		isInFlight bool
		inf        nettrace.InFlightView
		ec         enrichedPoolConn
	}
	rowsData := make([]liveRow, 0, len(conns)+4)
	if m.detailGlobal && m.traffic != nil {
		for _, inf := range m.traffic.InFlight {
			rowsData = append(rowsData, liveRow{isInFlight: true, inf: inf})
		}
	}
	for _, ec := range conns {
		rowsData = append(rowsData, liveRow{isInFlight: false, ec: ec})
	}
	if len(rowsData) == 0 {
		msg := "当前节点没有正在进行的 TCP/UDP 代理连接。"
		if m.detailGlobal {
			msg = "当前代理引擎没有活跃连接（按 f 刷新或发起一次请求即可实时捕获）。"
		} else if m.traffic != nil && len(m.traffic.Connections) > 0 {
			msg = fmt.Sprintf("当前节点暂无活跃流，全池共有 %d 条活跃连接 —— 按 A 键或点击右上「当前节点 A」立即切换全池观测。", len(m.traffic.Connections))
		}
		return ofCardMeta(p, fmt.Sprintf("%s, 0", title), meta, []string{ofDimText(p, msg)}, width, ofToneDim)
	}

	if m.detailSelected >= len(rowsData) {
		m.detailSelected = len(rowsData) - 1
	}
	if m.detailSelected < 0 {
		m.detailSelected = 0
	}
	listRoom := maxInt(2, cardRoom-4)
	if m.detailSelected < m.detailScroll {
		m.detailScroll = m.detailSelected
	}
	if m.detailSelected >= m.detailScroll+listRoom {
		m.detailScroll = m.detailSelected - listRoom + 1
	}
	m.detailScroll = maxInt(0, minInt(m.detailScroll, maxInt(0, len(rowsData)-listRoom)))

	laneW := 14
	origW := minInt(26, maxInt(16, inner/5))
	nodeW := minInt(26, maxInt(16, inner/5))
	bytesW := 17
	ageW := 8
	hostW := maxInt(16, inner-2-laneW-origW-nodeW-bytesW-ageW)

	hdr := "  " +
		ofPad(ofDimText(p, "车道 / 端口"), laneW) +
		ofPad(ofDimText(p, "发起方 (App/Provider)"), origW) +
		ofPad(ofDimText(p, "目标主机 (SNI)"), hostW) +
		ofPad(ofDimText(p, "出口节点 / IP"), nodeW) +
		ofPad(ofDimText(p, "流量 ↓ / ↑"), bytesW) +
		ofLeft(ofDimText(p, "时长"), ageW)

	lines := make([]string, 0, cardRoom)
	lines = append(lines, ofCut(hdr, inner))
	end := minInt(len(rowsData), m.detailScroll+listRoom)
	for i := m.detailScroll; i < end; i++ {
		r := rowsData[i]
		sel := i == m.detailSelected
		var row string
		if r.isInFlight {
			inf := r.inf
			laneCell := ofPad(ofPill(p, "◉进行中", ofPink), laneW)
			orig := inf.Provider
			if orig == "" {
				orig, _ = formatTraceCategoryLabel(inf.Category)
			} else {
				orig = ofBrandOf(orig).sign + " " + ofBrandOf(orig).name
			}
			origCell := ofPad(ofInk(p, ofCut(orig, origW-1), ofPink), origW)
			hostCell := ofPad(ofHeroInk(p, ofCut(nonEmptyOr(inf.TargetHost, inf.Endpoint), hostW-1)), hostW)
			nodeCell := ofPad(ofDimText(p, ofCut(nonEmptyOr(terminalRegionLabel(inf.EgressNodeName), inf.EgressMode), nodeW-1)), nodeW)
			bytesCell := ofPad(ofInk(p, fmt.Sprintf("↓%s ↑%s", formatNetBytes(inf.RxBytes), formatNetBytes(inf.TxBytes)), ofGood), bytesW)
			ageCell := ofLeft(ofDimText(p, fmt.Sprintf("%dms", inf.ElapsedMS)), ageW)
			row = ofCursor(p, sel) + laneCell + origCell + hostCell + nodeCell + bytesCell + ageCell
		} else {
			ec := r.ec
			c := ec.Conn
			laneTxt := nonEmptyOr(c.Lane, "POOL")
			if ec.Port != "" {
				laneTxt += " :" + ec.Port
			}
			laneCell := ofPad(ofInk(p, ofCut(laneTxt, laneW-1), ofPink), laneW)
			origRGB := ofDim
			if ec.OriginKind == "app" {
				origRGB = ofGood
			} else if ec.OriginKind == "provider" {
				origRGB = ofPink
			}
			origCell := ofPad(ofInk(p, ofCut(ec.OriginText, origW-1), origRGB), origW)
			host := nonEmptyOr(c.TargetHost, c.Destination)
			hostCell := ofPad(ofBold(p, ofCut(host, hostW-1)), hostW)
			nodeTxt := ec.CleanLabel
			if c.ExitIP != "" {
				nodeTxt = c.ExitIP + " " + nodeTxt
			}
			nodeCell := ofPad(ofDimText(p, ofCut(nodeTxt, nodeW-1)), nodeW)
			bytesCell := ofPad(ofInk(p, "↓"+formatNetBytes(c.Download), ofGood)+" "+ofDimText(p, "↑"+formatNetBytes(c.Upload)), bytesW)
			age := "—"
			if c.StartedAtMS > 0 {
				age = formatDeskDuration(time.Since(time.UnixMilli(c.StartedAtMS)))
			}
			ageCell := ofLeft(ofWhisperText(p, age), ageW)
			row = ofCursor(p, sel) + laneCell + origCell + hostCell + nodeCell + bytesCell + ageCell
		}
		lines = append(lines, ofPick(sel, ofCut(row, inner)))
	}
	for len(lines) < cardRoom-3 {
		lines = append(lines, "")
	}

	// 底部选中连接完整明细条
	selR := rowsData[m.detailSelected]
	var d1, d2 string
	if selR.isInFlight {
		inf := selR.inf
		d1 = ofEnds(
			ofPill(p, "进行中请求", ofPink)+" "+ofHeroInk(p, ofCut(inf.Method+" "+inf.TargetHost+inf.Endpoint, maxInt(14, inner-32))),
			ofWhisperText(p, fmt.Sprintf("#%d/%d · %s", m.detailSelected+1, len(rowsData), inf.Model)),
			inner,
		)
		d2 = ofDimText(p, ofCut(fmt.Sprintf("Provider: %s · 账号: %s · 出口: %s · 已耗时 %dms", nonEmptyOr(inf.Provider, "—"), nonEmptyOr(m.accountLabels[inf.AccountRef], inf.AccountRef), nonEmptyOr(inf.EgressProxy, inf.EgressMode), inf.ElapsedMS), inner))
	} else {
		ec := selR.ec
		c := ec.Conn
		d1 = ofEnds(
			ofPill(p, strings.ToUpper(nonEmptyOr(c.Network, "TCP")), ofGood)+" "+ofHeroInk(p, ofCut(nonEmptyOr(c.Destination, c.TargetHost), maxInt(14, inner-36))),
			ofWhisperText(p, fmt.Sprintf("#%d/%d · 链路 [%s]", m.detailSelected+1, len(rowsData), strings.Join(c.Chains, " → "))),
			inner,
		)
		parts := []string{"归属: " + ec.OriginText}
		if ec.AppPID > 0 {
			parts = append(parts, fmt.Sprintf("PID %d", ec.AppPID))
		}
		if c.ExitIP != "" {
			parts = append(parts, fmt.Sprintf("出口IP %s (%s)", c.ExitIP, nonEmptyOr(c.Region, "—")))
		}
		parts = append(parts, fmt.Sprintf("实时速率 ↓%s ↑%s", formatNetRate(float64(c.DownloadBps)), formatNetRate(float64(c.UploadBps))))
		d2 = ofDimText(p, ofCut(strings.Join(parts, "  ·  "), inner))
	}
	lines = append(lines, ofRuleLine(p, inner), d1, d2)
	return ofCardMeta(p, fmt.Sprintf("%s, %d", title, len(rowsData)), meta, lines, width, ofTonePink)
}

func (m *proxyCenterModel) renderInspectorTraces(
	p pickerPalette,
	n *proxyCenterNode,
	traces []nettrace.TraceRecord,
	width, bodyRoom int,
) []string {
	cardRoom := maxInt(5, bodyRoom-2)
	meta := "全池 AIH 追踪"
	if !m.detailGlobal && n != nil {
		meta = n.Label
	}
	if m.detailOnlyAIH {
		meta += " · 仅 AIH Provider"
	}
	if m.detailOnlyProxy {
		meta += " · 仅走代理"
	}
	if m.traffic == nil && m.trafficLoading {
		return ofCardMeta(p, "AIH Provider 与代理请求追踪", meta, []string{ofSpinner(p, m.animFrame) + " " + ofDimText(p, "正在读取 network_traffic_traces 账本…")}, width, ofTonePink)
	}
	if len(traces) == 0 {
		msg := "当前节点暂无命中追踪记录 —— 按 A 切换「全池实况」可查看全部 AIH Provider 请求，或按 p/e 放宽过滤条件。"
		if m.detailGlobal {
			msg = "当前筛选条件下暂无追踪记录 —— 按 p / e 切换过滤，或按 f 刷新。"
		}
		return ofCardMeta(p, "AIH Provider 与代理请求追踪, 0", meta, []string{ofDimText(p, msg)}, width, ofToneDim)
	}
	return renderTraceLedgerCard(p, fmt.Sprintf("AIH Provider 与代理请求追踪, %d", len(traces)), meta, traces, m.accountLabels, &m.detailSelected, &m.detailScroll, width, cardRoom)
}

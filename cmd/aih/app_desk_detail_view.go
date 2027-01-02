package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/nettrace"
)

// app_desk_detail_view.go：旗舰级「应用实况与端到端链路诊断」详情视图（`aih app` → Enter/d/双击）。
// 提供：
//   1. 顶部端到端链路可视化图 + 内核级套接字核验结论（明确是否走代理 / 0 旁路 / 走系统代理或 TUN / 走 AIH 网关）
//   2. 3 格可点击分段子页签：链路总览 │ 进程实时请求 (N) │ AIH Provider 追踪 (N)
//   3. 进程树资源、lsof 内核套接字明细、mihomo 实况流 SNI 与 network_traffic_traces 请求账本联动

func appDeskDetailView(
	p pickerPalette,
	state *appDeskState,
	inst *appsessions.Instance,
	width, room, startY int,
) []string {
	if inst == nil {
		return ofCard(p, "应用详情", []string{ofDimText(p, "未选中运行实例")}, width, ofToneDim)
	}
	node, proto, rttMS, probeOK, laneDesc := resolveInstanceProxyInfo(*inst, state.pool, state.proxy, state.tcpRTT)
	acct := state.accountLabels[strings.TrimSpace(inst.AccountRef)]
	var metrics instanceLiveMetrics
	if state.traffic != nil {
		metrics = state.traffic.ByInstance[inst.ID]
	}

	var insp *appInspectSnapshot
	if state.inspect != nil && state.inspect.InstanceID == inst.ID {
		insp = state.inspect
	}

	out := make([]string, 0, room)

	// 1. 顶部端到端链路核验横幅卡片（4 行高，一眼看懂是否真的走了代理！）
	bannerLines := appDeskRenderRouteBanner(p, state, *inst, insp, node, proto, rttMS, width)
	out = append(out, bannerLines...)

	// 2. 详情子页分段标签轨道（支持点击、1/2/3、Tab、←/→）
	out = append(out, "")
	subTabY := startY + len(out)
	sockTotal := 0
	traceTotal := 0
	if insp != nil {
		sockTotal = len(insp.LiveFlows) + len(insp.Sockets)
		traceTotal = len(insp.Traces)
	}
	subItems := []ofTabItem{
		{Label: "链路总览"},
		{Label: "进程实时请求", Count: fmt.Sprint(sockTotal), HasCount: true},
		{Label: "AIH Provider 追踪", Count: fmt.Sprint(traceTotal), HasCount: true},
	}
	subHint := ofWhisperText(p, "1-3/Tab 切页 · ↑↓ 滚动 · f 刷新 · g 代理池")
	if state.inspectLoading {
		subHint = ofSpinner(p, state.frame) + " " + ofDimText(p, "正在核验内核套接字与请求流…")
	}
	railW := width - ofSize(subHint) - 2
	if railW < 34 {
		subHint = ""
		railW = width
	}
	railStr, railHits := ofRenderTabRail(p, subItems, state.detailTab, railW, 3, subTabY, "dtab")
	state.actionHits = append(state.actionHits, railHits...)
	out = append(out, ofEnds(railStr, subHint, width), "")

	bodyRoom := maxInt(6, room-len(out))
	switch state.detailTab {
	case 1:
		out = append(out, appDeskRenderProcessSocketsTab(p, state, *inst, insp, width, bodyRoom)...)
	case 2:
		out = append(out, appDeskRenderProviderTracesTab(p, state, *inst, insp, width, bodyRoom)...)
	default:
		out = append(out, appDeskRenderOverviewTab(p, state, *inst, insp, node, proto, rttMS, probeOK, laneDesc, acct, metrics, width, bodyRoom)...)
	}

	if len(out) > room {
		out = out[:room]
	}
	return out
}

func appDeskRenderRouteBanner(
	p pickerPalette,
	state *appDeskState,
	inst appsessions.Instance,
	insp *appInspectSnapshot,
	node, proto string,
	rttMS int64,
	width int,
) []string {
	inner := maxInt(20, width-4)
	port := proxyPort(inst.ProxyURL)
	procCount := len(inst.PIDs)
	if insp != nil && len(insp.Procs) > procCount {
		procCount = len(insp.Procs)
	}
	rootPID := 0
	if len(inst.PIDs) > 0 {
		rootPID = inst.PIDs[0]
	}
	provID := inferAppProviderID(inst)
	appTag := ofBrandBadge(p, provID) + " " + ofHeroInk(p, inst.Name)
	if rootPID > 0 {
		appTag += " " + ofWhisperText(p, fmt.Sprintf("PID %d(%d进程)", rootPID, maxInt(1, procCount)))
	}
	arrow := "  " + ofWhisperText(p, "──▶") + "  "

	var hop2, hop3, hop4 string
	if inst.Proxied {
		lLabel := ":" + nonEmptyOr(port, "proxy")
		if ln, ok := state.pool.ByPort[port]; ok {
			lLabel = fmt.Sprintf("L%d :%s", ln.Index, port)
		}
		hop2 = ofPill(p, lLabel, ofPink)
		exitTxt := nonEmptyOr(node, sanitizeProxyURL(inst.ProxyURL))
		if proto != "" {
			exitTxt += " · " + proto
		}
		if rttMS > 0 {
			exitTxt += fmt.Sprintf(" · %dms", rttMS)
		}
		hop3 = ofPill(p, ofCut(exitTxt, 44), ofGood)
		targetHost := ""
		if insp != nil && len(insp.LiveFlows) > 0 {
			targetHost = nonEmptyOr(insp.LiveFlows[0].Conn.TargetHost, insp.LiveFlows[0].Conn.Destination)
			if len(insp.LiveFlows) > 1 {
				targetHost += fmt.Sprintf(" (+%d)", len(insp.LiveFlows)-1)
			}
		} else if ln, ok := state.pool.ByPort[port]; ok && ln.Upstream != "" {
			targetHost = ln.Upstream
		}
		if targetHost != "" {
			hop4 = ofInk(p, ofCut(targetHost, 28), ofText)
		}
	} else if insp != nil && (insp.SysProxyConns > 0 || insp.TUNConns > 0) {
		via := "系统代理"
		if insp.SysProxyConns > 0 && insp.Host.SystemProxyURL != "" {
			via = "系统代理 :" + proxyPort(insp.Host.SystemProxyURL)
		}
		if insp.TUNConns > 0 {
			via = nonEmptyOr(insp.Host.ExternalTUNOwner, "外部 TUN") + " TUN"
		}
		hop2 = ofPill(p, via, ofWarn)
		hop3 = ofDimText(p, "宿主机网络出口")
	} else if insp != nil && insp.GatewayConns > 0 {
		hop2 = ofPill(p, "AIH 本地网关", ofPink)
		hop3 = ofDimText(p, "由 AIH Server 路由")
	} else {
		hop2 = ofGhostChip(p, "本机直连")
		hop3 = ofDimText(p, "系统默认网络")
	}

	chain := appTag + arrow + hop2
	if hop3 != "" {
		chain += arrow + hop3
	}
	if hop4 != "" && ofSize(chain)+ofSize(arrow)+ofSize(hop4) <= inner {
		chain += arrow + hop4
	}

	// 第二行：核验结论 + 内核套接字分类计数
	verdictPill := ofPill(p, ofSpinner(p, state.frame)+" 正在核验进程内核套接字与代理流…", ofPink)
	breakdown := ""
	cardTone := ofTonePink
	metaStr := "实时核验"
	if insp != nil {
		verdictPill = ofPill(p, insp.VerdictText, insp.VerdictRGB)
		switch insp.VerdictRGB {
		case ofGood:
			cardTone = ofToneGood
		case ofBad:
			cardTone = ofToneBad
		case ofWarn:
			cardTone = ofToneWarn
		default:
			cardTone = ofTonePink
		}
		metaStr = "采样 " + insp.SampledAt.Format("15:04:05")
		parts := []string{
			fmt.Sprintf("AIH代理 %d", insp.ProxiedConns),
			fmt.Sprintf("旁路 %d", insp.BypassConns),
		}
		if insp.GatewayConns > 0 {
			parts = append(parts, fmt.Sprintf("网关 %d", insp.GatewayConns))
		}
		if insp.SysProxyConns+insp.TUNConns > 0 {
			parts = append(parts, fmt.Sprintf("系统/TUN %d", insp.SysProxyConns+insp.TUNConns))
		}
		if insp.DirectConns > 0 {
			parts = append(parts, fmt.Sprintf("直连 %d", insp.DirectConns))
		}
		parts = append(parts, fmt.Sprintf("IPC/监听 %d", insp.LocalIPCConns+insp.ListenConns))
		breakdown = ofWhisperText(p, strings.Join(parts, " · "))
	}
	line2 := ofEnds(verdictPill, breakdown, inner)
	return ofCardMeta(p, "端到端链路核验", metaStr, []string{ofCut(chain, inner), line2}, width, cardTone)
}

func appDeskRenderOverviewTab(
	p pickerPalette,
	state *appDeskState,
	inst appsessions.Instance,
	insp *appInspectSnapshot,
	node, proto string,
	rttMS int64,
	probeOK bool,
	laneDesc, acct string,
	metrics instanceLiveMetrics,
	width, bodyRoom int,
) []string {
	cardInnerRoom := maxInt(6, bodyRoom-2)
	leftSpec := ofCardSpec{
		Title: "实例身份与进程树",
		Tone:  ofToneDim,
		Lines: func(w int) []string {
			out := []string{
				ofHeroInk(p, inst.Name) + "  " + ofWhisperText(p, "("+inst.Kind+")"),
				ofDimText(p, "状态    ") + ofInk(p, inst.Status, ofGood) + "  " + ofWhisperText(p, "·") + "  运行 " + formatDeskDuration(time.Since(time.UnixMilli(inst.StartedAtMs))),
			}
			if acct != "" {
				out = append(out, ofDimText(p, "绑定账号 ")+ofInk(p, ofCut(acct, maxInt(8, w-9)), ofText))
			}
			if metrics.RSSBytes > 0 {
				out = append(out, ofDimText(p, "资源占用 ")+ofBold(p, fmt.Sprintf("CPU %.1f%%", metrics.CPUPct))+"  "+ofWhisperText(p, "·")+"  内存 "+formatMemBytes(metrics.RSSBytes))
			}
			if strings.TrimSpace(inst.Path) != "" {
				out = append(out, ofDimText(p, "程序路径 ")+ofCut(ofTildePath(inst.Path), maxInt(8, w-9)))
			}
			if strings.TrimSpace(inst.ProfileDir) != "" {
				out = append(out, ofDimText(p, "配置目录 ")+ofCut(ofTildePath(inst.ProfileDir), maxInt(8, w-9)))
			}
			out = append(out, ofDimText(p, "启动时间 ")+time.UnixMilli(inst.StartedAtMs).Format("2006-01-02 15:04:05"))

			// 实时进程树明细
			out = append(out, "", ofRuleLine(p, w), ofInk(p, "活跃进程树", ofPink)+"  "+ofWhisperText(p, "PROCESS TREE"))
			if insp != nil && len(insp.Procs) > 0 {
				maxShow := maxInt(2, cardInnerRoom-len(out))
				for i, pr := range insp.Procs {
					if i >= maxShow {
						out = append(out, ofWhisperText(p, fmt.Sprintf("  … 另有 %d 个子进程", len(insp.Procs)-maxShow)))
						break
					}
					branch := "├─ "
					if i == len(insp.Procs)-1 || i == maxShow-1 {
						branch = "└─ "
					}
					left := ofWhisperText(p, branch) + ofBold(p, fmt.Sprintf("%d", pr.PID)) + " " + ofInk(p, ofCut(pr.Command, maxInt(8, w-26)), ofText)
					right := ofWhisperText(p, fmt.Sprintf("%.1f%% · %s", pr.CPUPct, formatMemBytes(pr.RSSBytes)))
					out = append(out, ofEnds(left, right, w))
				}
			} else if len(inst.PIDs) > 0 {
				parts := make([]string, 0, len(inst.PIDs))
				for _, pid := range inst.PIDs {
					parts = append(parts, fmt.Sprint(pid))
				}
				out = append(out, ofDimText(p, "PID: "+strings.Join(parts, ", ")))
			}
			for len(out) < cardInnerRoom {
				out = append(out, "")
			}
			if len(out) > cardInnerRoom {
				out = out[:cardInnerRoom]
			}
			return out
		},
	}

	rightSpec := ofCardSpec{
		Title: "代理出口与实时请求速览",
		Tone:  ofToneGood,
		Lines: func(w int) []string {
			var out []string
			if inst.Proxied {
				out = append(out,
					ofDimText(p, "代理出口 ")+ofHeroInk(p, ofCut(nonEmptyOr(node, sanitizeProxyURL(inst.ProxyURL)), maxInt(8, w-9))),
					ofDimText(p, "协议延迟 ")+ofInk(p, nonEmptyOr(proto, "http/socks"), ofPink)+"  "+ofWhisperText(p, "·")+"  "+ofInk(p, formatRTTShort(rttMS), rttToneRGB(rttMS, probeOK))+"  "+ofWhisperText(p, "·")+"  "+ofDimText(p, sanitizeProxyURL(inst.ProxyURL)),
				)
				if laneDesc != "" {
					out = append(out, ofDimText(p, "车道策略 ")+ofInk(p, ofCut(laneDesc, maxInt(8, w-9)), ofText))
				}
				exitIP := inst.EgressIP
				region := ""
				if insp != nil && len(insp.LiveFlows) > 0 {
					if exitIP == "" {
						exitIP = insp.LiveFlows[0].Conn.ExitIP
					}
					region = insp.LiveFlows[0].Conn.Region
				}
				if exitIP != "" {
					ipLine := exitIP
					if region != "" {
						ipLine += " (" + region + ")"
					}
					out = append(out, ofDimText(p, "出口公网 ")+ofInk(p, ofCut(ipLine, maxInt(8, w-9)), ofGood))
				}
			} else {
				out = append(out,
					ofDimText(p, "代理模式 ")+ofGhostChip(p, "本机直连（未绑定 AIH 代理）"),
				)
				if insp != nil && (insp.Host.SystemProxyEnabled || insp.Host.ExternalTUNState == "active") {
					envNotes := []string{}
					if insp.Host.SystemProxyEnabled {
						envNotes = append(envNotes, "系统代理 "+insp.Host.SystemProxyURL)
					}
					if insp.Host.ExternalTUNState == "active" {
						envNotes = append(envNotes, "外部TUN "+nonEmptyOr(insp.Host.ExternalTUNOwner, "active"))
					}
					out = append(out, ofDimText(p, "宿主机层 ")+ofInk(p, ofCut(strings.Join(envNotes, " · "), maxInt(8, w-9)), ofWarn))
				}
			}
			if metrics.HasNet {
				netLine := ofInk(p, "↓"+formatNetBytes(metrics.BytesIn), ofPink) + " " + ofInk(p, "↑"+formatNetBytes(metrics.BytesOut), ofDeep)
				if metrics.HasRate && (metrics.RateInBPS+metrics.RateOutBPS > 1) {
					netLine += "  " + ofWhisperText(p, "·") + "  " + ofInk(p, "↓"+formatNetRate(metrics.RateInBPS), ofGood)
				}
				out = append(out, ofDimText(p, "流量统计 ")+netLine)
			}

			// 实况请求速览（优先显示 mihomo SNI 实况流 + 非 IPC 套接字 + 最近 AIH Trace）
			out = append(out, "", ofRuleLine(p, w), ofEnds(ofInk(p, "实时外连与近期请求", ofPink), ofWhisperText(p, "按 2 / 3 查看全量"), w))
			if insp == nil {
				out = append(out, ofSpinner(p, state.frame)+" "+ofDimText(p, "正在采集中…"))
			} else {
				shown := 0
				for _, fl := range insp.LiveFlows {
					if len(out) >= cardInnerRoom {
						break
					}
					host := nonEmptyOr(fl.Conn.TargetHost, fl.Conn.Destination)
					left := ofPill(p, "实时流", ofGood) + " " + ofBold(p, ofCut(host, maxInt(10, w-26)))
					right := ofDimText(p, fmt.Sprintf("↓%s ↑%s", formatNetBytes(fl.Conn.Download), formatNetBytes(fl.Conn.Upload)))
					out = append(out, ofEnds(left, right, w))
					shown++
				}
				for _, sk := range insp.Sockets {
					if len(out) >= cardInnerRoom || shown >= 4 {
						break
					}
					if sk.RouteKind == sockRouteLocalIPC || sk.RouteKind == sockRouteListen {
						continue
					}
					left := formatSocketRoutePill(p, sk) + " " + ofInk(p, ofCut(sk.Command+" → "+sk.Remote, maxInt(10, w-24)), ofText)
					right := ofWhisperText(p, sk.State)
					out = append(out, ofEnds(left, right, w))
					shown++
				}
				for _, tr := range insp.Traces {
					if len(out) >= cardInnerRoom || shown >= 6 {
						break
					}
					stTxt, stRGB := formatTraceStatusBadge(tr)
					rtTxt, rtRGB := formatTraceRouteLabel(tr)
					host := nonEmptyOr(tr.TargetHost, tr.Endpoint)
					left := ofInk(p, stTxt, stRGB) + " " + ofInk(p, ofCut(host, maxInt(10, w-30)), ofText)
					right := ofInk(p, ofCut(rtTxt, 22), rtRGB)
					out = append(out, ofEnds(left, right, w))
					shown++
				}
				if shown == 0 {
					out = append(out, ofDimText(p, "当前无活跃外网连接或近期追踪记录（本地 IPC/监听已收拢至「进程实时请求」页）"))
				}
			}

			for len(out) < cardInnerRoom {
				out = append(out, "")
			}
			if len(out) > cardInnerRoom {
				out = out[:cardInnerRoom]
			}
			return out
		},
	}

	if width >= 94 {
		return ofBeside(p, width, leftSpec, rightSpec)
	}
	res := ofBeside(p, width, leftSpec)
	res = append(res, "")
	res = append(res, ofBeside(p, width, rightSpec)...)
	if len(res) > bodyRoom {
		res = res[:bodyRoom]
	}
	return res
}

func appDeskRenderProcessSocketsTab(
	p pickerPalette,
	state *appDeskState,
	inst appsessions.Instance,
	insp *appInspectSnapshot,
	width, bodyRoom int,
) []string {
	inner := maxInt(20, width-4)
	cardRoom := maxInt(4, bodyRoom-2)
	if insp == nil {
		return ofCard(p, "进程实时请求与内核套接字", []string{ofSpinner(p, state.frame) + " " + ofDimText(p, "正在执行进程树内核套接字与代理流采集…")}, width, ofTonePink)
	}

	type combinedRow struct {
		isFlow bool
		flow   enrichedPoolConn
		sock   procSocketEntry
	}
	rowsData := make([]combinedRow, 0, len(insp.LiveFlows)+len(insp.Sockets))
	for _, fl := range insp.LiveFlows {
		rowsData = append(rowsData, combinedRow{isFlow: true, flow: fl})
	}
	for _, sk := range insp.Sockets {
		rowsData = append(rowsData, combinedRow{isFlow: false, sock: sk})
	}
	if len(rowsData) == 0 {
		msg := "该进程树当前没有活跃的网络套接字。"
		if !insp.SocketAvail {
			msg = "当前平台或权限下未能采集到进程套接字（可通过「AIH Provider 追踪」查看服务端追踪记录）。"
		}
		return ofCard(p, "进程实时请求与内核套接字, 0", []string{ofDimText(p, msg)}, width, ofToneDim)
	}

	if state.detailSelected >= len(rowsData) {
		state.detailSelected = len(rowsData) - 1
	}
	if state.detailSelected < 0 {
		state.detailSelected = 0
	}
	listRoom := maxInt(2, cardRoom-2) // 1 header + 1 footer summary
	if state.detailSelected < state.detailScroll {
		state.detailScroll = state.detailSelected
	}
	if state.detailSelected >= state.detailScroll+listRoom {
		state.detailScroll = state.detailSelected - listRoom + 1
	}
	state.detailScroll = maxInt(0, minInt(state.detailScroll, maxInt(0, len(rowsData)-listRoom)))

	// 列宽紧凑分配
	procW := 18
	verdictW := 14
	stateW := 12
	addrW := minInt(40, maxInt(22, (inner-procW-verdictW-stateW-6)/2))
	noteW := maxInt(14, inner-4-procW-verdictW-addrW-stateW)

	hdr := "  " +
		ofPad(ofDimText(p, "来源 / 进程"), procW) +
		ofPad(ofDimText(p, "链路判定"), verdictW) +
		ofPad(ofDimText(p, "连接 / 目标主机"), addrW) +
		ofPad(ofDimText(p, "代理穿透与出口归属"), noteW) +
		ofLeft(ofDimText(p, "状态/流量"), stateW)

	lines := make([]string, 0, cardRoom)
	lines = append(lines, ofCut(hdr, inner))
	end := minInt(len(rowsData), state.detailScroll+listRoom)
	for i := state.detailScroll; i < end; i++ {
		r := rowsData[i]
		sel := i == state.detailSelected
		var line string
		if r.isFlow {
			fl := r.flow
			src := ofPad(ofInk(p, "◉ "+nonEmptyOr(fl.Conn.Lane, ":"+fl.Port), ofPink), procW)
			verd := ofPad(ofPill(p, "✓ 代理透传", ofGood), verdictW)
			host := nonEmptyOr(fl.Conn.TargetHost, fl.Conn.Destination)
			addr := ofPad(ofBold(p, ofCut(host, addrW-1)), addrW)
			noteTxt := fl.CleanLabel
			if fl.Conn.ExitIP != "" {
				noteTxt += " · " + fl.Conn.ExitIP
			}
			note := ofPad(ofInk(p, ofCut(noteTxt, noteW-1), ofGood), noteW)
			st := ofLeft(ofInk(p, "↓"+formatNetBytes(fl.Conn.Download), ofPink), stateW)
			line = ofCursor(p, sel) + src + verd + addr + note + st
		} else {
			sk := r.sock
			src := ofPad(ofInk(p, ofCut(fmt.Sprintf("%s(%d)", sk.Command, sk.PID), procW-1), ofText), procW)
			verd := ofPad(formatSocketRoutePill(p, sk), verdictW)
			connStr := sk.Local
			if sk.Remote != "" {
				connStr = shortLoopbackAddr(sk.Local) + "→" + shortLoopbackAddr(sk.Remote)
			}
			addr := ofPad(ofDimText(p, ofCut(connStr, addrW-1)), addrW)
			noteColor := ofDim
			switch sk.RouteKind {
			case sockRouteAIHProxy:
				noteColor = ofGood
			case sockRouteBypass:
				noteColor = ofBad
			case sockRouteAIHGateway:
				noteColor = ofPink
			case sockRouteSysProxy, sockRouteExternalTUN:
				noteColor = ofWarn
			}
			note := ofPad(ofInk(p, ofCut(sk.RouteNote, noteW-1), noteColor), noteW)
			st := ofLeft(ofWhisperText(p, nonEmptyOr(sk.State, sk.Proto)), stateW)
			line = ofCursor(p, sel) + src + verd + addr + note + st
		}
		lines = append(lines, ofPick(sel, ofCut(line, inner)))
	}
	for len(lines) < cardRoom-1 {
		lines = append(lines, "")
	}
	summary := fmt.Sprintf("共 %d 条代理实况流 + %d 条内核套接字 · 第 %d/%d 条 · ↑↓ 滚动 · f 刷新", len(insp.LiveFlows), len(insp.Sockets), state.detailSelected+1, len(rowsData))
	lines = append(lines, ofWhisperText(p, ofCut(summary, inner)))
	return ofCardMeta(p, fmt.Sprintf("进程实时请求与内核套接字, %d", len(rowsData)), inst.Name, lines, width, ofTonePink)
}

func appDeskRenderProviderTracesTab(
	p pickerPalette,
	state *appDeskState,
	inst appsessions.Instance,
	insp *appInspectSnapshot,
	width, bodyRoom int,
) []string {
	cardRoom := maxInt(5, bodyRoom-2)
	if insp == nil {
		return ofCard(p, "AIH Provider 请求追踪", []string{ofSpinner(p, state.frame) + " " + ofDimText(p, "正在拉取 AIH 服务端请求追踪账本…")}, width, ofTonePink)
	}
	if len(insp.Traces) == 0 {
		msg := "暂无匹配该实例账号或代理端口的 AIH Provider 追踪记录。"
		if !insp.TraceAvail {
			msg = "未连上本机 AIH Server 管理接口，无法读取 network_traffic_traces。"
		}
		return ofCard(p, "AIH Provider 请求追踪, 0", []string{ofDimText(p, msg), "", ofWhisperText(p, "提示：经由 aih server 中继或绑定端口的请求会自动记录于此；纯原生直连可切换到「进程实时请求」核验套接字。")}, width, ofToneDim)
	}
	return renderTraceLedgerCard(p, fmt.Sprintf("AIH Provider 请求追踪, %d", len(insp.Traces)), inst.Name, insp.Traces, state.accountLabels, &state.detailSelected, &state.detailScroll, width, cardRoom)
}

// renderTraceLedgerCard 是 app 详情与 proxy 详情共用的高精度请求追踪账本卡片（含底部选中行完整链路拆解条）。
func renderTraceLedgerCard(
	p pickerPalette,
	title, meta string,
	traces []nettrace.TraceRecord,
	accountLabels map[string]string,
	selPtr, scrollPtr *int,
	width, cardRoom int,
) []string {
	inner := maxInt(20, width-4)
	if len(traces) == 0 {
		return ofCardMeta(p, title, meta, []string{ofDimText(p, "当前筛选下暂无请求追踪记录")}, width, ofToneDim)
	}
	if *selPtr >= len(traces) {
		*selPtr = len(traces) - 1
	}
	if *selPtr < 0 {
		*selPtr = 0
	}

	// 顶部 1 行表头 + 底部 3 行（细线 + 选中请求完整详情 2 行）
	listRoom := maxInt(2, cardRoom-4)
	if *selPtr < *scrollPtr {
		*scrollPtr = *selPtr
	}
	if *selPtr >= *scrollPtr+listRoom {
		*scrollPtr = *selPtr - listRoom + 1
	}
	*scrollPtr = maxInt(0, minInt(*scrollPtr, maxInt(0, len(traces)-listRoom)))

	timeW := 9
	originW := minInt(22, maxInt(14, inner/6))
	modelW := minInt(20, maxInt(12, inner/7))
	statusW := 9
	durW := 9
	routeW := minInt(28, maxInt(18, inner/4))
	hostW := maxInt(14, inner-2-timeW-originW-modelW-routeW-statusW-durW)

	hdr := "  " +
		ofPad(ofDimText(p, "时间"), timeW) +
		ofPad(ofDimText(p, "发起方 / 类别"), originW) +
		ofPad(ofDimText(p, "模型 / 方法"), modelW) +
		ofPad(ofDimText(p, "目标主机"), hostW) +
		ofPad(ofDimText(p, "实际出口链路"), routeW) +
		ofPad(ofDimText(p, "状态"), statusW) +
		ofLeft(ofDimText(p, "耗时"), durW)

	lines := make([]string, 0, cardRoom)
	lines = append(lines, ofCut(hdr, inner))
	end := minInt(len(traces), *scrollPtr+listRoom)
	for i := *scrollPtr; i < end; i++ {
		tr := traces[i]
		sel := i == *selPtr
		ts := "—"
		if tr.TimestampMS > 0 {
			ts = time.UnixMilli(tr.TimestampMS).Format("15:04:05")
		}
		origin := formatTraceOrigin(tr, accountLabels)
		_, catRGB := formatTraceCategoryLabel(tr.Category)
		if tr.Provider != "" {
			origin = ofBrandOf(tr.Provider).sign + " " + origin
			catRGB = ofBrandOf(tr.Provider).color
		}
		mdl := tr.Model
		if mdl == "" {
			mdl = strings.TrimSpace(tr.Method + " " + tr.Transport)
		}
		host := nonEmptyOr(tr.TargetHost, tr.Endpoint)
		rtTxt, rtRGB := formatTraceRouteLabel(tr)
		stTxt, stRGB := formatTraceStatusBadge(tr)
		durTxt := "—"
		if tr.DurationMS > 0 {
			if tr.DurationMS >= 1000 {
				durTxt = fmt.Sprintf("%.1fs", float64(tr.DurationMS)/1000)
			} else {
				durTxt = fmt.Sprintf("%dms", tr.DurationMS)
			}
		}
		row := ofCursor(p, sel) +
			ofPad(ofWhisperText(p, ts), timeW) +
			ofPad(ofInk(p, ofCut(origin, originW-1), catRGB), originW) +
			ofPad(ofDimText(p, ofCut(mdl, modelW-1)), modelW) +
			ofPad(ofInk(p, ofCut(host, hostW-1), ofText), hostW) +
			ofPad(ofInk(p, ofCut(rtTxt, routeW-1), rtRGB), routeW) +
			ofPad(ofInk(p, ofCut(stTxt, statusW-1), stRGB), statusW) +
			ofLeft(ofDimText(p, durTxt), durW)
		lines = append(lines, ofPick(sel, ofCut(row, inner)))
	}
	for len(lines) < cardRoom-3 {
		lines = append(lines, "")
	}

	// 底部选中请求的完整端到端明细条
	selTr := traces[*selPtr]
	catLbl, catRGB := formatTraceCategoryLabel(selTr.Category)
	ep := strings.TrimSpace(selTr.Method + " " + selTr.TargetHost)
	if selTr.Endpoint != "" {
		if strings.HasPrefix(selTr.Endpoint, "/") {
			ep += selTr.Endpoint
		} else {
			ep += " · " + selTr.Endpoint
		}
	}
	d1Left := ofPill(p, catLbl, catRGB) + " " + ofHeroInk(p, ofCut(ep, maxInt(14, inner-44)))
	d1Right := ofWhisperText(p, fmt.Sprintf("#%d/%d · %s", *selPtr+1, len(traces), nonEmptyOr(selTr.RequestID, "no-req-id")))
	detailParts := []string{}
	if selTr.EgressExitIP != "" {
		ipS := "出口IP " + selTr.EgressExitIP
		if selTr.EgressRegion != "" {
			ipS += "(" + selTr.EgressRegion + ")"
		}
		detailParts = append(detailParts, ipS)
	}
	if selTr.EgressProxy != "" {
		detailParts = append(detailParts, "代理 "+selTr.EgressProxy)
	}
	if selTr.TTFBMs > 0 {
		detailParts = append(detailParts, fmt.Sprintf("TTFB %dms", selTr.TTFBMs))
	}
	if selTr.DNSMs > 0 || selTr.TLSMs > 0 {
		detailParts = append(detailParts, fmt.Sprintf("DNS %dms / TLS %dms", selTr.DNSMs, selTr.TLSMs))
	}
	if selTr.TxBytes+selTr.RxBytes > 0 {
		detailParts = append(detailParts, fmt.Sprintf("↑%s ↓%s", formatNetBytes(selTr.TxBytes), formatNetBytes(selTr.RxBytes)))
	}
	if selTr.ErrorDetail != "" {
		detailParts = append(detailParts, "报错: "+lsCleanLine(selTr.ErrorDetail))
	}
	if len(detailParts) == 0 {
		detailParts = append(detailParts, "路由方式: "+nonEmptyOr(selTr.EgressMode, "direct"))
	}
	d2 := ofDimText(p, ofCut(strings.Join(detailParts, "  ·  "), inner))
	lines = append(lines, ofRuleLine(p, inner), ofEnds(d1Left, d1Right, inner), d2)
	return ofCardMeta(p, title, meta, lines, width, ofTonePink)
}

func formatRTTShort(ms int64) string {
	if ms <= 0 {
		return "可达"
	}
	return fmt.Sprintf("%dms", ms)
}

func shortLoopbackAddr(addr string) string {
	addr = strings.Replace(addr, "127.0.0.1:", ":", 1)
	addr = strings.Replace(addr, "[::1]:", ":", 1)
	return addr
}

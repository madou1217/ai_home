package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// of_proxy_center.go：下一代 OpenFactory × 宋瓷美学「代理出口中枢」全屏交互控制台（`aih proxy pool`）。
// 融合实时节点探活 RTT / 握手延迟 / 协议 / 承载车道映射 / 代理引擎累计流量，
// 支持一键切换全局出口（Enter）、实时全节点测速（t）、清冷却（c）、拦截/解封（b）、
// 按延迟排序（o）、卡片/列表双视图切换（v）、Tab 状态筛选、/ 多词搜索与顶部零退出统一导航。

type proxyCenterNode struct {
	ID                  string
	Name                string // 出口池内部节点名（如 node-26），供 /nodes/{name}/{action} 使用
	Label               string
	Protocol            string
	Server              string
	Port                int
	CountryCode         string
	PoolIDs             []string
	PoolNames           []string
	Active              bool
	Cooling             bool
	CooldownRemainingMS int64
	Blocked             bool
	BlockedReason       string
	BlockedDetail       string
	ProbeOK             bool
	LatencyMS           int64
	HandshakeMS         int64
	ProbeAtMS           int64
	ProbeError          string
	Lanes               []proxyLaneTelemetry
}

type proxyCenterSnapshot struct {
	Available       bool
	Ready           bool
	CanMutate       bool // 是否已连通本机/远端 /v1/management/webui/egress-pool 控制面
	ActiveNodeName  string
	ActiveNodeID    string
	ActiveNodeLabel string
	ActiveProtocol  string
	ActiveLatencyMS int64
	ActiveHandMS    int64
	LaneCount       int
	LaneSlots       int
	PoolCount       int
	Nodes           []proxyCenterNode
	Lanes           []proxyLaneTelemetry
	EngineIn        int64
	EngineOut       int64
	HasEngineNet    bool
	FetchedAt       time.Time
}

type proxyCenterCardHit struct {
	x, y, width, height int
	id                  string
}

type proxyCenterModel struct {
	home           string
	snap           proxyCenterSnapshot
	tab            int // 0=全部 1=可用 2=活跃车道 3=冷却 4=拦截
	sortMode       int // 0=可用与延迟优先 1=延迟从低到高 2=默认顺序
	tableMode      bool
	query           string
	editing         bool
	detail          bool
	detailTab       int // 0=节点总览 1=实时连接 2=AIH请求追踪
	detailGlobal    bool
	detailOnlyAIH   bool
	detailOnlyProxy bool
	detailSelected  int
	detailScroll    int
	traffic         *proxyTrafficSnapshot
	trafficLoading  bool
	accountLabels   map[string]string
	help            bool
	selectedID     string
	offset         int
	pageSize       int
	gridCols       int
	cardPages      [][]string
	cardPage       int
	cardTotalPages int
	busy           string
	animFrame      int
	growStart      time.Time
	toast          string
	toastTone      ofTone
	toastUntil     time.Time
	lastClickID    string
	lastClickAt    time.Time
	navHits        []ofNavDockHit
	actionHits     []terminalActionHit
	cardHits       []proxyCenterCardHit
	rowHits        map[int]string
	finder         *ofFinderModel
}

func runProxyCenter(ctx context.Context, runtime commandRuntime, initial *managementproxy.PoolPage) error {
	if !canRunOFWorkbench(runtime) {
		return nil
	}
	home, _ := resolveAIHomeDir(runtime)
	var jumpReq *ofNavRequest

	err := func() error {
		terminal, err := openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
		if err != nil || terminal == nil {
			return err
		}
		defer func() {
			if jumpReq != nil {
				ofPrepareNavTransition(runtime.stdout, *jumpReq)
			}
			terminal.close()
		}()

		if providerTerminalTitleEnabled(runtime) {
			terminaltitle.Write(runtime.stdout, "aih · 代理出口中枢")
		}

		nowInit := time.Now()
		model := &proxyCenterModel{
			home:      home,
			snap:      snapshotFromPoolPage(initial),
			growStart: nowInit,
			rowHits:   make(map[int]string),
		}
		model.ensureSelection()

		width, height := terminalSize(runtime.stdout)
		draw := func() error {
			return terminal.screen.Draw(model.frame(width, height, time.Now()), width, height)
		}
		if err := draw(); err != nil {
			return err
		}

		snapCh := make(chan proxyCenterSnapshot, 2)
		type engineNetRes struct {
			in, out int64
			ok      bool
		}
		netCh := make(chan engineNetRes, 2)
		trafficCh := make(chan proxyTrafficSnapshot, 2)
		acctCh := make(chan map[string]string, 1)
		type actionRes struct {
			msg  string
			tone ofTone
		}
		actCh := make(chan actionRes, 2)
		copyCh := make(chan string, 1)
		refreshInFlight := false
		netInFlight := false
		trafficInFlight := false

		go func() {
			labels := loadAppAccountLabels(ctx, runtime)
			select {
			case acctCh <- labels:
			case <-ctx.Done():
			}
		}()

		requestTraffic := func(force bool) {
			if trafficInFlight {
				return
			}
			if !force && model.traffic != nil && time.Since(model.traffic.SampledAt) < 1800*time.Millisecond {
				return
			}
			trafficInFlight = true
			if model.traffic == nil {
				model.trafficLoading = true
			}
			lanesCopy := append([]proxyLaneTelemetry(nil), model.snap.Lanes...)
			labelsCopy := model.accountLabels
			go func() {
				tCtx, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
				defer cancel()
				ts := collectProxyTrafficSnapshot(tCtx, home, runtime, lanesCopy, labelsCopy)
				select {
				case trafficCh <- ts:
				case <-ctx.Done():
				}
			}()
		}

		requestEngineNet := func() {
			if netInFlight {
				return
			}
			netInFlight = true
			go func() {
				nCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
				defer cancel()
				ns := collectHostProcTelemetry(nCtx, nil, nil)
				select {
				case netCh <- engineNetRes{in: ns.EngineIn, out: ns.EngineOut, ok: ns.HasNet}:
				case <-ctx.Done():
				}
			}()
		}

		requestRefresh := func() {
			if refreshInFlight {
				return
			}
			refreshInFlight = true
			go func() {
				next := fetchProxyCenterSnapshot(ctx, runtime, home, initial)
				select {
				case snapCh <- next:
				case <-ctx.Done():
				}
			}()
			requestEngineNet()
		}

		// 首帧秒出后立刻异步拉取含 RTT 延迟、协议、车道、引擎流量的完整实测快照
		requestRefresh()

		frameTicker := time.NewTicker(40 * time.Millisecond)
		defer frameTicker.Stop()
		spinTicker := time.NewTicker(120 * time.Millisecond)
		defer spinTicker.Stop()
		autoTicker := time.NewTicker(5 * time.Second)
		defer autoTicker.Stop()

		triggerSelect := func(node *proxyCenterNode) {
			if node == nil {
				return
			}
			if !model.snap.CanMutate || node.Name == "" {
				model.flash("当前连接为只读投影，按 y 复制节点代理命令", ofToneWarn)
				return
			}
			if model.busy != "" {
				return
			}
			model.busy = "切换全局出口 → " + node.Label
			n := *node
			go func() {
				msg, ok := invokeProxyNodeAction(ctx, runtime, home, n.Name, "select", nil)
				tone := ofToneGood
				if ok {
					msg = fmt.Sprintf("✓ 全局出口已切至 %s", n.Label)
					if n.LatencyMS > 0 {
						msg += fmt.Sprintf(" · %dms", n.LatencyMS)
					}
				} else {
					tone = ofToneBad
				}
				select {
				case actCh <- actionRes{msg: msg, tone: tone}:
				case <-ctx.Done():
				}
			}()
		}

		triggerProbe := func() {
			if !model.snap.CanMutate {
				model.flash("当前连接不支持在线测速", ofToneWarn)
				return
			}
			if model.busy != "" {
				return
			}
			model.busy = "正在实测全部节点 RTT 延迟…"
			go func() {
				msg, ok := invokeProxyPoolProbe(ctx, runtime, home)
				tone := ofToneGood
				if !ok {
					tone = ofToneBad
				}
				select {
				case actCh <- actionRes{msg: msg, tone: tone}:
				case <-ctx.Done():
				}
			}()
		}

		triggerClearCooldown := func(node *proxyCenterNode) {
			if node == nil || !model.snap.CanMutate || node.Name == "" {
				return
			}
			if !node.Cooling {
				model.flash("该节点当前未处于冷却状态", ofToneDim)
				return
			}
			if model.busy != "" {
				return
			}
			model.busy = "清理冷却中…"
			n := *node
			go func() {
				msg, ok := invokeProxyNodeAction(ctx, runtime, home, n.Name, "clear-cooldown", nil)
				tone := ofToneGood
				if ok {
					msg = "✓ 已清除冷却：" + n.Label
				} else {
					tone = ofToneBad
				}
				select {
				case actCh <- actionRes{msg: msg, tone: tone}:
				case <-ctx.Done():
				}
			}()
		}

		triggerToggleBlock := func(node *proxyCenterNode) {
			if node == nil || !model.snap.CanMutate || node.Name == "" {
				return
			}
			if model.busy != "" {
				return
			}
			action := "block"
			label := "已手动拦截：" + node.Label
			if node.Blocked {
				action = "unblock"
				label = "已解除拦截：" + node.Label
			}
			model.busy = "更新节点拦截策略…"
			n := *node
			go func() {
				msg, ok := invokeProxyNodeAction(ctx, runtime, home, n.Name, action, map[string]any{"reason": "manual"})
				tone := ofToneGood
				if ok {
					msg = "✓ " + label
				} else {
					tone = ofToneBad
				}
				select {
				case actCh <- actionRes{msg: msg, tone: tone}:
				case <-ctx.Done():
				}
			}()
		}

		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-terminal.signals:
				return errTerminalInputClosed
			case next := <-snapCh:
				refreshInFlight = false
				if len(next.Nodes) > 0 || !model.snap.Available {
					prevIn, prevOut, prevNet := model.snap.EngineIn, model.snap.EngineOut, model.snap.HasEngineNet
					model.snap = next
					if !model.snap.HasEngineNet && prevNet {
						model.snap.EngineIn, model.snap.EngineOut, model.snap.HasEngineNet = prevIn, prevOut, true
					}
					model.ensureSelection()
				}
				if err := draw(); err != nil {
					return err
				}
			case labels := <-acctCh:
				model.accountLabels = labels
				if model.detail {
					requestTraffic(true)
				}
			case ts := <-trafficCh:
				trafficInFlight = false
				model.trafficLoading = false
				copyTS := ts
				model.traffic = &copyTS
				if err := draw(); err != nil {
					return err
				}
			case nr := <-netCh:
				netInFlight = false
				if nr.ok {
					model.snap.EngineIn, model.snap.EngineOut, model.snap.HasEngineNet = nr.in, nr.out, true
					if err := draw(); err != nil {
						return err
					}
				}
			case res := <-actCh:
				model.busy = ""
				model.flash(res.msg, res.tone)
				requestRefresh()
				if err := draw(); err != nil {
					return err
				}
			case msg := <-copyCh:
				model.flash(msg, ofToneGood)
				if err := draw(); err != nil {
					return err
				}
			case <-autoTicker.C:
				if model.busy == "" {
					requestRefresh()
					if model.detail {
						requestTraffic(true)
					}
				}
			case <-frameTicker.C:
				nw, nh := terminalSize(runtime.stdout)
				if nw != width || nh != height {
					width, height = nw, nh
					if err := draw(); err != nil {
						return err
					}
					continue
				}
				if _, growing := ofGrowFactor(model.growStart, time.Now()); growing {
					if err := draw(); err != nil {
						return err
					}
				}
				if model.toast != "" && !time.Now().Before(model.toastUntil) {
					model.toast = ""
					if err := draw(); err != nil {
						return err
					}
				}
			case <-spinTicker.C:
				if terminalMotionEnabled() && (model.busy != "" || refreshInFlight || model.trafficLoading) {
					model.animFrame++
					if err := draw(); err != nil {
						return err
					}
				}
			case ev, open := <-terminal.input:
				if !open || ev.err != nil {
					return nil
				}
				if ev.pasted {
					if model.finder != nil && model.finder.open {
						model.finder.appendPaste(ev.text)
					} else if model.editing {
						model.query = terminalAppendQuery(model.query, ev.text)
						model.cardPage, model.offset = 0, 0
						model.ensureSelection()
					}
					if err := draw(); err != nil {
						return err
					}
					continue
				}
				key := ev.key
				if ev.mouse != nil {
					mouse := *ev.mouse
					if mouse.release {
						continue
					}
					if mouse.wheel != 0 {
						if model.finder != nil && model.finder.open {
							continue
						}
						if model.detail {
							model.moveDetailSelection(mouse.wheel * 2)
						} else if !model.tableMode && !model.help && len(model.cardPages) > 1 {
							if mouse.wheel > 0 {
								model.stepCardPage(1)
							} else {
								model.stepCardPage(-1)
							}
						} else {
							model.move(mouse.wheel * 2)
						}
						if err := draw(); err != nil {
							return err
						}
						continue
					}
					if mouse.button == 0 {
						if hit, ok := ofMatchNavDockHit(model.navHits, mouse); ok {
							if hit.IsFinder {
								model.help, model.editing = false, false
								model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
								if err := draw(); err != nil {
									return err
								}
								continue
							}
							if hit.Req.View != ofViewCommand || len(hit.Req.Args) < 2 || hit.Req.Args[0] != "proxy" || hit.Req.Args[1] != "pool" {
								r := hit.Req
								jumpReq = &r
								return nil
							}
							continue
						}
						if model.finder != nil && model.finder.open {
							if idx, ok := model.finder.rowHits[mouse.y]; ok {
								model.finder.selected = idx
								if chosen, closed := model.finder.handleKey("enter"); closed && chosen != nil {
									r := chosen.Req
									jumpReq = &r
									return nil
								}
							}
							if err := draw(); err != nil {
								return err
							}
							continue
						}
						if action := terminalHitAction(model.actionHits, mouse); action != "" {
							switch {
							case action == "open-live-stream":
								model.detail = true
								model.detailGlobal = true
								model.detailTab = 1
								model.detailSelected, model.detailScroll = 0, 0
								requestTraffic(true)
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "pdtab:prev":
								model.detailTab = (model.detailTab + 2) % 3
								model.detailSelected, model.detailScroll = 0, 0
								requestTraffic(false)
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "pdtab:next":
								model.detailTab = (model.detailTab + 1) % 3
								model.detailSelected, model.detailScroll = 0, 0
								requestTraffic(false)
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "pdtab:0" || action == "pdtab:1" || action == "pdtab:2":
								model.detailTab = int(action[len(action)-1] - '0')
								model.detailSelected, model.detailScroll = 0, 0
								requestTraffic(false)
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "pd-toggle-scope":
								model.detailGlobal = !model.detailGlobal
								model.detailSelected, model.detailScroll = 0, 0
								requestTraffic(false)
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "pd-toggle-aih":
								model.detailOnlyAIH = !model.detailOnlyAIH
								model.detailSelected, model.detailScroll = 0, 0
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "pd-toggle-proxy":
								model.detailOnlyProxy = !model.detailOnlyProxy
								model.detailSelected, model.detailScroll = 0, 0
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "open-regions":
								r := ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "regions"}}
								jumpReq = &r
								return nil
							case action == "mode-cards":
								if model.tableMode {
									model.tableMode = false
									model.cardPage, model.offset = 0, 0
									model.growStart = time.Now()
								}
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "mode-table":
								if !model.tableMode {
									model.tableMode = true
									model.offset = 0
									model.growStart = time.Now()
								}
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "cycle-sort":
								key = "o"
							case action == "tab:prev":
								model.tab = (model.tab + 4) % 5
								model.cardPage, model.offset, model.detail, model.help, model.growStart = 0, 0, false, false, time.Now()
								model.ensureSelection()
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "tab:next":
								model.tab = (model.tab + 1) % 5
								model.cardPage, model.offset, model.detail, model.help, model.growStart = 0, 0, false, false, time.Now()
								model.ensureSelection()
								if err := draw(); err != nil {
									return err
								}
								continue
							case strings.HasPrefix(action, "tab:") || strings.HasPrefix(action, "tab-"):
								var ti int
								if strings.HasPrefix(action, "tab:") {
									_, _ = fmt.Sscanf(action, "tab:%d", &ti)
								} else {
									_, _ = fmt.Sscanf(action, "tab-%d", &ti)
								}
								model.tab, model.cardPage, model.offset, model.detail, model.help, model.growStart = ti, 0, 0, false, false, time.Now()
								model.ensureSelection()
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "prev-page":
								key = "pgup"
							case action == "next-page":
								key = "pgdown"
							default:
								key = action
							}
						} else if !model.detail && !model.help {
							clickedID := ""
							for _, ch := range model.cardHits {
								if mouse.y >= ch.y && mouse.y < ch.y+ch.height && mouse.x >= ch.x && mouse.x < ch.x+ch.width {
									clickedID = ch.id
									break
								}
							}
							if clickedID == "" {
								clickedID = model.rowHits[mouse.y]
							}
							if clickedID != "" {
								now := time.Now()
								if clickedID == model.lastClickID && now.Sub(model.lastClickAt) >= 50*time.Millisecond && now.Sub(model.lastClickAt) <= 450*time.Millisecond {
									model.selectedID = clickedID
									model.ensureSelection()
									key = "d"
								} else {
									model.selectedID = clickedID
									model.ensureSelection()
									model.lastClickID = clickedID
									model.lastClickAt = now
									if err := draw(); err != nil {
										return err
									}
									continue
								}
								model.lastClickID = clickedID
								model.lastClickAt = now
							}
						}
					}
				}
				if key == "" {
					continue
				}
				if key == "ctrl-c" {
					return lsExitCode(130)
				}
				if model.finder != nil && model.finder.open {
					if chosen, closed := model.finder.handleKey(key); closed && chosen != nil {
						r := chosen.Req
						jumpReq = &r
						return nil
					}
					if err := draw(); err != nil {
						return err
					}
					continue
				}
				if model.editing {
					switch key {
					case "enter":
						model.editing = false
					case "esc":
						model.editing, model.query = false, ""
						model.cardPage, model.offset = 0, 0
						model.ensureSelection()
					case "ctrl-u":
						model.query = ""
						model.cardPage, model.offset = 0, 0
						model.ensureSelection()
					case "backspace":
						if model.query != "" {
							_, sz := utf8.DecodeLastRuneInString(model.query)
							if sz <= 0 {
								sz = 1
							}
							model.query = model.query[:len(model.query)-sz]
							model.cardPage, model.offset = 0, 0
							model.ensureSelection()
						}
					default:
						if len([]rune(key)) == 1 {
							model.query = terminalAppendQuery(model.query, key)
							model.cardPage, model.offset = 0, 0
							model.ensureSelection()
						}
					}
					if err := draw(); err != nil {
						return err
					}
					continue
				}

				switch key {
				case "ctrl-k":
					model.help = false
					model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
				case "q", "Q":
					return nil
				case "esc":
					switch {
					case model.help:
						model.help = false
					case model.detail:
						model.detail = false
					case model.query != "":
						model.query = ""
						model.cardPage, model.offset = 0, 0
						model.ensureSelection()
					default:
						return nil
					}
				case "?":
					model.help = !model.help
				case "/":
					model.help, model.detail, model.editing = false, false, true
				case "v":
					if !model.help && !model.detail {
						model.tableMode = !model.tableMode
						model.cardPage, model.offset = 0, 0
						model.growStart = time.Now()
					}
				case "o":
					model.sortMode = (model.sortMode + 1) % 3
					model.cardPage, model.offset = 0, 0
					model.growStart = time.Now()
					model.ensureSelection()
				case "d":
					if model.selectedNode() != nil {
						model.detail = !model.detail
						if model.detail {
							model.detailGlobal = false
							model.detailTab = 0
							model.detailSelected, model.detailScroll = 0, 0
							requestTraffic(true)
						}
					}
				case "l", "L":
					model.detail = true
					model.detailGlobal = true
					model.detailTab = 1
					model.detailSelected, model.detailScroll = 0, 0
					requestTraffic(true)
				case "1", "2", "3":
					if model.detail {
						model.detailTab = int(key[0] - '1')
						model.detailSelected, model.detailScroll = 0, 0
						requestTraffic(false)
					}
				case "A":
					if model.detail {
						model.detailGlobal = !model.detailGlobal
						model.detailSelected, model.detailScroll = 0, 0
						requestTraffic(false)
					}
				case "e", "E":
					if model.detail && model.detailTab == 2 {
						model.detailOnlyProxy = !model.detailOnlyProxy
						model.detailSelected, model.detailScroll = 0, 0
					}
				case "f", "F":
					if model.detail {
						model.flash("正在刷新代理实时连接与请求追踪…", ofTonePink)
						requestTraffic(true)
					}
				case "enter":
					if model.help {
						model.help = false
					} else {
						triggerSelect(model.selectedNode())
					}
				case "t":
					triggerProbe()
				case "c":
					triggerClearCooldown(model.selectedNode())
				case "b":
					triggerToggleBlock(model.selectedNode())
				case "r":
					model.flash("正在刷新代理池与实时延迟…", ofTonePink)
					requestRefresh()
				case "R":
					r := ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "regions"}}
					jumpReq = &r
					return nil
				case "y", "Y":
					if n := model.selectedNode(); n != nil {
						cmdStr := fmt.Sprintf("aih exec --proxy=%s -- ", n.ID)
						go func(text string) {
							msg := "已复制 " + text
							if err := copyTerminalText(ctx, text); err != nil {
								msg = "复制失败"
							}
							select {
							case copyCh <- msg:
							case <-ctx.Done():
							}
						}(cmdStr)
					}
				case "tab":
					if model.detail {
						model.detailTab = (model.detailTab + 1) % 3
						model.detailSelected, model.detailScroll = 0, 0
						requestTraffic(false)
						break
					}
					model.tab = (model.tab + 1) % 5
					model.cardPage, model.offset, model.detail, model.help, model.growStart = 0, 0, false, false, time.Now()
					model.ensureSelection()
				case "shift-tab":
					if model.detail {
						model.detailTab = (model.detailTab + 2) % 3
						model.detailSelected, model.detailScroll = 0, 0
						requestTraffic(false)
						break
					}
					model.tab = (model.tab + 4) % 5
					model.cardPage, model.offset, model.detail, model.help, model.growStart = 0, 0, false, false, time.Now()
					model.ensureSelection()
				case "up", "k":
					if model.detail {
						model.moveDetailSelection(-1)
						break
					}
					step := 1
					if !model.tableMode && !model.detail && model.gridCols == 2 {
						step = 2
					}
					model.move(-step)
				case "down", "j":
					if model.detail {
						model.moveDetailSelection(1)
						break
					}
					step := 1
					if !model.tableMode && !model.detail && model.gridCols == 2 {
						step = 2
					}
					model.move(step)
				case "left":
					if model.detail {
						model.detailTab = (model.detailTab + 2) % 3
						model.detailSelected, model.detailScroll = 0, 0
						break
					}
					if !model.tableMode && !model.detail && model.gridCols == 2 {
						model.move(-1)
					} else {
						model.move(-maxInt(1, model.pageSize))
					}
				case "right":
					if model.detail {
						model.detailTab = (model.detailTab + 1) % 3
						model.detailSelected, model.detailScroll = 0, 0
						break
					}
					if !model.tableMode && !model.detail && model.gridCols == 2 {
						model.move(1)
					} else {
						model.move(maxInt(1, model.pageSize))
					}
				case "pgup", "[":
					if model.detail {
						model.moveDetailSelection(-8)
						break
					}
					if !model.tableMode && !model.detail && len(model.cardPages) > 0 {
						model.stepCardPage(-1)
					} else {
						model.move(-maxInt(1, model.pageSize))
					}
				case "pgdown", "]":
					if model.detail {
						model.moveDetailSelection(8)
						break
					}
					if !model.tableMode && !model.detail && len(model.cardPages) > 0 {
						model.stepCardPage(1)
					} else {
						model.move(maxInt(1, model.pageSize))
					}
				case "home":
					if vis := model.visibleNodes(); len(vis) > 0 {
						model.selectedID = vis[0].ID
						model.cardPage, model.offset = 0, 0
					}
				case "end":
					if vis := model.visibleNodes(); len(vis) > 0 {
						model.selectedID = vis[len(vis)-1].ID
						if len(model.cardPages) > 0 {
							model.cardPage = len(model.cardPages) - 1
						}
					}
				// 顶部零退出全局导航快捷键
				case "h":
					r := ofNavRequest{View: ofViewHome}
					jumpReq = &r
					return nil
				case "a":
					r := ofNavRequest{View: ofViewAccounts}
					jumpReq = &r
					return nil
				case "w":
					r := ofNavRequest{View: ofViewSessions}
					jumpReq = &r
					return nil
				case "s":
					r := ofNavRequest{View: ofViewUsage}
					jumpReq = &r
					return nil
				case "m":
					r := ofNavRequest{View: ofViewModels}
					jumpReq = &r
					return nil
				case "p":
					if model.detail && model.detailTab == 2 {
						model.detailOnlyAIH = !model.detailOnlyAIH
						model.detailSelected, model.detailScroll = 0, 0
						break
					}
					r := ofNavRequest{View: ofViewApps}
					jumpReq = &r
					return nil
				case "V":
					r := ofNavRequest{View: ofViewServers}
					jumpReq = &r
					return nil
				case "D":
					r := ofNavRequest{View: ofViewDoctor}
					jumpReq = &r
					return nil
				}
				if err := draw(); err != nil {
					return err
				}
			}
		}
	}()
	if err != nil {
		return err
	}
	if jumpReq != nil {
		return runOFNavLoop(ctx, runtime, *jumpReq)
	}
	return nil
}

func (m *proxyCenterModel) flash(msg string, tone ofTone) {
	m.toast = msg
	m.toastTone = tone
	m.toastUntil = time.Now().Add(3500 * time.Millisecond)
}

func (m *proxyCenterModel) visibleNodes() []proxyCenterNode {
	needle := strings.ToLower(strings.TrimSpace(m.query))
	out := make([]proxyCenterNode, 0, len(m.snap.Nodes))
	for _, n := range m.snap.Nodes {
		switch m.tab {
		case 1: // 可用
			if n.Blocked || n.Cooling {
				continue
			}
		case 2: // 活跃车道
			if len(n.Lanes) == 0 && !n.Active {
				continue
			}
		case 3: // 冷却
			if !n.Cooling {
				continue
			}
		case 4: // 拦截
			if !n.Blocked {
				continue
			}
		}
		if needle != "" {
			var laneWords []string
			for _, l := range n.Lanes {
				laneWords = append(laneWords, l.Port, l.Upstream, l.Strategy)
			}
			hay := strings.ToLower(strings.Join([]string{
				n.ID, n.Name, n.Label, n.Protocol, n.Server, n.CountryCode,
				n.BlockedReason, strings.Join(n.PoolNames, " "), strings.Join(laneWords, " "),
			}, " "))
			matched := true
			for _, w := range strings.Fields(needle) {
				if !strings.Contains(hay, w) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, n)
	}

	switch m.sortMode {
	case 0: // 可用与延迟优先（活跃全局出口置顶 → 有车道 → 可用按延迟升序 → 冷却 → 拦截）
		rank := func(n proxyCenterNode) int {
			switch {
			case n.Active:
				return 0
			case !n.Blocked && !n.Cooling && len(n.Lanes) > 0:
				return 1
			case !n.Blocked && !n.Cooling:
				return 2
			case n.Cooling:
				return 3
			default:
				return 4
			}
		}
		sort.SliceStable(out, func(i, j int) bool {
			ri, rj := rank(out[i]), rank(out[j])
			if ri != rj {
				return ri < rj
			}
			li, lj := out[i].LatencyMS, out[j].LatencyMS
			if li <= 0 {
				li = 999999
			}
			if lj <= 0 {
				lj = 999999
			}
			if li != lj {
				return li < lj
			}
			return out[i].Label < out[j].Label
		})
	case 1: // 纯延迟从低到高
		sort.SliceStable(out, func(i, j int) bool {
			li, lj := out[i].LatencyMS, out[j].LatencyMS
			if !out[i].ProbeOK || li <= 0 {
				li = 999999
			}
			if !out[j].ProbeOK || lj <= 0 {
				lj = 999999
			}
			if li != lj {
				return li < lj
			}
			return out[i].Label < out[j].Label
		})
	}
	return out
}

func (m *proxyCenterModel) ensureSelection() {
	vis := m.visibleNodes()
	if len(vis) == 0 {
		m.selectedID = ""
		return
	}
	for _, n := range vis {
		if n.ID == m.selectedID {
			return
		}
	}
	m.selectedID = vis[0].ID
}

func (m *proxyCenterModel) selectedNode() *proxyCenterNode {
	vis := m.visibleNodes()
	if len(vis) == 0 {
		return nil
	}
	for i := range vis {
		if vis[i].ID == m.selectedID {
			n := vis[i]
			return &n
		}
	}
	n := vis[0]
	return &n
}

func (m *proxyCenterModel) move(delta int) {
	vis := m.visibleNodes()
	if len(vis) == 0 {
		return
	}
	cur := 0
	for i, n := range vis {
		if n.ID == m.selectedID {
			cur = i
			break
		}
	}
	next := maxInt(0, minInt(len(vis)-1, cur+delta))
	m.selectedID = vis[next].ID
}

func (m *proxyCenterModel) stepCardPage(delta int) {
	if len(m.cardPages) == 0 {
		return
	}
	next := maxInt(0, minInt(len(m.cardPages)-1, m.cardPage+delta))
	if next == m.cardPage {
		return
	}
	m.cardPage = next
	if len(m.cardPages[next]) > 0 {
		m.selectedID = m.cardPages[next][0]
	}
	m.growStart = time.Now()
}

func (m *proxyCenterModel) counts() (total, healthy, lanes, cooling, blocked int, minRTT, avgRTT int64) {
	total = len(m.snap.Nodes)
	var sumRTT int64
	var rttCount int64
	for _, n := range m.snap.Nodes {
		switch {
		case n.Blocked:
			blocked++
		case n.Cooling:
			cooling++
		default:
			healthy++
			if n.ProbeOK && n.LatencyMS > 0 {
				if minRTT == 0 || n.LatencyMS < minRTT {
					minRTT = n.LatencyMS
				}
				sumRTT += n.LatencyMS
				rttCount++
			}
		}
		if len(n.Lanes) > 0 || n.Active {
			lanes++
		}
	}
	if rttCount > 0 {
		avgRTT = sumRTT / rttCount
	}
	return
}

func (m *proxyCenterModel) sortLabel() string {
	switch m.sortMode {
	case 0:
		return "智能排序"
	case 1:
		return "延迟 ↑"
	default:
		return "默认序"
	}
}

func (m *proxyCenterModel) frame(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.navHits = nil
	m.actionHits = nil
	m.cardHits = nil
	m.rowHits = make(map[int]string)
	if width < 28 || height < 10 {
		return []string{"  " + ofCut("代理中枢 · 请放大终端窗口", maxInt(1, width-3)), "  q 退出"}
	}
	s := newOFScreen(p, width)
	grow, _ := ofGrowFactor(m.growStart, now)
	total, healthy, laneNodes, cooling, blocked, minRTT, avgRTT := m.counts()
	vis := m.visibleNodes()
	m.ensureSelection()

	stats := []ofStat{
		{dot: ofGood, words: fmt.Sprintf("%d/%d 可用", healthy, total)},
	}
	if m.snap.ActiveLatencyMS > 0 {
		stats = append(stats, ofStat{dot: rttToneRGB(m.snap.ActiveLatencyMS, true), words: fmt.Sprintf("★ %dms", m.snap.ActiveLatencyMS)})
	}
	if m.snap.LaneSlots > 0 {
		stats = append(stats, ofStat{dot: ofPink, words: fmt.Sprintf("%d/%d 车道", m.snap.LaneCount, m.snap.LaneSlots)})
	}
	if cooling > 0 {
		stats = append(stats, ofStat{dot: ofWarn, words: fmt.Sprintf("%d 冷却", cooling), hot: true})
	}

	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewCommand, "代理池", s.avail, 3, 2)
	m.navHits = navHits
	lines := []string{
		s.row(ofTopBar(p, s.avail, "代理池", stats)),
		s.row(navLine),
		s.row(ruleLine),
	}

	// Row 4: L1 主标题 + 全局出口胶囊（左） | 地区码 · 排序 · 分段视图开关（右，零重复标题与计数）
	row4Y := len(lines) + 1
	useCards := !m.tableMode && s.avail >= 74 && !m.help && !m.detail && (m.finder == nil || !m.finder.open)
	rightControls := ""
	if !m.help && !m.detail && (m.finder == nil || !m.finder.open) && s.avail >= 74 {
		chips := []ofFilterChip{
			{Icon: "◉", Label: "实时流 l", Action: "open-live-stream", Active: false, RGB: ofPink},
			{Label: "地区码 R", Action: "open-regions", Active: false, RGB: ofPink},
			{Label: m.sortLabel() + " o", Action: "cycle-sort", Active: m.sortMode != 0, RGB: ofDeep},
		}
		modeIdx := 0
		if !useCards {
			modeIdx = 1
		}
		modeStr, modeHits := ofRenderModeSwitch(
			p,
			[2]ofModeOpt{
				{Icon: "⊞", Label: "卡片", Action: "mode-cards"},
				{Icon: "☰", Label: "列表", Action: "mode-table"},
			},
			modeIdx, "v", 3+s.avail, row4Y,
		)
		modeW := ofSize(modeStr)
		chipsStr, _ := ofRenderFilterChips(p, chips, 0, row4Y)
		chipsW := ofSize(chipsStr)
		chipsStartX := 3 + s.avail - modeW - 2 - chipsW
		chipsStr, chipHits := ofRenderFilterChips(p, chips, chipsStartX, row4Y)
		m.actionHits = append(m.actionHits, chipHits...)
		m.actionHits = append(m.actionHits, modeHits...)
		rightControls = chipsStr + "  " + modeStr
	}

	statusBadge := ofWhisperText(p, "未选定全局出口")
	if m.snap.ActiveNodeLabel != "" {
		lbl := "★ " + m.snap.ActiveNodeLabel
		if m.snap.ActiveProtocol != "" && s.avail >= 112 {
			lbl += " · " + m.snap.ActiveProtocol
		}
		if m.snap.ActiveLatencyMS > 0 {
			lbl += fmt.Sprintf(" · %dms", m.snap.ActiveLatencyMS)
		}
		statusBadge = ofPill(p, ofCut(lbl, maxInt(16, s.avail-ofSize(rightControls)-20)), ofGood)
	}
	if m.busy != "" {
		statusBadge = ofPill(p, ofSpinner(p, m.animFrame)+" "+ofCut(m.busy, maxInt(16, s.avail/2)), ofPink)
	} else if m.toast != "" && now.Before(m.toastUntil) {
		rgb, _ := ofToneRGB(m.toastTone)
		statusBadge = ofPill(p, ofCut(m.toast, maxInt(16, s.avail/2)), rgb)
	}
	headLeft := ofHeroInk(p, "代理出口中枢") + "  " + statusBadge
	lines = append(lines, s.row(ofEnds(headLeft, rightControls, s.avail)))

	// Row 5: 分段状态筛选轨道 / 搜索输入条
	row5Y := len(lines) + 1
	var tabLine string
	if m.editing {
		tabLine = ofEnds(ofInk(p, "❯ ", ofPink)+truncateInputTail(m.query, maxInt(6, s.avail-28))+ofInk(p, "▏", ofPink), ofWhisperText(p, "Enter 确认 · Esc 清空"), s.avail)
	} else {
		hint := ofWhisperText(p, "Enter 切换全局出口 · t 实测延迟 · d 详情")
		if m.query != "" {
			hint = ofDimText(p, "筛选 ") + ofHeroInk(p, ofCut(m.query, 18)) + " " + ofWhisperText(p, "Esc")
		} else if s.avail < 110 {
			hint = ofWhisperText(p, "Enter 切出口 · t 测速")
		}
		railBudget := s.avail - ofSize(hint) - 2
		if railBudget < 32 {
			hint = ""
			railBudget = s.avail
		}
		railItems := []ofTabItem{
			{Label: "全部", Count: fmt.Sprint(total), HasCount: true},
			{Label: "可用", Count: fmt.Sprint(healthy), HasCount: true},
			{Label: "活跃车道", Count: fmt.Sprint(laneNodes), HasCount: true},
			{Label: "冷却", Count: fmt.Sprint(cooling), HasCount: true},
			{Label: "拦截", Count: fmt.Sprint(blocked), HasCount: true},
		}
		railStr, railHits := ofRenderTabRail(p, railItems, m.tab, railBudget, 3, row5Y, "tab")
		m.actionHits = append(m.actionHits, railHits...)
		tabLine = ofEnds(railStr, hint, s.avail)
	}
	lines = append(lines, s.row(tabLine))

	switch {
	case m.finder != nil && m.finder.open:
		lines = append(lines, s.row(""))
		for _, fl := range m.finder.render(p, s.avail, maxInt(10, height-len(lines)-2), len(lines)+1) {
			lines = append(lines, s.row(fl))
		}
	case m.help:
		lines = append(lines, s.row(""))
		for _, hl := range m.renderHelpCard(p, s.avail) {
			lines = append(lines, s.row(hl))
		}
	default:
		// 1. 4 格实时 KPI 瓦片
		if height >= 24 && !m.detail {
			lines = append(lines, s.row(""))
			actVal := "未选定"
			actSub := ofDimText(p, "按 Enter 选定节点")
			actRGB := ofDim
			if m.snap.ActiveNodeLabel != "" {
				tileInner := maxInt(16, (s.avail-3*ofCardGap)/4-4)
				actVal = ofCut(m.snap.ActiveNodeLabel, tileInner)
				actRGB = ofGood
				subParts := []string{}
				if m.snap.ActiveProtocol != "" {
					subParts = append(subParts, m.snap.ActiveProtocol)
				}
				if m.snap.ActiveLatencyMS > 0 {
					subParts = append(subParts, fmt.Sprintf("%dms", m.snap.ActiveLatencyMS))
				}
				if m.snap.ActiveHandMS > 0 {
					subParts = append(subParts, fmt.Sprintf("握手 %dms", m.snap.ActiveHandMS))
				}
				if len(subParts) > 0 {
					actSub = ofDimText(p, strings.Join(subParts, " · "))
				}
			}
			healthPct := 0
			if total > 0 {
				healthPct = healthy * 100 / total
			}
			rttVal := "—"
			rttSub := ofDimText(p, "按 t 实测全部节点")
			rttRGB := ofDim
			if minRTT > 0 {
				rttVal = fmt.Sprintf("%dms", minRTT)
				rttRGB = rttToneRGB(minRTT, true)
				rttSub = ofDimText(p, fmt.Sprintf("均值 %dms · 最优节点", avgRTT))
			}
			laneVal := "—"
			laneSub := ofDimText(p, "内核未运行")
			if m.snap.Ready {
				laneVal = fmt.Sprintf("%d/%d", m.snap.LaneCount, maxInt(1, m.snap.LaneSlots))
				if m.snap.HasEngineNet && (m.snap.EngineIn+m.snap.EngineOut > 0) {
					laneSub = ofDimText(p, fmt.Sprintf("引擎 ↓%s ↑%s", formatNetBytes(m.snap.EngineIn), formatNetBytes(m.snap.EngineOut)))
				} else {
					laneSub = ofDimText(p, fmt.Sprintf("%d 条活跃车道", len(m.snap.Lanes)))
				}
			}
			tiles := []ofTileSpec{
				{Title: "全局出口 · Enter", Value: actVal, Sub: actSub, ValueRGB: actRGB, HasColor: true},
				{Title: "节点健康度", Value: fmt.Sprintf("%d / %d", healthy, total), Sub: ofDimText(p, fmt.Sprintf("%d%% 可用 · %d 拦截", healthPct, blocked)), ValueRGB: ofGood, HasColor: true},
				{Title: "最优延迟 RTT · t", Value: rttVal, Sub: rttSub, ValueRGB: rttRGB, HasColor: true},
				{Title: "并发车道 / 引擎", Value: laneVal, Sub: laneSub, ValueRGB: ofPink, HasColor: true},
			}
			for _, tl := range ofTileRow(p, s.avail, tiles) {
				lines = append(lines, s.row(tl))
			}
		}

		// 2. 节点健康马赛克 + 实时车道映射条（height >= 31 展示）
		if height >= 31 && !m.detail {
			for _, sl := range m.renderHealthAndLanesCard(p, s.avail) {
				lines = append(lines, s.row(sl))
			}
		}

		lines = append(lines, s.row(""))
		bodyRoom := maxInt(6, height-len(lines)-2)

		switch {
		case m.detail:
			m.cardPages, m.cardTotalPages = nil, 0
			detailStartY := len(lines) + 1
			for _, dl := range m.renderInspectorView(p, m.selectedNode(), s.avail, bodyRoom, detailStartY) {
				lines = append(lines, s.row(dl))
			}
		case len(vis) == 0:
			m.cardPages, m.cardTotalPages = nil, 0
			msg := "当前筛选条件下暂无代理节点 · Tab 切回全部或 Esc 清空搜索"
			for _, cl := range ofCard(p, "出口节点", []string{ofDimText(p, msg)}, s.avail, ofToneDim) {
				lines = append(lines, s.row(cl))
			}
		case useCards:
			bodyY := len(lines) + 1
			rows, hits, cols, pages, activeP := m.renderCardsPaged(p, vis, s.avail, bodyRoom, bodyY, grow, now)
			m.cardHits = hits
			m.gridCols = cols
			m.cardPages = pages
			m.cardPage = activeP
			m.cardTotalPages = len(pages)
			for _, r := range rows {
				lines = append(lines, s.row(r))
			}
		default:
			m.cardPages, m.cardTotalPages = nil, 0
			m.gridCols = 1
			bodyY := len(lines) + 1
			for _, r := range m.renderTable(p, vis, s.avail, bodyRoom, bodyY, grow) {
				lines = append(lines, s.row(r))
			}
		}
	}

	actions := []terminalAction{
		{"Enter", "设出口", "enter"},
		{"t", "测速", "t"},
		{"d", "详情", "d"},
		{"v", "卡片/列表", "v"},
		{"o", "排序", "o"},
		{"Tab", "筛选", "tab"},
		{"/", "搜索", "/"},
		{"b", "拦截/解封", "b"},
		{"y", "复制命令", "y"},
		{"R", "地区码", "R"},
		{"q", "退出", "q"},
	}
	switch {
	case m.finder != nil && m.finder.open:
		actions = []terminalAction{{"↑↓", "选择", ""}, {"Enter", "跳转", "enter"}, {"Esc", "关闭菜单", "esc"}}
	case m.detail:
		actions = []terminalAction{
			{"1-3/Tab", "观测页", "tab"},
			{"A", "节点/全池", "pd-toggle-scope"},
			{"↑↓", "滚动", ""},
			{"f", "刷新流", "f"},
			{"Enter", "设出口", "enter"},
			{"t", "测速", "t"},
			{"y", "复制命令", "y"},
			{"Esc", "返回", "esc"},
		}
	case m.help:
		actions = []terminalAction{{"Esc", "返回", "esc"}, {"?", "关闭", "?"}, {"q", "退出", "q"}}
	case m.editing:
		actions = []terminalAction{{"Enter", "确认", "enter"}, {"Ctrl+U", "清空", "ctrl-u"}, {"Esc", "取消", "esc"}}
	}

	rightFoot := now.Format("15:04")
	hasPager := false
	if useCards && m.cardTotalPages > 1 {
		rightFoot = fmt.Sprintf("‹ %d/%d ›", m.cardPage+1, m.cardTotalPages)
		hasPager = true
	} else if !useCards && !m.detail && !m.help && m.pageSize > 0 && len(vis) > m.pageSize {
		totalP := (len(vis) + m.pageSize - 1) / m.pageSize
		curP := minInt(totalP, m.offset/m.pageSize+1)
		rightFoot = fmt.Sprintf("‹ %d/%d ›", curP, totalP)
		hasPager = true
	}
	if hasPager {
		rw := ofSize(rightFoot)
		px := 3 + s.avail - rw
		half := maxInt(2, rw/2)
		m.actionHits = append(m.actionHits,
			terminalActionHit{x: px, y: height, width: half, action: "prev-page"},
			terminalActionHit{x: px + half, y: height, width: maxInt(2, rw-half), action: "next-page"},
		)
	}
	for len(lines) < height-2 {
		lines = append(lines, s.row(""))
	}
	if len(lines) > height-2 {
		lines = lines[:height-2]
	}
	footBar, footHits := terminalActionBar(p, actions, rightFoot, s.avail, 3, height)
	m.actionHits = append(m.actionHits, footHits...)
	lines = append(lines, s.row(""), s.row(footBar))
	return lines
}

func (m *proxyCenterModel) renderHealthAndLanesCard(p pickerPalette, width int) []string {
	var fast, mid, slow int
	for _, n := range m.snap.Nodes {
		if n.Blocked || n.Cooling || !n.ProbeOK || n.LatencyMS <= 0 {
			continue
		}
		switch {
		case n.LatencyMS < 300:
			fast++
		case n.LatencyMS < 800:
			mid++
		default:
			slow++
		}
	}
	meta := fmt.Sprintf("<300ms: %d · 300-800ms: %d · >800ms: %d", fast, mid, slow)
	return ofBeside(p, width, ofCardSpec{
		Title: "延迟分布与活跃车道",
		Meta:  meta,
		Tone:  ofToneDim,
		Lines: func(w int) []string {
			// Line 1: 按可用宽度精确截整块数的节点健康全景马赛克
			legend := ofInk(p, "■", ofPink) + ofDimText(p, "全局 ") +
				ofInk(p, "■", ofGood) + ofDimText(p, "可用 ") +
				ofInk(p, "■", ofWarn) + ofDimText(p, "冷却 ") +
				ofInk(p, "■", ofBad) + ofDimText(p, "拦截")
			maxB := minInt(len(m.snap.Nodes), maxInt(6, (w-ofSize(legend)-3)/2))
			tones := make([]ofTone, 0, maxB)
			for i := 0; i < maxB; i++ {
				n := m.snap.Nodes[i]
				switch {
				case n.Active:
					tones = append(tones, ofTonePink)
				case n.Blocked:
					tones = append(tones, ofToneBad)
				case n.Cooling:
					tones = append(tones, ofToneWarn)
				default:
					tones = append(tones, ofToneGood)
				}
			}
			row1 := ofEnds(ofBlocks(p, tones, maxB*2), legend, w)

			// Line 2: 活跃端口车道实时映射
			if len(m.snap.Lanes) == 0 {
				return []string{row1}
			}
			var segs []string
			for i, ln := range m.snap.Lanes {
				if i >= 3 {
					break
				}
				rttStr := ""
				if ln.LatencyMS > 0 {
					rttStr = " " + ofInk(p, fmt.Sprintf("%dms", ln.LatencyMS), rttToneRGB(ln.LatencyMS, ln.ProbeOK))
				}
				seg := ofInk(p, ":"+ln.Port, ofPink) + " " + ofInk(p, ofCut(ln.NodeLabel, 22), ofText) + rttStr
				if ln.Upstream != "" && w >= 100 {
					seg += ofDimText(p, " ("+ln.Upstream+")")
				}
				segs = append(segs, seg)
			}
			row2 := ofCut(ofDimText(p, "车道  ")+strings.Join(segs, "   "), w)
			return []string{row1, row2}
		},
	})
}

func (m *proxyCenterModel) renderCardsPaged(
	p pickerPalette,
	vis []proxyCenterNode,
	width, room, startY int,
	grow float64,
	now time.Time,
) (lines []string, hits []proxyCenterCardHit, cols int, pages [][]string, activePage int) {
	cols = 1
	if width >= ofGridMinTwoCols {
		cols = 2
	}
	const cardH = 6
	rowsPerPage := maxInt(1, (room+1)/(cardH+1))
	perPage := rowsPerPage * cols

	for i := 0; i < len(vis); i += perPage {
		end := minInt(len(vis), i+perPage)
		ids := make([]string, 0, end-i)
		for j := i; j < end; j++ {
			ids = append(ids, vis[j].ID)
			if vis[j].ID == m.selectedID {
				activePage = len(pages)
			}
		}
		pages = append(pages, ids)
	}
	if len(pages) == 0 {
		return nil, nil, cols, nil, 0
	}
	byID := make(map[string]proxyCenterNode, len(vis))
	for _, n := range vis {
		byID[n.ID] = n
	}
	pageIDs := pages[activePage]
	halfW := (width - ofCardGap) / 2

	makeSpec := func(n proxyCenterNode) ofCardSpec {
		sel := n.ID == m.selectedID
		tone := ofToneDim
		switch {
		case n.Active:
			tone = ofTonePink
		case n.Blocked:
			tone = ofToneDim
		case n.Cooling:
			tone = ofToneWarn
		default:
			tone = ofToneGood
		}
		return ofCardSpec{
			Selected: sel,
			Tone:     tone,
			Lines: func(w int) []string {
				icon, iconRGB := "●", ofGood
				badge := ofPill(p, "可用", ofGood)
				switch {
				case n.Active:
					icon, iconRGB = "★", ofPink
					badge = ofPill(p, "★ 全局出口", ofPink)
				case n.Blocked:
					icon, iconRGB = "✕", ofBad
					badge = ofPill(p, "已拦截", ofBad)
				case n.Cooling:
					icon, iconRGB = "◐", ofWarn
					badge = ofPill(p, "冷却中", ofWarn)
				case n.ProbeOK && n.LatencyMS > 0:
					badge = ofPill(p, fmt.Sprintf("%dms", n.LatencyMS), rttToneRGB(n.LatencyMS, true))
				}
				lead := ofCursor(p, sel) + ofInk(p, icon, iconRGB) + " "
				l1 := ofEnds(lead+ofBold(p, ofCut(n.Label, maxInt(8, w-ofSize(lead)-ofSize(badge)-2))), badge, w)

				// Line 2: 协议 + 节点 ID + 握手/探测时间
				left2 := n.ID
				if n.Protocol != "" {
					left2 = n.Protocol + " · " + n.ID
				}
				right2 := ""
				if n.HandshakeMS > 0 {
					right2 = fmt.Sprintf("握手 %dms", n.HandshakeMS)
				}
				if n.ProbeAtMS > 0 {
					age := relativeTimeLabel(n.ProbeAtMS, now)
					if right2 != "" {
						right2 += " · " + age
					} else {
						right2 = age
					}
				}
				l2 := ofEnds("  "+ofDimText(p, ofCut(left2, maxInt(8, w-displayWidth(right2)-4))), ofDimText(p, right2), w)

				// Line 3: 延迟热力质量条（延迟越低条越饱满偏绿）或拦截/冷却原因
				var l3 string
				barW := maxInt(10, minInt(24, w-26))
				switch {
				case n.Blocked:
					reason := formatProxyBlockReason(n.BlockedReason)
					if n.LatencyMS > 0 {
						reason = fmt.Sprintf("%s · %dms", reason, n.LatencyMS)
					}
					l3 = ofEnds("  "+ofInk(p, "✕ "+ofCut(reason, maxInt(8, w-14)), ofBad), ofDimText(p, "b 解封"), w)
				case n.Cooling:
					cd := "冷却中"
					if n.CooldownRemainingMS > 0 {
						cd = "剩余 " + formatCompactDuration(time.Duration(n.CooldownRemainingMS)*time.Millisecond)
					}
					l3 = ofEnds("  "+ofInk(p, "◐ "+cd, ofWarn), ofDimText(p, "c 清冷却"), w)
				case n.ProbeOK && n.LatencyMS > 0:
					// 质量得分：0ms=100%，1500ms=15%
					score := 100.0 - (float64(n.LatencyMS)/1500.0)*85.0
					if score < 15 {
						score = 15
					}
					cFrom, cTo := ofGood, ofPink
					if n.LatencyMS >= 750 {
						cFrom, cTo = ofWarn, ofPink
					}
					bar := ofMeter(p, score*grow, barW, cFrom, cTo)
					rttTxt := ofInk(p, fmt.Sprintf("%dms", n.LatencyMS), rttToneRGB(n.LatencyMS, true))
					l3 = ofEnds("  "+bar+" "+rttTxt, ofDimText(p, "探活正常"), w)
				default:
					l3 = ofEnds("  "+ofDimText(p, "尚未探测延迟"), ofDimText(p, "t 测速"), w)
				}

				// Line 4: 承载车道 或 代理池与一键切换提示
				var l4 string
				if len(n.Lanes) > 0 {
					ln := n.Lanes[0]
					laneTxt := fmt.Sprintf("↳ L%d :%s", ln.Index, ln.Port)
					if ln.Upstream != "" {
						laneTxt += " → " + ln.Upstream
					}
					if len(n.Lanes) > 1 {
						laneTxt += fmt.Sprintf(" (+%d)", len(n.Lanes)-1)
					}
					l4 = ofEnds("  "+ofInk(p, ofCut(laneTxt, maxInt(10, w-14)), ofPink), ofDimText(p, "承载中"), w)
				} else {
					poolName := "默认池"
					if len(n.PoolNames) > 0 {
						poolName = strings.Join(n.PoolNames, " / ")
					}
					hint := "Enter 设出口"
					if n.Active {
						hint = "当前默认"
					}
					l4 = ofEnds("  "+ofDimText(p, ofCut(poolName, maxInt(8, w-displayWidth(hint)-4))), ofDimText(p, hint), w)
				}
				return []string{l1, l2, l3, l4}
			},
		}
	}

	for i := 0; i < len(pageIDs); i += cols {
		if i > 0 {
			lines = append(lines, "")
		}
		rowY := startY + len(lines)
		if cols == 2 && i+1 < len(pageIDs) {
			n1, n2 := byID[pageIDs[i]], byID[pageIDs[i+1]]
			rendered := ofBeside(p, width, makeSpec(n1), makeSpec(n2))
			lines = append(lines, rendered...)
			hits = append(hits,
				proxyCenterCardHit{x: 3, y: rowY, width: halfW, height: len(rendered), id: n1.ID},
				proxyCenterCardHit{x: 3 + halfW + ofCardGap, y: rowY, width: width - halfW - ofCardGap, height: len(rendered), id: n2.ID},
			)
		} else {
			n1 := byID[pageIDs[i]]
			cw := width
			if cols == 2 && len(pageIDs) > 1 {
				cw = halfW
			}
			rendered := ofBeside(p, cw, makeSpec(n1))
			lines = append(lines, rendered...)
			hits = append(hits, proxyCenterCardHit{x: 3, y: rowY, width: cw, height: len(rendered), id: n1.ID})
		}
	}
	return lines, hits, cols, pages, activePage
}

func (m *proxyCenterModel) renderTable(p pickerPalette, vis []proxyCenterNode, width, room, startY int, grow float64) []string {
	inner := maxInt(24, width-4)
	bodyRoom := maxInt(1, room-3)
	m.pageSize = bodyRoom
	selIdx := 0
	for i, n := range vis {
		if n.ID == m.selectedID {
			selIdx = i
			break
		}
	}
	if selIdx < m.offset {
		m.offset = selIdx
	}
	if selIdx >= m.offset+bodyRoom {
		m.offset = selIdx - bodyRoom + 1
	}
	m.offset = maxInt(0, minInt(m.offset, maxInt(0, len(vis)-bodyRoom)))

	protoW := 9
	rttW := 22
	handW := 8
	stateW := 14
	if inner < 96 {
		handW = 0
		rttW = 14
	}
	nameW := minInt(30, maxInt(18, inner/3))
	laneW := maxInt(14, inner-4-nameW-protoW-rttW-handW-stateW)

	hdr := "    " + ofPad(ofDimText(p, "出口节点"), nameW) + ofPad(ofDimText(p, "协议"), protoW) + ofPad(ofDimText(p, "RTT 延迟"), rttW)
	if handW > 0 {
		hdr += ofPad(ofDimText(p, "握手"), handW)
	}
	hdr += ofPad(ofDimText(p, "承载车道 / 代理池"), laneW) + ofLeft(ofDimText(p, "状态"), stateW)

	rows := make([]string, 0, bodyRoom+1)
	rows = append(rows, ofCut(hdr, inner))
	end := minInt(len(vis), m.offset+bodyRoom)
	for i := m.offset; i < end; i++ {
		n := vis[i]
		sel := n.ID == m.selectedID
		icon, iconRGB := "●", ofGood
		stLabel, stRGB := "可用", ofGood
		switch {
		case n.Active:
			icon, iconRGB = "★", ofPink
			stLabel, stRGB = "★ 全局出口", ofPink
		case n.Blocked:
			icon, iconRGB = "✕", ofBad
			stLabel, stRGB = formatProxyBlockReason(n.BlockedReason), ofBad
		case n.Cooling:
			icon, iconRGB = "◐", ofWarn
			stLabel, stRGB = "冷却中", ofWarn
		}
		lead := ofCursor(p, sel) + ofInk(p, icon, iconRGB) + " "
		nameCell := ofPad(ofBold(p, ofCut(n.Label, nameW-1)), nameW)
		protoCell := ofPad(ofDimText(p, ofCut(nonEmptyOr(n.Protocol, "—"), protoW-1)), protoW)

		var rttCell string
		if n.ProbeOK && n.LatencyMS > 0 {
			msTxt := ofInk(p, fmt.Sprintf("%4dms", n.LatencyMS), rttToneRGB(n.LatencyMS, true))
			if rttW >= 20 {
				score := 100.0 - (float64(n.LatencyMS)/1500.0)*85.0
				if score < 15 {
					score = 15
				}
				cFrom, cTo := ofGood, ofPink
				if n.LatencyMS >= 750 {
					cFrom, cTo = ofWarn, ofPink
				}
				rttCell = ofPad(ofMeter(p, score*grow, 10, cFrom, cTo)+" "+msTxt, rttW)
			} else {
				rttCell = ofPad(msTxt, rttW)
			}
		} else {
			rttCell = ofPad(ofDimText(p, "—"), rttW)
		}

		handCell := ""
		if handW > 0 {
			if n.HandshakeMS > 0 {
				handCell = ofPad(ofDimText(p, fmt.Sprintf("%dms", n.HandshakeMS)), handW)
			} else {
				handCell = ofPad(ofDimText(p, "—"), handW)
			}
		}

		laneTxt := "默认池"
		if len(n.Lanes) > 0 {
			ln := n.Lanes[0]
			laneTxt = fmt.Sprintf("L%d :%s → %s", ln.Index, ln.Port, nonEmptyOr(ln.Upstream, ln.Strategy))
		} else if len(n.PoolNames) > 0 {
			laneTxt = strings.Join(n.PoolNames, " / ")
		}
		laneCell := ofPad(ofDimText(p, ofCut(laneTxt, laneW-1)), laneW)
		if len(n.Lanes) > 0 {
			laneCell = ofPad(ofInk(p, ofCut(laneTxt, laneW-1), ofPink), laneW)
		}
		stCell := ofLeft(ofInk(p, stLabel, stRGB), stateW)

		line := lead + nameCell + protoCell + rttCell + handCell + laneCell + stCell
		m.rowHits[startY+1+len(rows)] = n.ID
		rows = append(rows, ofPick(sel, ofCut(line, inner)))
	}
	return ofCard(p, fmt.Sprintf("出口节点, %d · %s", len(vis), m.sortLabel()), rows, width, ofToneDim)
}

func (m *proxyCenterModel) renderDetailCard(p pickerPalette, n *proxyCenterNode, width, room int) []string {
	if n == nil {
		return ofCard(p, "节点详情", []string{ofDimText(p, "未选中节点")}, width, ofToneDim)
	}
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
				ofBold(p, ofCut(n.Label, w)),
				ofDimText(p, n.ID+" · "+nonEmptyOr(n.Name, "node")),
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
			out = append(out, "", ofDimText(p, "归属代理池"))
			for _, pn := range n.PoolNames {
				out = append(out, "  · "+ofCut(pn, maxInt(8, w-4)))
			}
			if len(n.Lanes) > 0 {
				out = append(out, "", ofDimText(p, "当前承载车道"))
				for _, ln := range n.Lanes {
					out = append(out, "  "+ofInk(p, fmt.Sprintf("Lane #%d :%s (%s) → %s", ln.Index, ln.Port, ln.Strategy, nonEmptyOr(ln.Upstream, "auto")), ofGood))
				}
			}
			return out
		},
	}
	right := ofCardSpec{
		Title: "实时探活与快捷命令",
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
				out = append(out, ofDimText(p, "实测 RTT ")+ofInk(p, fmt.Sprintf("%d ms", n.LatencyMS), rttToneRGB(n.LatencyMS, true)))
				if n.HandshakeMS > 0 {
					out = append(out, ofDimText(p, "握手耗时 ")+fmt.Sprintf("%d ms", n.HandshakeMS))
				}
			} else if n.ProbeError != "" {
				out = append(out, ofDimText(p, "探活报错 ")+ofInk(p, ofCut(n.ProbeError, maxInt(8, w-10)), ofBad))
			}
			if n.BlockedDetail != "" {
				out = append(out, ofDimText(p, "拦截详情 ")+ofDimText(p, ofCut(n.BlockedDetail, maxInt(8, w-10))))
			}
			out = append(out,
				"",
				ofDimText(p, "命令行直连该节点（y 复制）"),
				ofInk(p, ofCut(cmdExec, w), ofPink),
				"",
				ofDimText(p, "以该节点启动应用"),
				ofDimText(p, ofCut(cmdApp, w)),
				"",
				ofDimText(p, "操作：Enter 设为全局出口 · t 全池测速 · b 拦截/解封 · c 清冷却"),
			)
			return out
		},
	}
	if width >= 92 {
		return ofBeside(p, width, left, right)
	}
	res := ofBeside(p, width, left)
	res = append(res, "")
	res = append(res, ofBeside(p, width, right)...)
	if len(res) > room {
		res = res[:room]
	}
	return res
}

func (m *proxyCenterModel) renderHelpCard(p pickerPalette, width int) []string {
	keys := [][2]string{
		{"Enter", "将选中节点立即设为全局出口"},
		{"t", "触发实时全节点 RTT 测速探活"},
		{"v", "切换 卡片网格 / 紧凑延迟表 视图"},
		{"o", "循环切换排序（智能排序 / 延迟从低到高 / 默认序）"},
		{"d / 双击", "展开 / 收起节点完整详情与承载车道"},
		{"Tab / Shift+Tab", "切换 全部 / 可用 / 活跃车道 / 冷却 / 拦截"},
		{"/", "按节点名、ID、协议、域名、国家码实时搜索"},
		{"b / c", "手动拦截或解封节点 / 清除冷却状态"},
		{"y", "复制 aih exec --proxy=<nodeId> 命令"},
		{"R", "跳转至 代理地区码表（ISO/IATA 国家与城市码）"},
		{"r", "立即刷新实时快照"},
		{"Ctrl+K / 顶栏", "零退出切换至 概览/账号/会话/用量/应用/续聊"},
	}
	lines := make([]string, 0, len(keys))
	for _, kv := range keys {
		lines = append(lines, ofPad(ofInk(p, kv[0], ofText), 20)+ofDimText(p, kv[1]))
	}
	return ofCard(p, "代理中枢键位", lines, width, ofTonePink)
}

func snapshotFromPoolPage(view *managementproxy.PoolPage) proxyCenterSnapshot {
	snap := proxyCenterSnapshot{FetchedAt: time.Now()}
	if view == nil {
		return snap
	}
	snap.Available = view.Available
	snap.PoolCount = len(view.Pools)
	poolNames := make(map[string]string, len(view.Pools))
	for _, pool := range view.Pools {
		lbl := displayEgressName(pool.Name)
		if pool.GroupName != "" {
			lbl = displayEgressName(pool.GroupName) + " / " + lbl
		}
		poolNames[pool.ID] = lbl
	}
	if view.Status != nil {
		snap.Ready = view.Status.Ready
		snap.ActiveNodeID = view.Status.ActiveNodeID
		snap.ActiveNodeLabel = terminalRegionLabel(displayEgressName(view.Status.ActiveNodeLabel))
		if view.Status.LaneCount != nil {
			snap.LaneCount = *view.Status.LaneCount
		}
		if view.Status.LaneSlots != nil {
			snap.LaneSlots = *view.Status.LaneSlots
		}
	}
	for _, n := range view.Nodes {
		var pNames []string
		for _, pid := range n.PoolIDs {
			if lbl := poolNames[pid]; lbl != "" {
				pNames = append(pNames, lbl)
			}
		}
		if len(pNames) == 0 {
			pNames = []string{"默认池"}
		}
		snap.Nodes = append(snap.Nodes, proxyCenterNode{
			ID:        n.ID,
			Label:     terminalRegionLabel(displayEgressName(n.Label)),
			PoolIDs:   n.PoolIDs,
			PoolNames: pNames,
			Active:    snap.ActiveNodeID != "" && snap.ActiveNodeID == n.ID,
			Cooling:   n.Cooling,
			Blocked:   n.Blocked,
		})
	}
	return snap
}

func proxyManagementAPIAuth(runtime commandRuntime, home string) (baseURL, key string) {
	key = strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY"))
	if key == "" && home != "" {
		if raw, err := os.ReadFile(filepath.Join(home, "run", "proxy", "management.key")); err == nil {
			key = strings.TrimSpace(string(raw))
		}
	}
	baseURL = strings.TrimRight(resolveManagementBaseURL(runtime), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:9527"
	}
	return baseURL, key
}

func fetchProxyCenterSnapshot(ctx context.Context, runtime commandRuntime, home string, fallback *managementproxy.PoolPage) proxyCenterSnapshot {
	baseURL, key := proxyManagementAPIAuth(runtime, home)
	base := snapshotFromPoolPage(fallback)
	poolNamesByID := make(map[string][]string, len(base.Nodes))
	for _, bn := range base.Nodes {
		poolNamesByID[bn.ID] = bn.PoolNames
	}
	if key == "" {
		return base
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+"/v1/management/webui/egress-pool", nil)
	if err != nil {
		return base
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client := &http.Client{
		Timeout:   1200 * time.Millisecond,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return base
	}
	defer resp.Body.Close()
	var payload struct {
		OK        bool `json:"ok"`
		Available bool `json:"available"`
		Status    *struct {
			Ready           bool   `json:"ready"`
			NodeCount       int    `json:"nodeCount"`
			ActiveNode      string `json:"activeNode"`
			ActiveNodeID    string `json:"activeNodeId"`
			ActiveNodeLabel string `json:"activeNodeLabel"`
			LaneSlots       int    `json:"laneSlots"`
			LaneCount       int    `json:"laneCount"`
			Lanes           []struct {
				Index        int      `json:"index"`
				ProxyURL     string   `json:"proxyUrl"`
				ActiveNode   string   `json:"activeNode"`
				ActiveNodeID string   `json:"activeNodeId"`
				Strategy     string   `json:"strategy"`
				Upstream     string   `json:"upstream"`
				Blocked      string   `json:"blocked"`
				Accounts     []string `json:"accounts"`
			} `json:"lanes"`
		} `json:"status"`
		Nodes []struct {
			Name                string `json:"name"`
			NodeID              string `json:"nodeId"`
			Label               string `json:"label"`
			Protocol            string `json:"protocol"`
			Server              string `json:"server"`
			Port                int    `json:"port"`
			CountryCode         string `json:"countryCode"`
			Cooling             bool   `json:"cooling"`
			CooldownRemainingMS int64  `json:"cooldownRemainingMs"`
			Blocked             bool   `json:"blocked"`
			BlockedReason       string `json:"blockedReason"`
			BlockedDetail       string `json:"blockedDetail"`
			Probe               *struct {
				OK          bool   `json:"ok"`
				LatencyMS   int64  `json:"latencyMs"`
				HandshakeMS int64  `json:"handshakeMs"`
				AtMS        int64  `json:"at"`
				Error       string `json:"error"`
			} `json:"probe"`
		} `json:"nodes"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil || !payload.OK {
		return base
	}

	out := proxyCenterSnapshot{
		Available: payload.Available,
		CanMutate: true,
		PoolCount: maxInt(1, base.PoolCount),
		FetchedAt: time.Now(),
	}
	lanesByNode := make(map[string][]proxyLaneTelemetry)
	if payload.Status != nil {
		st := payload.Status
		out.Ready = st.Ready
		out.ActiveNodeName = st.ActiveNode
		out.ActiveNodeID = st.ActiveNodeID
		out.ActiveNodeLabel = terminalRegionLabel(displayEgressName(st.ActiveNodeLabel))
		out.LaneCount = st.LaneCount
		out.LaneSlots = st.LaneSlots
		for _, ln := range st.Lanes {
			port := proxyPort(ln.ProxyURL)
			if port == "" {
				continue
			}
			lt := proxyLaneTelemetry{
				Index:    ln.Index,
				ProxyURL: sanitizeProxyURL(ln.ProxyURL),
				Port:     port,
				Strategy: ln.Strategy,
				Upstream: ln.Upstream,
				NodeName: ln.ActiveNode,
				NodeID:   ln.ActiveNodeID,
				Blocked:  ln.Blocked,
				Accounts: ln.Accounts,
			}
			lanesByNode[ln.ActiveNode] = append(lanesByNode[ln.ActiveNode], lt)
			if ln.ActiveNodeID != "" {
				lanesByNode[ln.ActiveNodeID] = append(lanesByNode[ln.ActiveNodeID], lt)
			}
			out.Lanes = append(out.Lanes, lt)
		}
		sort.Slice(out.Lanes, func(i, j int) bool { return out.Lanes[i].Index < out.Lanes[j].Index })
	}

	nodeLabelsByName := make(map[string]proxyCenterNode, len(payload.Nodes))
	for _, n := range payload.Nodes {
		id := strings.TrimSpace(n.NodeID)
		if id == "" {
			id = n.Name
		}
		label := terminalRegionLabel(displayEgressName(n.Label))
		if label == "" {
			label = n.Name
		}
		pNames := poolNamesByID[id]
		if len(pNames) == 0 {
			pNames = []string{"默认分组 / 出口池"}
		}
		isActive := (out.ActiveNodeName != "" && n.Name == out.ActiveNodeName) || (out.ActiveNodeID != "" && id == out.ActiveNodeID)
		item := proxyCenterNode{
			ID:                  id,
			Name:                n.Name,
			Label:               label,
			Protocol:            strings.TrimSpace(n.Protocol),
			Server:              strings.TrimSpace(n.Server),
			Port:                n.Port,
			CountryCode:         strings.ToUpper(strings.TrimSpace(n.CountryCode)),
			PoolNames:           pNames,
			Active:              isActive,
			Cooling:             n.Cooling,
			CooldownRemainingMS: n.CooldownRemainingMS,
			Blocked:             n.Blocked,
			BlockedReason:       strings.TrimSpace(n.BlockedReason),
			BlockedDetail:       strings.TrimSpace(n.BlockedDetail),
			Lanes:               lanesByNode[n.Name],
		}
		if len(item.Lanes) == 0 && id != "" {
			item.Lanes = lanesByNode[id]
		}
		if n.Probe != nil {
			item.ProbeOK = n.Probe.OK
			item.LatencyMS = n.Probe.LatencyMS
			item.HandshakeMS = n.Probe.HandshakeMS
			item.ProbeAtMS = n.Probe.AtMS
			item.ProbeError = strings.TrimSpace(n.Probe.Error)
		}
		if isActive {
			if out.ActiveNodeLabel == "" {
				out.ActiveNodeLabel = item.Label
			}
			out.ActiveProtocol = item.Protocol
			out.ActiveLatencyMS = item.LatencyMS
			out.ActiveHandMS = item.HandshakeMS
		}
		nodeLabelsByName[n.Name] = item
		out.Nodes = append(out.Nodes, item)
	}
	for i := range out.Lanes {
		if nd, ok := nodeLabelsByName[out.Lanes[i].NodeName]; ok {
			out.Lanes[i].NodeLabel = nd.Label
			out.Lanes[i].LatencyMS = nd.LatencyMS
			out.Lanes[i].ProbeOK = nd.ProbeOK
			out.Lanes[i].Protocol = nd.Protocol
		}
	}
	return out
}

func formatProxyBlockReason(reason string) string {
	low := strings.ToLower(strings.TrimSpace(reason))
	switch {
	case low == "":
		return "策略拦截"
	case strings.Contains(low, "latency") || strings.Contains(low, "timeout") || strings.Contains(low, "slow"):
		return "延迟超限"
	case strings.Contains(low, "manual") || strings.Contains(low, "user"):
		return "手动拦截"
	case strings.Contains(low, "country") || strings.Contains(low, "region") || strings.Contains(low, "geo"):
		return "地区限制"
	case strings.Contains(low, "blocked"):
		return "策略拦截"
	default:
		return ofCut(reason, 12)
	}
}

func invokeProxyNodeAction(ctx context.Context, runtime commandRuntime, home, nodeName, action string, body map[string]any) (string, bool) {
	baseURL, key := proxyManagementAPIAuth(runtime, home)
	if key == "" {
		return "缺少管理密钥，无法执行操作", false
	}
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body)
	}
	actCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("%s/v1/management/webui/egress-pool/nodes/%s/%s", baseURL, url.PathEscape(nodeName), action)
	req, err := http.NewRequestWithContext(actCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "请求构造失败", false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		return "操作失败：" + lsCleanLine(err.Error()), false
	}
	defer resp.Body.Close()
	var decoded struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&decoded)
	if resp.StatusCode != http.StatusOK || !decoded.OK {
		msg := nonEmptyOr(decoded.Message, decoded.Error)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return "操作失败：" + lsCleanLine(msg), false
	}
	return "✓ 操作完成", true
}

func invokeProxyPoolProbe(ctx context.Context, runtime commandRuntime, home string) (string, bool) {
	baseURL, key := proxyManagementAPIAuth(runtime, home)
	if key == "" {
		return "缺少管理密钥，无法触发测速", false
	}
	actCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(actCtx, http.MethodPost, baseURL+"/v1/management/webui/egress-pool/probe", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		return "测速请求失败", false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		return "测速失败：" + lsCleanLine(err.Error()), false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("测速返回 HTTP %d", resp.StatusCode), false
	}
	return "✓ 全节点 RTT 测速已完成，已更新最新延迟", true
}

func nonEmptyOr(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

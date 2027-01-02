package main

// Apply only fetched facts; selection, marks, confirmations and viewport belong
// to the UI loop. A slow proxy status request must never hold up keyboard input.
func (state *appDeskState) applyRefresh(next *appDeskState) {
	selectedID := state.selectedID
	if selectedID == "" {
		if current := state.current(); current != nil {
			selectedID = current.ID
		}
	}
	prevTraffic := state.traffic
	state.loading = false
	state.instances, state.historyCount = next.instances, next.historyCount
	state.proxy, state.proxyErr = next.proxy, next.proxyErr
	state.pool = next.pool
	if next.tcpRTT != nil {
		state.tcpRTT = next.tcpRTT
	}
	state.initialized, state.lastActive, state.reconnects = next.initialized, next.lastActive, next.reconnects
	if next.toast != "" {
		state.toast, state.toastTone, state.toastUntil = next.toast, next.toastTone, next.toastUntil
	}
	if next.traffic != nil {
		state.traffic = next.traffic
		if state.instRateHist == nil {
			state.instRateHist = make(map[string][]float64)
		}
		if prevTraffic != nil && !prevTraffic.SampledAt.IsZero() && next.traffic.HasNet {
			if dt := next.traffic.SampledAt.Sub(prevTraffic.SampledAt).Seconds(); dt >= 0.25 {
				// 合并「直连实例增量 + 代理引擎增量」（不重复计算走代理的实例）
				var rxDelta, txDelta int64
				if d := next.traffic.EngineIn - prevTraffic.EngineIn; d > 0 {
					rxDelta += d
				}
				if d := next.traffic.EngineOut - prevTraffic.EngineOut; d > 0 {
					txDelta += d
				}
				for _, inst := range next.instances {
					curM := next.traffic.ByInstance[inst.ID]
					if curM.HasRate {
						hist := append(state.instRateHist[inst.ID], curM.RateInBPS+curM.RateOutBPS)
						if len(hist) > 20 {
							hist = hist[len(hist)-20:]
						}
						state.instRateHist[inst.ID] = hist
					}
					if !inst.Proxied {
						if prevM, ok := prevTraffic.ByInstance[inst.ID]; ok {
							if d := curM.BytesIn - prevM.BytesIn; d > 0 {
								rxDelta += d
							}
							if d := curM.BytesOut - prevM.BytesOut; d > 0 {
								txDelta += d
							}
						}
					}
				}
				// 如果本机没有捕获到代理引擎，则退回到全部实例增量汇总
				if next.traffic.EngineIn == 0 && next.traffic.EngineOut == 0 {
					rxDelta, txDelta = 0, 0
					if d := next.traffic.TotalIn - prevTraffic.TotalIn; d > 0 {
						rxDelta = d
					}
					if d := next.traffic.TotalOut - prevTraffic.TotalOut; d > 0 {
						txDelta = d
					}
				}
				rxBPS := float64(rxDelta) / dt
				txBPS := float64(txDelta) / dt
				state.curRxBPS, state.curTxBPS = rxBPS, txBPS
				state.rxRateHist = append(state.rxRateHist, rxBPS)
				state.txRateHist = append(state.txRateHist, txBPS)
				if len(state.rxRateHist) > 48 {
					state.rxRateHist = state.rxRateHist[len(state.rxRateHist)-48:]
				}
				if len(state.txRateHist) > 48 {
					state.txRateHist = state.txRateHist[len(state.txRateHist)-48:]
				}
			}
		}
	}
	state.selectedID = selectedID
	state.clampSelection()
}

package egress

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Resolve the controller, tags and target IDs under a single binding. No
// network requests under syncMu. Never probe via a leftover config on disk.
type probeBatch struct {
	source  runtimeSnapshot
	ctrl    *ControllerClient
	entries []RuntimeNodeEntry
	timeout int
	// samples 是每个节点允许的最大采样次数；1 表示单次测量（后台维护）。
	// 显式测试只在首个样本离群时补采，避免为抖动付出每次都 3 倍的等待。
	samples int
	// baselines 是显式测试的补采参照；后台维护不填。
	baselines probeBaselineSource
}

func (m *Manager) prepareProbes(ctx context.Context, target string, dueLimit int) (*probeBatch, error) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	batch := &probeBatch{}
	source := &batch.source
	if _, _, err := m.bindRuntimeSource(source); err != nil {
		return nil, err
	}
	if source.state == nil || source.cfg == nil {
		return nil, errors.New("egress_pool_not_ready")
	}
	policy, err := ReadNodePolicyStrict(ctx, m.aiHomeDir)
	if err != nil {
		return nil, err
	}
	batch.timeout = EffectiveProbeTimeoutMS(policy, m.probeTimeoutMS)
	batch.samples = 1
	batch.ctrl = NewControllerClient(source.state.ControllerPort, source.state.Secret, m.httpClient)
	if target != "" {
		entry, ok := m.health.NodeInfo(target)
		if !ok {
			return nil, errors.New("egress_pool_node_unknown")
		}
		if decideRuntimeNode(policy, entry, nil).Reason == BlockReasonManual {
			return nil, errors.New(BlockReasonManual)
		}
		batch.entries = []RuntimeNodeEntry{entry}
	} else if dueLimit > 0 {
		for _, name := range m.health.DueForProbe(dueLimit, &policy, m.nowMS()) {
			if entry, ok := m.health.NodeInfo(name); ok {
				batch.entries = append(batch.entries, entry)
			}
		}
	} else {
		for _, entry := range m.health.Nodes() {
			if decideRuntimeNode(policy, entry, nil).Reason != BlockReasonManual {
				batch.entries = append(batch.entries, entry)
			}
		}
	}
	return batch, m.checkSelectionSource(source)
}

func (m *Manager) runProbes(ctx context.Context, batch *probeBatch, concurrency int) ([]NodeProbeOutcome, error) {
	results := make([]NodeProbeOutcome, len(batch.entries))
	if len(results) == 0 {
		return results, nil
	}
	jobs := make(chan int, len(results))
	for i := range results {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for w := 0; w < min(concurrency, len(results)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				entry := batch.entries[idx]
				out := NodeProbeOutcome{Name: entry.Name}
				// 握手只测一次：它与采样次数无关，也用来解释端到端延迟的下限。
				out.HandshakeMS = m.measureHandshakeMS(ctx, entry)
				latencies := make([]int64, 0, batch.samples)
				for sample := 0; sample < batch.samples; sample++ {
					if ctx.Err() != nil {
						break
					}
					delay, err := batch.ctrl.ProbeDelay(ctx, entry.Name, m.probeURL, batch.timeout)
					if err != nil || delay <= 0 {
						// 一次失败即可判定不可达：不在用户的等待时间里重复超时。
						break
					}
					latencies = append(latencies, delay)
					// 首个样本正常就到此为止：补采只用来识别抖动的假慢，
					// 不能把每一次用户测试都变成 3 倍等待。
					if sample == 0 && !batch.baselines.outlier(entry.Name, delay) {
						break
					}
				}
				if len(latencies) > 0 {
					out.OK, out.LatencyMS = true, medianLatency(latencies)
				} else {
					out.Error = "probe_unreachable"
				}
				results[idx] = out
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, errors.New("probe_cancelled")
	}
	// A stopped or replaced controller is not evidence against its nodes.
	// Validate once for the batch instead of rereading state for every node.
	for _, out := range results {
		if !out.OK {
			if ok, err := batch.ctrl.Version(ctx); err != nil || !ok {
				return nil, errors.New("egress_pool_controller_unavailable")
			}
			break
		}
	}
	if err := m.checkSelectionSource(&batch.source); err != nil {
		return nil, err
	}
	for i, out := range results {
		if !m.health.recordProbe(out.Name, &batch.entries[i], out.OK, out.LatencyMS, out.HandshakeMS, out.Error, m.health.IsCooling(out.Name, m.nowMS())) {
			return nil, errPoolGenerationChanged
		}
	}
	if err := m.health.Save(); err != nil {
		return nil, errors.New("egress_pool_health_write_failed")
	}
	return results, nil
}

// probeGenerationRetries 限定「探测窗口内出口池换代」时的重做次数。
//
// 换代后的旧结果不能入账：新内核可能复用了同一个运行时 tag，把旧证据记到
// 新路线上就是错误归因。但用户点的是延迟测试，不是一次不应失败的写事务：
// 遇到换代时重新绑定并再测一次，而不是把并发保护当成失败回报。
const probeGenerationRetries = 1

// ProbePoolNodes probes one node or the entire current registry.
func (m *Manager) ProbePoolNodes(ctx context.Context, nodeName string) PoolActionResult {
	results, err := m.probePoolNodesOnce(ctx, nodeName)
	for attempt := 0; errors.Is(err, errPoolGenerationChanged) && attempt < probeGenerationRetries && ctx.Err() == nil; attempt++ {
		results, err = m.probePoolNodesOnce(ctx, nodeName)
	}
	if err != nil {
		return PoolActionResult{Error: err.Error()}
	}
	if err := m.ReconcileLanes(ctx); err != nil {
		return PoolActionResult{Error: err.Error()}
	}
	m.EmitChanged("probe")
	return PoolActionResult{OK: true, Results: results}
}

// explicitProbeSamples 是用户点「测试」时允许的最大采样次数。
//
// 每次探测都是一条全新的 TCP+TLS+anytls 连接（控制器 delay 接口不复用连接），
// 单次结果带着随机握手/排队抖动。对每次结果都采 3 次会把一次点击拖到
// 6–13 秒，所以只在首个结果明显偏离该节点历史水平时才补采，
// 用中位数区分「线路变慢」和「这一次握手的运气」。
const explicitProbeSamples = 3

func (m *Manager) probePoolNodesOnce(ctx context.Context, nodeName string) ([]NodeProbeOutcome, error) {
	batch, err := m.prepareProbes(ctx, strings.TrimSpace(nodeName), 0)
	if err != nil {
		return nil, err
	}
	batch.samples = explicitProbeSamples
	batch.baselines = m.probeBaselines()
	return m.runProbes(ctx, batch, DefaultProbeConcurrency)
}

// probeBaselines 返回每个节点最近一次探测延迟与全池中位延迟，用于识别离群样本。
func (m *Manager) probeBaselines() probeBaselineSource {
	views, _, _ := m.health.snapshotWithIndex(nil)
	source := probeBaselineSource{byName: make(map[string]int64, len(views))}
	latencies := make([]int64, 0, len(views))
	for _, view := range views {
		if view.Probe == nil || !view.Probe.OK || view.Probe.LatencyMS <= 0 {
			continue
		}
		source.byName[view.Name] = view.Probe.LatencyMS
		latencies = append(latencies, view.Probe.LatencyMS)
	}
	if len(latencies) > 0 {
		source.poolMedian = medianLatency(latencies)
	}
	return source
}

// probeBaselineSource 是补采判断使用的历史参照。
type probeBaselineSource struct {
	byName     map[string]int64
	poolMedian int64
}

// outlier 报告一次延迟是否明显高于参照值（2 倍且多出 300ms 以上）。
func (b probeBaselineSource) outlier(name string, latencyMS int64) bool {
	reference := b.byName[name]
	if reference <= 0 {
		reference = b.poolMedian
	}
	if reference <= 0 {
		// 全池都没有历史（例如冷启动后第一次测试）：只用绝对阈值兜底。
		return latencyMS > 1500
	}
	return latencyMS > reference*2 && latencyMS-reference > 300
}

// ProbeNode is also used as a neutral control in upstream probes.
func (m *Manager) ProbeNode(ctx context.Context, name string) NodeProbeOutcome {
	target := strings.TrimSpace(name)
	if target == "" {
		return NodeProbeOutcome{Error: "egress_pool_node_unknown"}
	}
	out, err := m.probeNodeOnce(ctx, target)
	for attempt := 0; errors.Is(err, errPoolGenerationChanged) && attempt < probeGenerationRetries && ctx.Err() == nil; attempt++ {
		out, err = m.probeNodeOnce(ctx, target)
	}
	if err != nil {
		return NodeProbeOutcome{Name: target, Error: err.Error()}
	}
	return out
}

func (m *Manager) probeNodeOnce(ctx context.Context, target string) (NodeProbeOutcome, error) {
	batch, err := m.prepareProbes(ctx, target, 0)
	if err != nil {
		return NodeProbeOutcome{}, err
	}
	results, err := m.runProbes(ctx, batch, 1)
	if err != nil {
		return NodeProbeOutcome{}, err
	}
	return results[0], nil
}

// medianLatency 返回采样中位数（采样已过滤失败，至少一个元素）。
func medianLatency(values []int64) int64 {
	sorted := append([]int64(nil), values...)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j] < sorted[j-1]; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	return sorted[len(sorted)/2]
}

// measureHandshakeMS 返回到节点入口的 TCP 握手耗时；不可达返回 0。
//
// 只做 TCP connect：不含 TLS、anytls 与出口请求，和只看「TCP ping」的工具同口径。
// 池出站绑定 en1 直连，这里走宿主默认路由，当前环境下是同一条路径。
func (m *Manager) measureHandshakeMS(ctx context.Context, entry RuntimeNodeEntry) int64 {
	server := strings.TrimSpace(entry.Server)
	if server == "" || entry.Port <= 0 || ctx.Err() != nil {
		return 0
	}
	timeoutMS := min(m.probeTimeoutMS, 2000)
	if timeoutMS <= 0 {
		timeoutMS = 2000
	}
	address := net.JoinHostPort(server, strconv.Itoa(entry.Port))
	dialer := net.Dialer{Timeout: time.Duration(timeoutMS) * time.Millisecond}
	dial := func() int64 {
		started := time.Now()
		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return 0
		}
		_ = conn.Close()
		return time.Since(started).Milliseconds()
	}
	// 一次 SYN 排队就可能把 160ms 的链路记成 800ms；握手取最小值才代表路径 RTT。
	// 首个样本正常就不再补测，只有明显偏慢时才多试两次（ping 的最小值口径）。
	best := dial()
	if best > 0 && best <= handshakeSpikeThresholdMS {
		return best
	}
	for attempt := 1; attempt < handshakeSamples && ctx.Err() == nil; attempt++ {
		next := dial()
		if next > 0 && (best <= 0 || next < best) {
			best = next
		}
	}
	return best
}

const (
	// handshakeSpikeThresholdMS 之上视为可能需要复测的握手毛刺。
	handshakeSpikeThresholdMS = 300
	// handshakeSamples 是握手明显偏慢时的最大拨号次数（取最小值）。
	handshakeSamples = 3
)

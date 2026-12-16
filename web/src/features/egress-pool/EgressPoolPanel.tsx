import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from 'react';
import { Empty, Input, InputNumber, Segmented, Spin, Switch, Table, Tag, Tooltip, message } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import {
  AimOutlined,
  ApiOutlined,
  CheckCircleOutlined,
  ClockCircleOutlined,
  ReloadOutlined,
  SearchOutlined,
  StopOutlined,
  SwapOutlined,
  ThunderboltOutlined,
  UnlockOutlined,
  WarningOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import ToolkitStatusTrack from '@/components/toolkit/ToolkitStatusTrack';
import { accountsAPI, watchEgressUpstreams } from '@/services/api';
import { egressPoolAPI } from './egress-pool-api';
import {
  COOLDOWN_RULES,
  eventReasonLabel,
  failureKindLabel,
  formatAgo,
  formatDuration,
  nodeHealth,
  successRate,
  type NodeFilter
} from './egress-pool-presentation';
import type { EgressPoolActionResult, EgressPoolEvent, EgressPoolNode, EgressPoolView } from './types';
import './EgressPoolPanel.css';

// 节点表每页条数：2w 节点时表格不能吃全量数据（见 visibleNodes 的注释）。
const PAGE_SIZE = 50;

const EVENT_ICON: Record<string, JSX.Element> = {
  switch: <SwapOutlined />,
  cooldown: <ClockCircleOutlined />,
  recovered: <CheckCircleOutlined />,
  probe_failed: <WarningOutlined />,
  node_blocked: <StopOutlined />,
  node_unblocked: <CheckCircleOutlined />,
  blocked: <StopOutlined />,
  unblocked: <CheckCircleOutlined />
};

function describeEvent(event: EgressPoolEvent): string {
  switch (event.type) {
    case 'switch':
      return `${event.from || '—'} → ${event.node}${event.reason ? ` · ${eventReasonLabel(event.reason)}` : ''}`;
    case 'cooldown':
      return `${event.node} 冷却 ${formatDuration(event.cooldownMs || 0)} · ${failureKindLabel(event.kind || '')}`;
    case 'recovered':
      return `${event.node} 恢复 · ${eventReasonLabel(event.reason)}${event.latencyMs ? ` · ${event.latencyMs}ms` : ''}`;
    case 'probe_failed':
      return `${event.node} 探测失败`;
    case 'node_blocked':
      return `${event.node} 已手动关闭`;
    case 'node_unblocked':
      return `${event.node} 已取消手动关闭`;
    case 'blocked':
      return `${event.node} 被拦截 · ${eventReasonLabel(event.reason)}`;
    case 'unblocked':
      return `${event.node} 已放行 · ${eventReasonLabel(event.reason)}`;
    default:
      return event.node;
  }
}

function shortRef(ref: string) {
  return ref.length > 14 ? `${ref.slice(0, 9)}…${ref.slice(-4)}` : ref;
}

/**
 * 出口池面板：哪个账号经哪个节点出网、每个节点的成败与冷却、恢复探测与事件流。
 * 数据来自 GET /v0/webui/egress-pool（节点账本，见 lib/runtime/egress-pool-node-health.js）。
 */
export default function EgressPoolPanel() {
  const [view, setView] = useState<EgressPoolView | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [filter, setFilter] = useState<NodeFilter>('all');
  const [query, setQuery] = useState('');
  const [busy, setBusy] = useState('');
  const [latencyDraft, setLatencyDraft] = useState<number | null | undefined>();
  const [page, setPage] = useState(1);
  const [accountLabels, setAccountLabels] = useState<Record<string, string>>({});
  // 本地时钟：冷却倒计时按秒走，不必每秒请求服务端。
  const fetchedAtRef = useRef(Date.now());
  const [now, setNow] = useState(Date.now());
  const request = useRef(0);
  const queryRef = useRef({ page, filter, query });
  const versionRef = useRef('');

  const load = useCallback(async (force = false) => {
    const id = ++request.current;
    if (force) versionRef.current = '';
    try {
      const next = await egressPoolAPI.view({ ...queryRef.current, pageSize: PAGE_SIZE, version: versionRef.current });
      if (id !== request.current) return;
      // 304 沿用原快照，也要保留它的时间锚点，否则每次刷新都延长冷却。
      if (next) {
        fetchedAtRef.current = Date.now();
        setView(next);
        versionRef.current = next.version || '';
      }
      setError('');
      return next;
    } catch (loadError: unknown) {
      if (id === request.current) setError((loadError as Error)?.message?.trim() || '出口池状态读取失败');
    } finally {
      if (id === request.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    queryRef.current = { page, filter, query };
    setLoading(true);
    void load(true);
    return () => { request.current++; };
  }, [page, filter, query, load]);
  // 共享上游变更通知，不重启周期轮询。回到前台或重连时也补读一次。
  useEffect(() => {
    if (!autoRefresh) return;
    const source = watchEgressUpstreams();
    const refresh = () => {
      if (document.visibilityState === 'visible') void load();
    };
    source.onmessage = refresh;
    document.addEventListener('visibilitychange', refresh);
    return () => {
      source.close();
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [autoRefresh, load]);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  useEffect(() => {
    accountsAPI.list()
      .then((response) => {
        const labels: Record<string, string> = {};
        (response.accounts || []).forEach((account) => {
          labels[account.accountRef] = `${account.provider} · ${account.displayName || account.email || shortRef(account.accountRef)}`;
        });
        setAccountLabels(labels);
      })
      .catch(() => {});
  }, []);

  const elapsed = Math.max(0, now - fetchedAtRef.current);
  const serverNow = (view?.serverTime || fetchedAtRef.current) + elapsed;
  const status = view?.status || null;
  const activeNode = status?.ready ? status.activeNode || '' : '';
  // 服务端返回的**当前页**（筛选/排序/分页都在服务端做，见 lib/runtime/egress-pool-node-view.js）。
  // 前端不再对全量做过滤或切片 —— 那会让「服务端给了 50 条、前端又筛掉几条」，页数对不上。
  const nodes = useMemo(() => view?.nodes || [], [view]);
  const pagination = view?.pagination;
  const safePage = pagination?.page ?? page;
  const changeFilter = (next: NodeFilter) => { setPage(1); setFilter(next); };
  const changeQuery = (next: string) => { setPage(1); setQuery(next); };

  // 只在这一页上逐秒重算倒计时（50 条/秒，代价可忽略）。
  const visibleNodes = useMemo(() => nodes.map((node) => {
    const remaining = Math.max(0, node.cooldownRemainingMs - elapsed);
    return { ...node, cooldownRemainingMs: remaining, cooling: node.cooling && remaining > 0 };
  }), [nodes, elapsed]);
  // 计数走**服务端**（分页后前端只有一页数据，自己数会得出「本页 3 个冷却」这种错数）。
  // 没有 nodeCounts（全量旧行为）时才回退到本地统计。
  const nodeCounts = useMemo(() => view?.nodeCounts || {
    all: nodes.length,
    healthy: nodes.filter((node) => !node.blocked && !node.cooling && !(node.probe && node.probe.ok === false)).length,
    cooling: nodes.filter((node) => node.cooling).length,
    blocked: nodes.filter((node) => node.blocked).length,
    used: nodes.filter((node) => node.uses > 0).length
  }, [view, nodes]);
  const coolingCount = nodeCounts.cooling;
  const blockedCount = nodeCounts.blocked;
  const policy = view?.nodePolicy || null;
  const probedOk = useMemo(() => nodes.filter((node) => node.probe?.ok).length, [nodes]);
  const activeEntry = useMemo(() => nodes.find((node) => node.name === activeNode), [nodes, activeNode]);
  const accountLabel = (ref: string) => accountLabels[ref] || shortRef(ref);

  const runAction = async (key: string, action: () => Promise<EgressPoolActionResult>, success: string) => {
    if (busy) return false;
    setBusy(key);
    try {
      const result = await action();
      if (!result.ok) {
        message.warning(result.message?.trim() || result.error?.trim() || '操作未完成');
      } else if (key.startsWith('probe:')) {
        const results = result.results || [];
        const failed = results.filter((item) => !item.ok);
        if (!results.length) message.warning('没有返回节点探测结果');
        else if (failed.length === 1 && results.length === 1) message.warning(failed[0].error?.trim() || '节点探测失败');
        else if (failed.length) message.warning(`${results.length - failed.length} 个节点探测通过，${failed.length} 个失败`);
        else message.success(`${results.length} 个节点探测通过`);
      } else if (result.removed === 0) {
        message.info('没有手动关闭的节点');
      } else if (key !== 'lifecycle') {
        message.success(success);
      }
      const latest = await load(true);
      if (key === 'lifecycle' && result.ok) {
        if (!latest?.status) message.warning('操作已返回，尚未确认出口池状态，请刷新');
        else if (latest.status.ready === status?.ready) message.warning(latest.status.lastError?.trim() || '出口池状态尚未改变，请刷新确认');
        else message.success(success);
      }
      return result.ok;
    } catch (actionError: unknown) {
      message.error((actionError as Error)?.message?.trim() || '操作失败');
      await load(true);
      return false;
    } finally {
      setBusy('');
    }
  };

  const saveLatency = async () => {
    const maxMs = latencyDraft;
    if (maxMs == null || !Number.isInteger(maxMs) || maxMs < 100 || maxMs > 15000) return;
    const saved = await runAction('policy:maxMs', () => egressPoolAPI.updatePolicy({ latency: { maxMs } }), `延迟阈值已设为 ${maxMs}ms`);
    if (saved) setLatencyDraft(undefined);
  };

  const columns: ColumnsType<EgressPoolNode> = [
    {
      title: '节点',
      key: 'node',
      render: (_value, node) => (
        <div className="egress-node-cell">
          <span className="egress-node-label">{node.label}</span>
          <span className="egress-node-meta">
            <code>{node.name}</code>
            <span>{node.protocol} · {node.server}:{node.port}</span>
          </span>
        </div>
      )
    },
    {
      title: '状态',
      key: 'status',
      width: 210,
      render: (_value, node) => {
        const health = nodeHealth(node, activeNode);
        return (
          <div className="egress-status-cell" data-tone={health.tone}>
            <span className="egress-status-dot" aria-hidden="true" />
            <span>{health.label}</span>
            {node.cooling && (
              <span className="egress-countdown" aria-label="剩余冷却">{formatDuration(node.cooldownRemainingMs)}</span>
            )}
            {node.blocked && node.blockedDetail && (
              <span className="egress-block-detail" title={node.blockedDetail}>{node.blockedDetail}</span>
            )}
          </div>
        );
      }
    },
    {
      title: '延迟',
      key: 'probe',
      width: 110,
      render: (_value, node) => node.probe
        ? (
          <Tooltip title={`探测于 ${formatAgo(node.probe.at, serverNow)}`}>
            <span className="egress-latency" data-ok={node.probe.ok || undefined}>
              {node.probe.ok ? `${node.probe.latencyMs}ms` : '超时'}
            </span>
          </Tooltip>
        )
        : <span className="egress-muted">—</span>
    },
    {
      title: '请求',
      key: 'uses',
      width: 150,
      render: (_value, node) => {
        const rate = successRate(node);
        return (
          <div className="egress-usage-cell">
            <span>{node.uses} 次 · {rate === null ? '—' : `${rate}%`}</span>
            <span className="egress-rate-bar" aria-hidden="true">
              <span style={{ '--aih-fill': (rate ?? 0) / 100 } as CSSProperties} />
            </span>
          </div>
        );
      }
    },
    {
      title: '最近失败',
      key: 'failure',
      width: 150,
      render: (_value, node) => node.lastFailureAt
        ? (
          <Tooltip title={Object.entries(node.failuresByKind).map(([kind, count]) => `${failureKindLabel(kind)} ${count} 次`).join(' / ')}>
            <span className="egress-failure">
              {failureKindLabel(node.lastFailureKind)}
              <small>{formatAgo(node.lastFailureAt, serverNow)}</small>
            </span>
          </Tooltip>
        )
        : <span className="egress-muted">无</span>
    },
    {
      title: '关联账号',
      key: 'accounts',
      width: 120,
      render: (_value, node) => node.accounts.length
        ? (
          <Tooltip
            title={(
              <div className="egress-account-tip">
                {node.accounts.map((entry) => (
                  <div key={entry.accountRef}>
                    {accountLabel(entry.accountRef)}{entry.active ? ' · 当前车道' : ''}
                    {entry.uses > 0 ? ` · ${entry.uses} 次 · ${formatAgo(entry.lastUsedAt, serverNow)}` : ' · 尚无请求'}
                  </div>
                ))}
              </div>
            )}
          >
            <Tag className="egress-account-count">
              当前 {node.accounts.filter((entry) => entry.active).length} · 用过 {node.accounts.filter((entry) => entry.uses > 0).length}
            </Tag>
          </Tooltip>
        )
        : <span className="egress-muted">—</span>
    },
    {
      title: '操作',
      key: 'actions',
      width: 240,
      render: (_value, node) => (
        <div className="egress-actions">
          <Tooltip title={node.blocked && node.blockedReason === 'node_blocked_manual' ? '取消手动关闭，仍受其它拦截策略限制' : '手动关闭：不再被选中出网（按节点 ID 记，重启后仍有效）'}>
            <Button
              size="small"
              danger={node.blockedReason !== 'node_blocked_manual'}
              disabled={!node.nodeId || Boolean(busy) || loading}
              type={node.blocked && node.blockedReason === 'node_blocked_manual' ? 'primary' : 'default'}
              icon={<StopOutlined />}
              loading={busy === `block:${node.nodeId}`}
              onClick={() => void runAction(
                `block:${node.nodeId}`,
                () => egressPoolAPI.setBlocked(node.nodeId, !(node.blocked && node.blockedReason === 'node_blocked_manual')),
                node.blocked && node.blockedReason === 'node_blocked_manual' ? `已取消手动关闭 ${node.label}` : `已关闭 ${node.label}`
              )}
              aria-label={`${node.blockedReason === 'node_blocked_manual' ? '取消手动关闭' : '手动关闭'} ${node.label}`}
            />
          </Tooltip>
          <Tooltip title="切到这个节点出网">
            <Button
              size="small"
              icon={<AimOutlined />}
              disabled={!node.nodeId || Boolean(busy) || loading || !status?.ready || node.name === activeNode || node.blocked || node.cooling}
              loading={busy === `select:${node.nodeId}`}
              onClick={() => void runAction(`select:${node.nodeId}`, () => egressPoolAPI.select(node.nodeId), `已切到 ${node.label}`)}
              aria-label={`切换到 ${node.label}`}
            />
          </Tooltip>
          <Tooltip title="立即探测这个节点">
            <Button
              size="small"
              icon={<ThunderboltOutlined />}
              disabled={!node.nodeId || Boolean(busy) || loading || !status?.ready}
              loading={busy === `probe:${node.nodeId}`}
              onClick={() => void runAction(`probe:${node.nodeId}`, () => egressPoolAPI.probe(node.nodeId), '探测完成')}
              aria-label={`探测 ${node.label}`}
            />
          </Tooltip>
          {node.cooling && (
            <Tooltip title="解除冷却，让轮换重新使用它">
              <Button
                size="small"
                icon={<UnlockOutlined />}
                disabled={!node.nodeId || Boolean(busy) || loading}
                loading={busy === `clear:${node.nodeId}`}
                onClick={() => void runAction(`clear:${node.nodeId}`, () => egressPoolAPI.clearCooldown(node.nodeId), '已解除冷却')}
                aria-label={`解除 ${node.label} 冷却`}
              />
            </Tooltip>
          )}
        </div>
      )
    }
  ];

  const starting = status?.starting || (busy === 'lifecycle' && !status?.ready);
  const readyTone = status?.ready ? 'success' : starting ? 'info' : 'warning';
  const readyValue = status?.ready ? '运行中' : starting ? '启动中' : '未运行';

  return (
    <section className="toolkit-page toolkit-domain-panel egress-pool-panel" aria-labelledby="egress-pool-title">
      <header className="toolkit-panel-header">
        <div>
          <div className="toolkit-panel-kicker">EGRESS POOL</div>
          <h2 id="egress-pool-title">出口池</h2>
          <p>账号绑定「出口池」后经这里的节点出网：被限的节点自动冷却跳过，不可达的节点每分钟探测、通过即恢复。</p>
        </div>
        <div className="toolkit-header-actions">
          <span className="egress-auto-refresh">
            <Switch size="small" checked={autoRefresh} onChange={setAutoRefresh} aria-label="自动刷新" />
            <span>自动刷新</span>
          </span>
          <Button
            icon={status?.ready ? <StopOutlined /> : <ApiOutlined />}
            loading={busy === 'lifecycle'}
            disabled={Boolean(busy) || loading || !view?.available || Boolean(starting)}
            onClick={() => void runAction(
              'lifecycle',
              () => status?.ready ? egressPoolAPI.stop() : egressPoolAPI.start(),
              status?.ready ? '出口池已停止' : '出口池已启动'
            )}
          >
            {status?.ready ? '停止池' : '启动池'}
          </Button>
          <Button
            icon={<ThunderboltOutlined />}
            disabled={Boolean(busy) || !status?.ready || !nodeCounts.all}
            loading={busy === 'probe:all'}
            onClick={() => void runAction('probe:all', () => egressPoolAPI.probe(), '全部节点探测完成')}
          >
            全部探测
          </Button>
          <Button icon={<ReloadOutlined />} loading={loading} disabled={Boolean(busy)} onClick={() => { setLoading(true); void load(true); }}>刷新</Button>
        </div>
      </header>

      {error && <InlineNote tone="error" description={error}>出口池状态读取失败</InlineNote>}

      {loading && !view ? (
        <div className="toolkit-loading"><Spin size="large" tip="正在读取出口池" /></div>
      ) : view && !view.available ? (
        <InlineNote tone="info" description="当前 server 未启用出口池。">出口池不可用</InlineNote>
      ) : view ? (
        <div className="egress-pool-body aih-stagger">
          <ToolkitStatusTrack
            ariaLabel="出口池状态"
            items={[
              {
                label: '内核',
                value: readyValue,
                detail: status?.ready ? status.proxyUrl : (status?.lastError || '有账号绑定出口池时自动启动'),
                tone: readyTone
              },
              {
                label: '节点',
                value: `${nodeCounts.healthy} / ${nodeCounts.all} 可用`,
                detail: `${coolingCount} 个冷却中 · ${blockedCount} 个被拦截 · 本页 ${probedOk} 个探测通过`,
                tone: !nodeCounts.all ? 'neutral' : nodeCounts.healthy < nodeCounts.all ? 'warning' : 'success'
              },
              {
                label: '当前出口',
                value: activeEntry?.label || activeNode || '—',
                detail: activeEntry ? `${activeEntry.name} · ${activeEntry.server}` : activeNode ? '当前出口不在本页' : status?.ready ? '暂未选定出口' : readyValue,
                tone: 'info'
              },
              {
                label: '绑定账号',
                value: `${view.boundAccounts.length} 个`,
                detail: view.boundAccounts.slice(0, 3).map((entry) => accountLabel(entry.accountRef)).join('、') || '还没有账号绑定出口池',
                tone: view.boundAccounts.length ? 'info' : 'neutral'
              }
            ]}
          />

          <ul className="egress-rules" aria-label="冷却规则">
            {COOLDOWN_RULES.map((rule) => (
              <li key={rule.kind} data-kind={rule.kind}>
                <strong>{rule.label}</strong>
                <span>{rule.detail}</span>
              </li>
            ))}
          </ul>

          <section className="egress-policy" aria-label="节点拦截策略">
            <div className="egress-policy-head">
              <StopOutlined />
              <strong>节点拦截策略</strong>
              <small>{policy ? policy.summary : '未启用任何拦截'}</small>
            </div>
            <div className="egress-policy-controls">
              <label className="egress-policy-item">
                <Switch
                  size="small"
                  checked={Boolean(policy?.latency.enabled)}
                  loading={busy === 'policy:latency'}
                  disabled={Boolean(busy) || !policy || !status?.ready}
                  onChange={(checked) => void runAction(
                    'policy:latency',
                    () => egressPoolAPI.updatePolicy({ latency: { enabled: checked } }),
                    checked ? '已启用延迟拦截' : '已关闭延迟拦截'
                  )}
                />
                <span>
                  延迟拦截
                  <InputNumber
                    size="small"
                    min={100}
                    max={15000}
                    step={500}
                    precision={0}
                    value={latencyDraft === undefined ? policy?.latency.maxMs ?? 3000 : latencyDraft}
                    disabled={Boolean(busy) || !status?.ready || !policy?.latency.enabled}
                    onChange={setLatencyDraft}
                    addonAfter="ms"
                    aria-label="延迟阈值"
                  />
                  <Button
                    size="small"
                    loading={busy === 'policy:maxMs'}
                    disabled={Boolean(busy) || !status?.ready || !policy?.latency.enabled || latencyDraft == null || latencyDraft === policy.latency.maxMs || latencyDraft < 100 || latencyDraft > 15000}
                    onClick={() => void saveLatency()}
                  >保存阈值</Button>
                  <small>探测延迟超过它的节点不再被选中（默认 3000ms）</small>
                </span>
              </label>
              <label className="egress-policy-item">
                <Switch
                  size="small"
                  checked={Boolean(policy?.unreachable.enabled)}
                  loading={busy === 'policy:unreachable'}
                  disabled={Boolean(busy) || !policy || !status?.ready}
                  onChange={(checked) => void runAction(
                    'policy:unreachable',
                    () => egressPoolAPI.updatePolicy({ unreachable: { enabled: checked } }),
                    checked ? '已启用「连不上」拦截' : '已关闭「连不上」拦截'
                  )}
                />
                <span>
                  连不上拦截
                  <small>探测超时 / 拒绝的节点不再被选中；被拦的节点仍会定期重探，恢复正常后自动放行</small>
                </span>
              </label>
              <label className="egress-policy-item">
                <span>
                  手动关闭 <strong>{policy?.disabledCount ?? 0}</strong> 个
                  <small>在节点行上点「关闭」；按节点 ID 记录，重启与节点重排后仍然有效</small>
                </span>
                {Boolean(policy?.disabledCount) && (
                  <Button
                    size="small"
                    icon={<UnlockOutlined />}
                    loading={busy === 'policy:clear'}
                    disabled={Boolean(busy) || !policy || !status?.ready}
                    onClick={() => void runAction('policy:clear', () => egressPoolAPI.clearDisabled(), '已清除全部手动关闭记录')}
                  >
                    全部放行
                  </Button>
                )}
              </label>
            </div>
          </section>

          <div className="egress-pool-grid">
            <section className="egress-nodes" aria-label="节点">
              <div className="egress-toolbar">
                <Segmented
                  value={filter}
                  onChange={(value) => changeFilter(value as NodeFilter)}
                  options={[
                    { label: `全部 ${nodeCounts.all}`, value: 'all' },
                    { label: `可用 ${nodeCounts.healthy}`, value: 'healthy' },
                    { label: `冷却中 ${nodeCounts.cooling}`, value: 'cooling' },
                    { label: `已拦截 ${nodeCounts.blocked}`, value: 'blocked' },
                    { label: `用过 ${nodeCounts.used}`, value: 'used' }
                  ]}
                />
                <Input
                  allowClear
                  prefix={<SearchOutlined />}
                  placeholder="搜索节点名 / 服务器"
                  value={query}
                  onChange={(event) => changeQuery(event.target.value)}
                  aria-label="搜索节点"
                />
              </div>
              <Table
                size="small"
                rowKey={(node) => node.nodeId || node.name}
                loading={loading}
                className="egress-node-table"
                columns={columns}
                dataSource={visibleNodes}
                pagination={(pagination?.total ?? 0) > PAGE_SIZE
                  ? {
                      current: safePage,
                      pageSize: pagination?.pageSize ?? PAGE_SIZE,
                      total: pagination?.total ?? 0,
                      showSizeChanger: false,
                      onChange: setPage
                    }
                  : false}
                rowClassName={(node) => [
                  node.name === activeNode ? 'egress-row-active' : '',
                  node.cooling ? 'egress-row-cooling' : '',
                  node.blocked ? 'egress-row-blocked' : ''
                ].filter(Boolean).join(' ')}
                locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有匹配的节点" /> }}
                scroll={{ x: 1020 }}
              />
            </section>

            <aside className="egress-events" aria-label="最近事件">
              <div className="egress-events-head">
                <ApiOutlined />
                <strong>最近事件</strong>
                <small>{view.events.length} 条</small>
              </div>
              {view.events.length === 0 ? (
                <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有切换或冷却" />
              ) : (
                <ol className="egress-event-list">
                  {view.events.slice(0, 60).map((event) => (
                    <li key={`${event.at}-${event.type}-${event.node}`} data-type={event.type}>
                      <span className="egress-event-icon" aria-hidden="true">{EVENT_ICON[event.type]}</span>
                      <span className="egress-event-body">
                        <span>{describeEvent(event)}</span>
                        <small>
                          {formatAgo(event.at, serverNow)}
                          {event.accountRef ? ` · ${accountLabel(event.accountRef)}` : ''}
                          {event.model ? ` · ${event.model}` : ''}
                        </small>
                      </span>
                    </li>
                  ))}
                </ol>
              )}
            </aside>
          </div>
        </div>
      ) : null}
    </section>
  );
}

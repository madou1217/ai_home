import { useCallback, useEffect, useMemo, useState, useSyncExternalStore, type CSSProperties } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { Input, InputNumber, Segmented, Select, Switch, Table, Tag, Tooltip, message } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import {
  AimOutlined,
  ApiOutlined,
  CheckCircleOutlined,
  ClockCircleOutlined,
  CopyOutlined,
  EyeOutlined,
  RadarChartOutlined,
  ReloadOutlined,
  SearchOutlined,
  StopOutlined,
  SwapOutlined,
  ThunderboltOutlined,
  UnlockOutlined,
  WarningOutlined
} from '@ant-design/icons';
import HudStateView from '@/components/hud/HudStateView';
import HudSkeleton from '@/components/ui/HudSkeleton';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import ToolkitStatusTrack from '@/components/toolkit/ToolkitStatusTrack';
import { copyText } from '@/components/toolkit/proxy-pool/proxy-pool-utils';
import { accountsAPI } from '@/services/api';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { egressPoolAPI } from './egress-pool-api';
import {
  COOLDOWN_RULES,
  eventReasonLabel,
  failureKindLabel,
  formatAgo,
  formatDuration,
  isActiveNode,
  nodeHealth,
  poolDirectory,
  successRate,
  type NodeFilter
} from './egress-pool-presentation';
import type { EgressPoolActionResult, EgressPoolEvent, EgressPoolNode } from './types';
import { useEgressPoolView } from './use-egress-pool-view';
import { WindowsTunGuardStatus } from './WindowsTunGuardStatus';
import EgressNodeInspectDrawer from './EgressNodeInspectDrawer';
import './EgressPoolPanel.css';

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

function NodeIdentity({
  node,
  labels,
  onInspect
}: {
  node: EgressPoolNode;
  labels: Map<string, string>;
  onInspect?: (node: EgressPoolNode) => void;
}) {
  const poolIds = [...new Set(node.poolIds || [])];
  const name = node.label || node.name;
  const address = `${node.protocol} · ${node.server}:${node.port}`;
  return (
    <div className="egress-node-cell">
      <div className="egress-node-heading">
        {onInspect ? (
          <Tooltip title="点击查看节点实时连接与 AIH Provider 请求追踪">
            <button
              type="button"
              className="egress-node-label egress-node-label-btn"
              title={name}
              onClick={() => onInspect(node)}
            >
              {name}
            </button>
          </Tooltip>
        ) : (
          <span className="egress-node-label" title={name}>{name}</span>
        )}
        <Tooltip trigger={['hover', 'focus']} title={poolIds.length ? (
          <div className="egress-pool-list">
            {poolIds.map((id) => <div key={id}>{labels.get(id) || id}</div>)}
          </div>
        ) : '未归属任何池'}>
          <span className="egress-memberships" tabIndex={0}>所属池 {poolIds.length}</span>
        </Tooltip>
      </div>
      {node.nodeId ? (
        <Tooltip title={`复制节点 ID：${node.nodeId}`}>
          <button
            type="button"
            className="egress-node-id"
            aria-label={`复制节点 ID ${node.nodeId}`}
            onClick={() => void copyText(node.nodeId, '节点 ID 已复制')}
          >
            <code>ID {node.nodeId}</code><CopyOutlined />
          </button>
        </Tooltip>
      ) : <span className="egress-muted">无节点 ID</span>}
      <span className="egress-node-meta" title={address}>
        {node.name !== name && <code title={node.name}>{node.name}</code>}
        <span>{address}</span>
      </span>
    </div>
  );
}

function activeScopeKey() {
  return resolveActiveTransportTarget().scopeKey;
}

export default function EgressPoolPanel() {
  // 切换 Server 时连同 SSE、池目录和旧操作一起隔离，不能把旧节点 ID 发到新目标。
  const scopeKey = useSyncExternalStore(subscribeTransportTargetChange, activeScopeKey);
  return <EgressPoolContent key={scopeKey} />;
}

function EgressPoolContent() {
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const [autoRefresh, setAutoRefresh] = useState(true);
  const { selection, changeFilters, changePage, view, pageView, nodeCounts, fetchedAt, loading, error, load } = useEgressPoolView(autoRefresh);
  const { poolId, filter, query } = selection;
  const [busy, setBusy] = useState('');
  const [latencyDraft, setLatencyDraft] = useState<number | null | undefined>();
  const [accountLabels, setAccountLabels] = useState<Record<string, string>>({});
  const [inspectedNode, setInspectedNode] = useState<EgressPoolNode | null>(null);
  // 本地时钟：冷却倒计时按秒走，不必每秒请求服务端。
  const [now, setNow] = useState(Date.now());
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

  const elapsed = Math.max(0, now - (fetchedAt ?? now));
  const serverNow = (view?.serverTime || fetchedAt || now) + elapsed;
  const status = view?.status;
  const policy = view?.nodePolicy;
  const activeNode = status?.ready ? status.activeNode || '' : '';
  const activeNodeId = status?.ready ? status.activeNodeId : undefined;
  const directory = useMemo(() => poolDirectory(view?.pools || []), [view?.pools]);
  const missingPool = Boolean(poolId && !directory.labels.has(poolId));
  const poolOptions = useMemo(() => [
    { value: '', label: '全部池（含未归属）' },
    ...(missingPool ? [{ value: poolId, label: `已失效 · ${poolId}`, disabled: true }] : []),
    ...directory.options
  ], [directory, missingPool, poolId]);

  // 只展示服务端已筛选、排序和分页的结果。池消失时保留原 ID，不回落到全局行。
  const nodes = useMemo(() => missingPool ? [] : pageView?.nodes || [], [pageView, missingPool]);
  const pagination = missingPool ? undefined : pageView?.pagination;
  const visibleNodes = useMemo(() => nodes.map((node) => {
    const remaining = Math.max(0, node.cooldownRemainingMs - elapsed);
    return { ...node, cooldownRemainingMs: remaining, cooling: node.cooling && remaining > 0 };
  }), [nodes, elapsed]);

  // 同步正在观测的节点快照，确保延迟/状态/冷却倒计时在抽屉中实时刷新。
  const liveInspectedNode = useMemo(() => {
    if (!inspectedNode) return null;
    return visibleNodes.find((item) =>
      (inspectedNode.nodeId && item.nodeId === inspectedNode.nodeId) || item.name === inspectedNode.name
    ) || inspectedNode;
  }, [inspectedNode, visibleNodes]);

  // 支持从应用看台 / 流量观测通过 `?panel=egress-pool&node=<nodeId|name>` 无缝直达节点详情抽屉。
  const deepLinkNode = (searchParams.get('node') || '').trim();
  useEffect(() => {
    if (!deepLinkNode) return;
    const key = deepLinkNode.toLowerCase();
    const match = (list: EgressPoolNode[]) => list.find((n) =>
      (n.nodeId && n.nodeId.toLowerCase() === key)
      || n.name.toLowerCase() === key
      || (n.label && n.label.toLowerCase() === key)
    );
    const localHit = match(visibleNodes);
    if (localHit) {
      setInspectedNode(localHit);
      return;
    }
    let cancelled = false;
    void egressPoolAPI.view({ page: 1, pageSize: 20, query: deepLinkNode })
      .then((res) => {
        if (cancelled || !res?.nodes?.length) return;
        const found = match(res.nodes) || res.nodes[0];
        if (found) setInspectedNode(found);
      })
      .catch(() => {});
    return () => { cancelled = true; };
  }, [deepLinkNode, visibleNodes]);

  const closeInspectNode = useCallback(() => {
    setInspectedNode(null);
    if (searchParams.has('node')) {
      const next = new URLSearchParams(searchParams);
      next.delete('node');
      setSearchParams(next, { replace: true });
    }
  }, [searchParams, setSearchParams]);
  const activeEntry = nodes.find((node) => isActiveNode(node, activeNode, activeNodeId));
  const activeLabel = status?.ready ? status.activeNodeLabel || activeEntry?.label || activeNode || activeNodeId : '';
  const activeDetail = activeNodeId || activeEntry?.nodeId || activeNode;
  const actionsDisabled = Boolean(busy || error || !pageView);
  const accountLabel = (ref: string) => accountLabels[ref] || shortRef(ref);
  const laneIssues = [
    { refs: status?.laneOverflowAccounts, label: '等待车道' },
    { refs: status?.reducedSessionAccounts, label: '会话车道减少' },
    { refs: status?.sharedFallbackAccounts, label: '临时共享' }
  ].filter(({ refs }) => refs?.length);
  const hasLaneCount = status?.ready && status.laneCount != null && status.laneSlots != null;

  const runAction = async (key: string, action: () => Promise<EgressPoolActionResult>, success: string) => {
    if (actionsDisabled) return false;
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
      render: (_value, node) => <NodeIdentity node={node} labels={directory.labels} onInspect={setInspectedNode} />
    },
    {
      title: '状态',
      key: 'status',
      width: 124,
      render: (_value, node) => {
        const health = nodeHealth(node, activeNode, activeNodeId);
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
      title: '延迟 / 链路',
      key: 'probe',
      width: 96,
      render: (_value, node) => {
        const handshake = node.probe?.handshakeMs;
        if (!node.probe) {
          return <span className="egress-muted">—</span>;
        }
        return (
          <Tooltip
            title={`端到端实测：TCP + TLS + 代理协议 + 出口请求（探测于 ${formatAgo(node.probe.at, serverNow)}）；链路：到节点入口的 TCP 握手耗时`}
          >
            <div className="egress-latency-cell">
              <span className="egress-latency" data-ok={node.probe.ok || undefined}>
                {node.probe.ok ? `${node.probe.latencyMs}ms` : '超时'}
              </span>
              <span className="egress-handshake">
                链路 {handshake ? `${handshake}ms` : '—'}
              </span>
            </div>
          </Tooltip>
        );
      }
    },
    {
      title: '请求',
      key: 'uses',
      width: 98,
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
      width: 100,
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
      width: 102,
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
              当前 {node.accounts.filter((entry) => entry.active).length} · 用 {node.accounts.filter((entry) => entry.uses > 0).length}
            </Tag>
          </Tooltip>
        )
        : <span className="egress-muted">—</span>
    },
    {
      title: '全局操作',
      key: 'actions',
      width: 178,
      render: (_value, node) => {
        const manual = node.blocked && node.blockedReason === 'node_blocked_manual';
        return (
          <div className="egress-actions">
            <Tooltip title="观测该节点的实时连接与 AIH Provider 请求">
              <Button
                size="small"
                icon={<EyeOutlined />}
                onClick={() => setInspectedNode(node)}
                aria-label={`观测节点 ${node.label}`}
              />
            </Tooltip>
            <Tooltip title={manual ? '全局取消手动关闭，仍受其他拦截策略限制' : '手动关闭：该节点在全部池中停用，重启后仍有效'}>
              <Button
                size="small"
                danger={!manual}
                disabled={!node.nodeId || actionsDisabled}
                type={manual ? 'primary' : 'default'}
                icon={manual ? <UnlockOutlined /> : <StopOutlined />}
                loading={busy === `block:${node.nodeId}`}
                onClick={() => void runAction(
                  `block:${node.nodeId}`,
                  () => egressPoolAPI.setBlocked(node.nodeId, !manual),
                  manual ? `已全局取消手动关闭 ${node.label}` : `已在全部池中关闭 ${node.label}`
                )}
                aria-label={`${manual ? '取消手动关闭' : '手动关闭'} ${node.label}（全部池）`}
              >
                {manual ? '放行' : '关闭'}
              </Button>
            </Tooltip>
            <Tooltip title="将全局出口切到这个节点">
              <Button
                size="small"
                icon={<AimOutlined />}
                disabled={!node.nodeId || actionsDisabled || !status?.ready || isActiveNode(node, activeNode, activeNodeId) || node.blocked || node.cooling}
                loading={busy === `select:${node.nodeId}`}
                onClick={() => void runAction(`select:${node.nodeId}`, () => egressPoolAPI.select(node.nodeId), `全局出口已切到 ${node.label}`)}
                aria-label={`全局出口切换到 ${node.label}`}
              />
            </Tooltip>
            <Tooltip title={manual ? '已全局关闭，请先放行' : '立即探测这个节点'}>
              <Button
                size="small"
                icon={<ThunderboltOutlined />}
                disabled={manual || !node.nodeId || actionsDisabled || !status?.ready}
                loading={busy === `probe:${node.nodeId}`}
                onClick={() => void runAction(`probe:${node.nodeId}`, () => egressPoolAPI.probe(node.nodeId), '探测完成')}
                aria-label={`探测 ${node.label}`}
              />
            </Tooltip>
            {node.cooling && (
              <Tooltip title="全局解除该节点的冷却">
                <Button
                  size="small"
                  icon={<UnlockOutlined />}
                  disabled={!node.nodeId || actionsDisabled}
                  loading={busy === `clear:${node.nodeId}`}
                  onClick={() => void runAction(`clear:${node.nodeId}`, () => egressPoolAPI.clearCooldown(node.nodeId), '已解除冷却')}
                  aria-label={`解除 ${node.label} 冷却`}
                />
              </Tooltip>
            )}
          </div>
        );
      }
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
          <p>按池筛选只改变节点列表，不切换全局出口。手动关闭后，全部池都不再使用或探测该节点。</p>
        </div>
        <div className="toolkit-header-actions">
          <span className="egress-auto-refresh">
            <Switch size="small" checked={autoRefresh} onChange={setAutoRefresh} aria-label="自动刷新" />
            <span>自动刷新</span>
          </span>
          <Button
            icon={status?.ready ? <StopOutlined /> : <ApiOutlined />}
            loading={busy === 'lifecycle'}
            disabled={actionsDisabled || !view?.available || Boolean(starting)}
            onClick={() => void runAction(
              'lifecycle',
              () => status?.ready ? egressPoolAPI.stop() : egressPoolAPI.start(),
              status?.ready ? '出口池已停止' : '出口池已启动'
            )}
          >
            {status?.ready ? '全局停止' : '全局启动'}
          </Button>
          <Button
            icon={<ThunderboltOutlined />}
            disabled={actionsDisabled || !status?.ready || !status.nodeCount}
            loading={busy === 'probe:all'}
            onClick={() => void runAction('probe:all', () => egressPoolAPI.probe(), '全部节点探测完成')}
          >
            全局探测
          </Button>
          <Button
            icon={<RadarChartOutlined />}
            onClick={() => navigate('/toolkit?panel=network-traffic&tab=live')}
          >
            实时流量
          </Button>
          <Button icon={<ReloadOutlined />} loading={loading} disabled={Boolean(busy)} onClick={() => void load(true)}>刷新</Button>
        </div>
      </header>
      <WindowsTunGuardStatus />

      {error && <InlineNote tone="error" description={error}>出口池状态读取失败</InlineNote>}

      {loading && !view ? (
        <HudSkeleton variant="cards" count={4} columns={2} label="正在读取出口池" />
      ) : view && !view.available ? (
        <InlineNote tone="info" description="当前 server 未启用出口池。">出口池不可用</InlineNote>
      ) : view ? (
        <div className="egress-pool-body aih-stagger">
          <ToolkitStatusTrack
            ariaLabel="全局出口池状态"
            items={[
              {
                label: '全局内核',
                value: readyValue,
                detail: status?.ready ? status.proxyUrl : (status?.lastError || '有账号绑定出口池时自动启动'),
                tone: readyTone
              },
              {
                label: '全局出口',
                value: <span title={activeLabel}>{activeLabel || '—'}</span>,
                detail: activeDetail ? <span title={activeDetail}>{activeDetail}</span> : status?.ready ? '暂未选定出口' : readyValue,
                tone: activeLabel ? 'info' : 'neutral'
              },
              {
                label: '全局节点',
                value: `${status?.nodeCount ?? 0} 个`,
                detail: `冷却 ${status?.coolingCount ?? 0} · 手动关闭 ${policy?.disabledCount ?? 0}`,
                tone: status?.coolingCount ? 'warning' : 'neutral'
              },
              {
                label: '全局绑定账号',
                value: `${view.boundAccounts.length} 个`,
                detail: hasLaneCount ? (
                  <Tooltip trigger={['hover', 'focus']} title={laneIssues.length ? (
                    <div className="egress-pool-list">
                      {laneIssues.map(({ label, refs }) => <div key={label}>{label}：{refs?.map(accountLabel).join('、')}</div>)}
                      <div>释放车道后自动重试；也可将同范围账号改为共享轮换。</div>
                    </div>
                  ) : view.boundAccounts.map((entry) => accountLabel(entry.accountRef)).join('、')}>
                    <span tabIndex={0}>
                      车道 {status.laneCount}/{status.laneSlots}
                      {laneIssues.map(({ label, refs }) => ` · ${refs?.length} 个${label}`)}
                    </span>
                  </Tooltip>
                ) : view.boundAccounts.slice(0, 3).map((entry) => accountLabel(entry.accountRef)).join('、') || '还没有账号绑定出口池',
                tone: hasLaneCount && laneIssues.length ? 'warning' : view.boundAccounts.length ? 'info' : 'neutral'
              }
            ]}
          />

          <section className="egress-policy" aria-label="全局拦截策略">
            <div className="egress-policy-head">
              <StopOutlined />
              <strong>全局拦截策略</strong>
              <small>{policy ? policy.summary : '未启用任何拦截'}</small>
              <Tooltip
                trigger={['hover', 'focus']}
                title={COOLDOWN_RULES.map((rule) => <div key={rule.kind}>{rule.label}：{rule.detail}</div>)}
              >
                <span className="egress-rules" tabIndex={0}><ClockCircleOutlined /> 冷却规则</span>
              </Tooltip>
            </div>
            <div className="egress-policy-controls">
              <div className="egress-policy-item">
                <Switch
                  size="small"
                  aria-label="延迟拦截"
                  checked={Boolean(policy?.latency.enabled)}
                  loading={busy === 'policy:latency'}
                  disabled={actionsDisabled || !policy || !status?.ready}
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
                    disabled={actionsDisabled || !status?.ready || !policy?.latency.enabled}
                    onChange={setLatencyDraft}
                    addonAfter="ms"
                    aria-label="延迟阈值"
                  />
                  <Button
                    size="small"
                    loading={busy === 'policy:maxMs'}
                    disabled={actionsDisabled || !status?.ready || !policy?.latency.enabled || latencyDraft == null || latencyDraft === policy.latency.maxMs || latencyDraft < 100 || latencyDraft > 15000}
                    onClick={() => void saveLatency()}
                  >保存阈值</Button>
                  <small>探测延迟超过它的节点不再被选中（默认 3000ms）</small>
                </span>
              </div>
              <label className="egress-policy-item">
                <Switch
                  size="small"
                  checked={Boolean(policy?.unreachable.enabled)}
                  loading={busy === 'policy:unreachable'}
                  disabled={actionsDisabled || !policy || !status?.ready}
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
              <div className="egress-policy-item">
                <span>
                  <strong>手动关闭 {policy?.disabledCount ?? 0} 个</strong>
                  <Button
                    size="small"
                    icon={<UnlockOutlined />}
                    loading={busy === 'policy:clear'}
                    disabled={actionsDisabled || !policy?.disabledCount}
                    onClick={() => void runAction('policy:clear', () => egressPoolAPI.clearDisabled(), '已清除全部手动关闭记录')}
                  >
                    全局放行
                  </Button>
                  <small>按节点 ID 对全部池生效。全局放行只清除手动关闭记录。</small>
                </span>
              </div>
            </div>
          </section>

          <div className="egress-pool-grid">
            <section
              className="egress-nodes aih-refresh-surface"
              aria-label="节点"
              data-refreshing={loading && visibleNodes.length > 0 ? 'true' : undefined}
            >
              <div className="egress-toolbar">
                <Select<string>
                  className="egress-pool-select"
                  aria-label="按池筛选节点"
                  showSearch
                  value={poolId}
                  options={poolOptions}
                  filterOption={(text, option) => [option?.label, option?.title, option?.value]
                    .join(' ').toLowerCase().includes(text.trim().toLowerCase())}
                  onChange={(next) => changeFilters({ poolId: next })}
                  notFoundContent="没有匹配的池"
                />
                <div className="egress-node-filters" title="当前范围内的节点数，不受关键词搜索影响">
                  <Segmented
                    value={filter}
                    onChange={(value) => changeFilters({ filter: value as NodeFilter })}
                    options={[
                      { label: `全部 ${nodeCounts?.all ?? '—'}`, value: 'all' },
                      { label: `可用 ${nodeCounts?.healthy ?? '—'}`, value: 'healthy' },
                      { label: `冷却中 ${nodeCounts?.cooling ?? '—'}`, value: 'cooling' },
                      { label: `已拦截 ${nodeCounts?.blocked ?? '—'}`, value: 'blocked' },
                      { label: `用过 ${nodeCounts?.used ?? '—'}`, value: 'used' }
                    ]}
                  />
                </div>
                <Input
                  className="egress-node-search"
                  allowClear
                  prefix={<SearchOutlined />}
                  placeholder="节点 ID / 名称 / 协议 / 地址:端口"
                  value={query}
                  onChange={(event) => changeFilters({ query: event.target.value })}
                  aria-label="搜索节点 ID、名称、协议或地址端口"
                  suffix={query.trim() && pagination ? <span className="egress-muted">{pagination.total} 条</span> : null}
                />
              </div>
              <Table
                size="small"
                rowKey={(node) => node.nodeId || node.name}
                loading={loading && visibleNodes.length === 0}
                className="egress-node-table"
                columns={columns}
                dataSource={visibleNodes}
                pagination={pagination && pagination.total > pagination.pageSize
                  ? {
                      current: pagination.page,
                      pageSize: pagination.pageSize,
                      total: pagination.total,
                      showSizeChanger: false,
                      onChange: changePage
                    }
                  : false}
                rowClassName={(node) => [
                  isActiveNode(node, activeNode, activeNodeId) ? 'egress-row-active' : '',
                  node.cooling ? 'egress-row-cooling' : '',
                  node.blocked ? 'egress-row-blocked' : ''
                ].filter(Boolean).join(' ')}
                locale={{
                  emptyText: loading ? null : (
                    <HudStateView
                      compact
                      code="EGRESS // EMPTY"
                      title={error ? '节点读取失败，请刷新' : missingPool ? '所选池已失效，请重新选择' : '没有匹配的节点'}
                    />
                  )
                }}
                tableLayout="fixed"
                scroll={{ x: 850 }}
              />
            </section>

            <aside className="egress-events" aria-label="全局最近事件">
              <div className="egress-events-head">
                <ApiOutlined />
                <strong>全局最近事件</strong>
                <small>{view.events.length} 条</small>
              </div>
              {view.events.length === 0 ? (
                <HudStateView compact code="EGRESS // IDLE" title="还没有切换或冷却" />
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

      <EgressNodeInspectDrawer
        node={liveInspectedNode}
        open={Boolean(liveInspectedNode)}
        onClose={closeInspectNode}
        activeNode={activeNode}
        activeNodeId={activeNodeId}
        serverNow={serverNow}
        poolReady={Boolean(status?.ready)}
        accountLabels={accountLabels}
        busyKey={busy}
        onProbe={(target) => void runAction(`probe:${target.nodeId}`, () => egressPoolAPI.probe(target.nodeId), '探测完成')}
        onSelectGlobal={(target) => void runAction(`select:${target.nodeId}`, () => egressPoolAPI.select(target.nodeId), `全局出口已切到 ${target.label}`)}
      />
    </section>
  );
}

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Drawer, Empty, Segmented, Spin, Switch, Table, Tag, Tooltip } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import {
  AimOutlined,
  ArrowRightOutlined,
  DesktopOutlined,
  RadarChartOutlined,
  ReloadOutlined,
  ThunderboltOutlined
} from '@ant-design/icons';
import dayjs from 'dayjs';
import Button from '@/components/ui/AppButton';
import { appDeskAPI, extractProxyPort, type AppDeskInstance } from '@/features/app-desk/app-desk-api';
import { networkTrafficAPI } from '@/features/network-traffic/network-traffic-api';
import {
  CATEGORY_COLORS,
  CATEGORY_LABELS,
  formatBytes,
  formatDurationMs,
  formatSpeed,
  isFailedTrace,
  shortAccountRef
} from '@/features/network-traffic/network-traffic-presentation';
import type { NetworkLiveSnapshot, NetworkTraceRecord, PoolConnection } from '@/features/network-traffic/types';
import { formatAgo, nodeHealth, successRate } from './egress-pool-presentation';
import type { EgressPoolNode } from './types';

interface EgressNodeInspectDrawerProps {
  node: EgressPoolNode | null;
  open: boolean;
  onClose: () => void;
  activeNode: string;
  activeNodeId?: string;
  serverNow: number;
  poolReady: boolean;
  accountLabels: Record<string, string>;
  onProbe?: (node: EgressPoolNode) => void;
  onSelectGlobal?: (node: EgressPoolNode) => void;
  busyKey?: string;
}

type NodeInspectTab = 'live' | 'traces';
type LiveScope = 'node' | 'all';

function isAIHProviderTrace(rec: NetworkTraceRecord): boolean {
  if (rec.provider || rec.accountRef) return true;
  return ['relay', 'native_cli', 'internal_oauth', 'internal_usage', 'internal_models'].includes(
    (rec.category || '').toLowerCase()
  );
}

function matchesNodeConn(conn: PoolConnection, node: EgressPoolNode): boolean {
  const nid = (node.nodeId || '').trim().toLowerCase();
  const nname = (node.name || '').trim().toLowerCase();
  const nlabel = (node.label || '').trim().toLowerCase();
  if (nid && (conn.nodeId || '').trim().toLowerCase() === nid) return true;
  if (nname && (conn.nodeTag || '').trim().toLowerCase() === nname) return true;
  if (nlabel && (conn.nodeLabel || '').trim().toLowerCase() === nlabel) return true;
  if (nname && (conn.nodeLabel || '').trim().toLowerCase() === nname) return true;
  return false;
}

function matchesNodeTrace(rec: NetworkTraceRecord, node: EgressPoolNode): boolean {
  const nid = (node.nodeId || '').trim().toLowerCase();
  const nname = (node.name || '').trim().toLowerCase();
  const nlabel = (node.label || '').trim().toLowerCase();
  if (nid && (rec.egressNodeId || '').trim().toLowerCase() === nid) return true;
  const rname = (rec.egressNodeName || '').trim().toLowerCase();
  if (!rname) return false;
  if (nlabel && (rname === nlabel || rname.includes(nlabel))) return true;
  if (nname && (rname === nname || rname.includes(nname))) return true;
  return false;
}

export default function EgressNodeInspectDrawer({
  node,
  open,
  onClose,
  activeNode,
  activeNodeId,
  serverNow,
  poolReady,
  accountLabels,
  onProbe,
  onSelectGlobal,
  busyKey
}: EgressNodeInspectDrawerProps) {
  const navigate = useNavigate();
  const [tab, setTab] = useState<NodeInspectTab>('live');
  const [liveScope, setLiveScope] = useState<LiveScope>('node');
  const [onlyAIH, setOnlyAIH] = useState(true);
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [loading, setLoading] = useState(false);
  const [liveSnap, setLiveSnap] = useState<NetworkLiveSnapshot | null>(null);
  const [traces, setTraces] = useState<NetworkTraceRecord[]>([]);
  const [runningApps, setRunningApps] = useState<AppDeskInstance[]>([]);
  const mountedRef = useRef(true);
  const seqRef = useRef(0);

  const nodeKey = node ? (node.nodeId || node.name) : '';
  const nodeRef = useRef<EgressPoolNode | null>(node);
  nodeRef.current = node;

  const fetchData = useCallback(async (quiet = false) => {
    const currentNode = nodeRef.current;
    if (!open || !currentNode) return;
    const seq = ++seqRef.current;
    if (!quiet) setLoading(true);
    try {
      const searchHint = currentNode.nodeId || currentNode.label || currentNode.name;
      const [live, traceRes, desk] = await Promise.all([
        networkTrafficAPI.live().catch(() => null),
        networkTrafficAPI.list({ search: searchHint, limit: 120 }).catch(() => null),
        appDeskAPI.getDesk().catch(() => null)
      ]);
      if (!mountedRef.current || seq !== seqRef.current) return;
      if (live) setLiveSnap(live);
      if (desk) setRunningApps((desk.instances || []).filter((i) => i.live));

      let list = traceRes?.items || [];
      if (list.length === 0 && currentNode.label && searchHint !== currentNode.label) {
        const byLabel = await networkTrafficAPI.list({ search: currentNode.label, limit: 120 }).catch(() => null);
        if (!mountedRef.current || seq !== seqRef.current) return;
        list = byLabel?.items || [];
      }
      if (list.length === 0) {
        // 回退拉最近 120 条并做精确节点匹配（兼容旧服务端 search 字段不含 nodeId 的场景）。
        const recent = await networkTrafficAPI.list({ limit: 120 }).catch(() => null);
        if (!mountedRef.current || seq !== seqRef.current) return;
        list = (recent?.items || []).filter((rec) => matchesNodeTrace(rec, currentNode));
      } else {
        list = list.filter((rec) => matchesNodeTrace(rec, currentNode));
      }
      setTraces(list);
    } finally {
      if (mountedRef.current && seq === seqRef.current) setLoading(false);
    }
  }, [open, nodeKey]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (!open || !nodeKey) return;
    setTab('live');
    setLiveScope('node');
    void fetchData(false);
  }, [open, nodeKey, fetchData]);

  useEffect(() => {
    if (!open || !nodeKey || !autoRefresh) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') void fetchData(true);
    }, 2500);
    return () => window.clearInterval(timer);
  }, [open, nodeKey, autoRefresh, fetchData]);

  const appByPort = useMemo(() => {
    const map = new Map<number, AppDeskInstance>();
    for (const app of runningApps) {
      const p = Number(extractProxyPort(app.proxyUrl));
      if (p > 0) map.set(p, app);
    }
    return map;
  }, [runningApps]);

  const allConnections = liveSnap?.poolConnections || [];
  const nodeConnections = useMemo(
    () => (node ? allConnections.filter((c) => matchesNodeConn(c, node)) : []),
    [allConnections, node]
  );
  const shownConnections = liveScope === 'node' ? nodeConnections : allConnections;

  const shownTraces = useMemo(
    () => (onlyAIH ? traces.filter(isAIHProviderTrace) : traces),
    [traces, onlyAIH]
  );

  const liveRates = useMemo(() => {
    let up = 0;
    let down = 0;
    for (const c of nodeConnections) {
      up += c.uploadBps || 0;
      down += c.downloadBps || 0;
    }
    return { up, down };
  }, [nodeConnections]);

  const exitIp = nodeConnections[0]?.exitIp || traces.find((t) => t.egressExitIp)?.egressExitIp || '';
  const exitRegion = nodeConnections[0]?.region || traces.find((t) => t.egressRegion)?.egressRegion || '';

  const accountLabel = (ref: string) => {
    if (!ref) return '';
    return accountLabels[ref] || shortAccountRef(ref);
  };

  const jumpToApp = (inst: AppDeskInstance) => {
    onClose();
    navigate(`/toolkit?panel=app-desk&inspect=${encodeURIComponent(inst.id)}`);
  };

  const jumpToTraffic = (requestId?: string) => {
    const qs = new URLSearchParams({ panel: 'network-traffic' });
    if (requestId) {
      qs.set('tab', 'history');
      qs.set('requestId', requestId);
    } else {
      qs.set('tab', tab === 'live' ? 'live' : 'history');
      if (node) qs.set('search', node.label || node.name);
      if (tab === 'traces' && onlyAIH) qs.set('category', 'aih_provider');
    }
    onClose();
    navigate(`/toolkit?${qs.toString()}`);
  };

  const liveColumns: ColumnsType<PoolConnection> = [
    {
      title: '发起方 / 车道',
      key: 'origin',
      width: 205,
      render: (_v, c) => {
        const app = c.lanePort ? appByPort.get(c.lanePort) : undefined;
        const acct = c.accountRef ? accountLabel(c.accountRef) : '';
        return (
          <div className="egress-inspect-stack">
            {app ? (
              <Tooltip title="点击在应用看台查看该进程链路详情">
                <button
                  type="button"
                  className="egress-inspect-link-btn"
                  onClick={() => jumpToApp(app)}
                >
                  <DesktopOutlined />
                  <span>{app.name}</span>
                </button>
              </Tooltip>
            ) : acct ? (
              <span className="egress-inspect-origin">{acct}</span>
            ) : (
              <span className="egress-muted">{c.provider || '出口池车道'}</span>
            )}
            <span className="egress-inspect-sub">
              {c.lane || 'GLOBAL'}{c.lanePort ? ` :${c.lanePort}` : ''}
              {app && acct ? ` · ${acct}` : ''}
            </span>
          </div>
        );
      }
    },
    {
      title: '目标地址 (SNI)',
      key: 'target',
      ellipsis: true,
      render: (_v, c) => (
        <div className="egress-inspect-stack">
          <span className="egress-inspect-mono" title={c.targetHost || c.destination}>
            {c.targetHost || c.destination || '—'}
          </span>
          <span className="egress-inspect-sub">
            {c.network.toUpperCase()}
            {liveScope === 'all' && (c.nodeLabel || c.nodeTag) ? ` · ${c.nodeLabel || c.nodeTag}` : ''}
          </span>
        </div>
      )
    },
    {
      title: '实时速率 / 累计',
      key: 'speed',
      width: 158,
      align: 'right',
      render: (_v, c) => (
        <div className="egress-inspect-stack" style={{ alignItems: 'flex-end' }}>
          <span className="egress-inspect-mono">↑ {formatSpeed(c.uploadBps)} · ↓ {formatSpeed(c.downloadBps)}</span>
          <span className="egress-inspect-sub egress-inspect-mono">
            {formatBytes(c.upload)} / {formatBytes(c.download)}
          </span>
        </div>
      )
    }
  ];

  const traceColumns: ColumnsType<NetworkTraceRecord> = [
    {
      title: '时间',
      dataIndex: 'timestampMs',
      width: 74,
      render: (ms: number) => <span className="egress-inspect-mono">{dayjs(ms).format('HH:mm:ss')}</span>
    },
    {
      title: 'AIH Provider / 账号',
      key: 'origin',
      width: 175,
      ellipsis: true,
      render: (_v, rec) => (
        <div className="egress-inspect-stack">
          <Tag color={CATEGORY_COLORS[rec.category] || 'default'} style={{ width: 'fit-content', margin: 0 }}>
            {CATEGORY_LABELS[rec.category] || rec.category}
          </Tag>
          <span className="egress-inspect-sub">
            {rec.accountRef ? accountLabel(rec.accountRef) : (rec.provider || '系统内部')}
          </span>
        </div>
      )
    },
    {
      title: '目标 / 模型',
      key: 'target',
      ellipsis: true,
      render: (_v, rec) => (
        <div className="egress-inspect-stack">
          <span className="egress-inspect-mono" title={`${rec.targetHost}${rec.endpoint}`}>
            {rec.targetHost || '—'}
          </span>
          <span className="egress-inspect-sub" title={rec.model || rec.endpoint}>
            {rec.model || rec.endpoint || '—'}
          </span>
        </div>
      )
    },
    {
      title: '耗时 / 状态',
      key: 'status',
      width: 112,
      align: 'right',
      render: (_v, rec) => {
        const failed = isFailedTrace(rec);
        return (
          <div className="egress-inspect-stack" style={{ alignItems: 'flex-end' }}>
            <Tag color={failed ? 'error' : 'success'} style={{ margin: 0 }}>
              {rec.errorCode || (rec.statusCode > 0 ? String(rec.statusCode) : 'OK')}
            </Tag>
            <span className="egress-inspect-sub egress-inspect-mono">
              {formatDurationMs(rec.durationMs)} · {formatBytes(rec.rxBytes)}
            </span>
          </div>
        );
      }
    },
    {
      title: '',
      key: 'go',
      width: 36,
      align: 'right',
      render: (_v, rec) => (
        <Tooltip title="在流量观测中查看此请求完整详情">
          <Button
            size="small"
            type="text"
            icon={<ArrowRightOutlined />}
            aria-label="跳转流量观测"
            onClick={() => jumpToTraffic(rec.requestId)}
          />
        </Tooltip>
      )
    }
  ];

  const health = node ? nodeHealth(node, activeNode, activeNodeId) : null;
  const rate = node ? successRate(node) : null;

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="min(760px, 100vw)"
      destroyOnClose={false}
      title={
        node ? (
          <div className="egress-inspect-header">
            <div className="egress-inspect-title-wrap">
              <span className="egress-inspect-title">{node.label || node.name}</span>
              {health ? (
                <span className="egress-status-cell" data-tone={health.tone}>
                  <span className="egress-status-dot" aria-hidden="true" />
                  <span>{health.label}</span>
                </span>
              ) : null}
            </div>
            <div className="egress-inspect-header-tools">
              <span className="egress-auto-refresh">
                <Switch size="small" checked={autoRefresh} onChange={setAutoRefresh} aria-label="自动刷新节点观测" />
                <span>实时</span>
              </span>
              <Button size="small" icon={<ReloadOutlined spin={loading} />} onClick={() => void fetchData(false)}>
                刷新
              </Button>
            </div>
          </div>
        ) : '节点观测'
      }
    >
      {!node ? null : (
        <div className="egress-inspect-body">
          {/* 节点全链路概览卡：完整 1px 描边，无左侧粗竖条 */}
          <section className="egress-inspect-hero" aria-label="出口节点链路概览">
            <div className="egress-inspect-meta-line">
              <span className="egress-inspect-mono">{node.protocol} · {node.server}:{node.port}</span>
              {node.nodeId ? <span className="egress-inspect-mono egress-muted">ID {node.nodeId}</span> : null}
              {node.probe ? (
                <span className="egress-inspect-mono">
                  端到端 {node.probe.ok ? `${node.probe.latencyMs}ms` : '超时'}
                  {node.probe.handshakeMs ? ` · 握手 ${node.probe.handshakeMs}ms` : ''}
                  {` (${formatAgo(node.probe.at, serverNow)})`}
                </span>
              ) : null}
            </div>

            <div className="egress-inspect-chain" role="list" aria-label="代理转发链路">
              <div className="egress-inspect-hop" role="listitem">
                <span>入站来源</span>
                <strong>{nodeConnections.length > 0 ? `${nodeConnections.length} 条活跃连接` : `${node.accounts.filter((a) => a.active).length} 条绑定车道`}</strong>
              </div>
              <ArrowRightOutlined className="egress-inspect-arrow" aria-hidden="true" />
              <div className="egress-inspect-hop" role="listitem" data-active="true">
                <span>出口节点</span>
                <strong title={node.label || node.name}>{node.label || node.name}</strong>
              </div>
              <ArrowRightOutlined className="egress-inspect-arrow" aria-hidden="true" />
              <div className="egress-inspect-hop" role="listitem">
                <span>公网出口</span>
                <strong className="egress-inspect-mono">{exitIp || '等待请求采样'}</strong>
                {exitRegion ? <small>{exitRegion}</small> : null}
              </div>
            </div>

            <div className="egress-inspect-stats">
              <div className="egress-inspect-stat">
                <span>当前活跃连接</span>
                <strong className="egress-inspect-mono">{nodeConnections.length}</strong>
              </div>
              <div className="egress-inspect-stat">
                <span>实时吞吐</span>
                <strong className="egress-inspect-mono">↑ {formatSpeed(liveRates.up)} · ↓ {formatSpeed(liveRates.down)}</strong>
              </div>
              <div className="egress-inspect-stat">
                <span>历史请求 / 成功率</span>
                <strong className="egress-inspect-mono">{node.uses} 次 · {rate === null ? '—' : `${rate}%`}</strong>
              </div>
              <div className="egress-inspect-stat">
                <span>AIH 追踪命中</span>
                <strong className="egress-inspect-mono">{traces.length} 条</strong>
              </div>
            </div>

            <div className="egress-inspect-actions">
              {onProbe ? (
                <Button
                  size="small"
                  icon={<ThunderboltOutlined />}
                  disabled={!poolReady || !node.nodeId || (node.blocked && node.blockedReason === 'node_blocked_manual')}
                  loading={busyKey === `probe:${node.nodeId}`}
                  onClick={() => onProbe(node)}
                >
                  立即探测
                </Button>
              ) : null}
              {onSelectGlobal ? (
                <Button
                  size="small"
                  icon={<AimOutlined />}
                  disabled={!poolReady || !node.nodeId || node.blocked || node.cooling || (node.nodeId === activeNodeId || node.name === activeNode)}
                  loading={busyKey === `select:${node.nodeId}`}
                  onClick={() => onSelectGlobal(node)}
                >
                  切为全局出口
                </Button>
              ) : null}
              <Button size="small" icon={<RadarChartOutlined />} onClick={() => jumpToTraffic()}>
                前往流量观测 (完整账本)
              </Button>
            </div>
          </section>

          <div className="egress-inspect-toolbar">
            <Segmented
              value={tab}
              onChange={(v) => setTab(v as NodeInspectTab)}
              options={[
                { value: 'live', label: `实时连接 (${nodeConnections.length})` },
                { value: 'traces', label: `AIH 请求追踪 (${shownTraces.length})` }
              ]}
            />
            {tab === 'live' ? (
              <Segmented
                size="small"
                value={liveScope}
                onChange={(v) => setLiveScope(v as LiveScope)}
                options={[
                  { value: 'node', label: `当前节点 (${nodeConnections.length})` },
                  { value: 'all', label: `全池实况 (${allConnections.length})` }
                ]}
              />
            ) : (
              <span className="egress-auto-refresh">
                <Switch size="small" checked={onlyAIH} onChange={setOnlyAIH} aria-label="仅看 AIH Provider 请求" />
                <span>仅 AIH Provider</span>
              </span>
            )}
          </div>

          {loading && !liveSnap && traces.length === 0 ? (
            <div className="egress-inspect-loading">
              <Spin />
              <span>正在拉取节点实况与 AIH 追踪账本…</span>
            </div>
          ) : tab === 'live' ? (
            <Table<PoolConnection>
              size="small"
              rowKey="id"
              columns={liveColumns}
              dataSource={shownConnections}
              pagination={false}
              tableLayout="fixed"
              locale={{
                emptyText: (
                  <Empty
                    image={Empty.PRESENTED_IMAGE_SIMPLE}
                    description={
                      liveScope === 'node'
                        ? '该节点当前无活跃 TCP/UDP 连接（可切到「全池实况」或「AIH 请求追踪」查看历史）'
                        : '当前出口池无活跃连接'
                    }
                  />
                )
              }}
            />
          ) : (
            <Table<NetworkTraceRecord>
              size="small"
              rowKey="id"
              columns={traceColumns}
              dataSource={shownTraces}
              pagination={false}
              tableLayout="fixed"
              locale={{
                emptyText: (
                  <Empty
                    image={Empty.PRESENTED_IMAGE_SIMPLE}
                    description={onlyAIH ? '该节点近期暂无 AIH Provider 追踪记录' : '该节点近期暂无流量追踪记录'}
                  />
                )
              }}
            />
          )}
        </div>
      )}
    </Drawer>
  );
}

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Drawer, Empty, Segmented, Spin, Switch, Table, Tag, Tooltip } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import {
  ArrowRightOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  ExclamationCircleOutlined,
  NodeIndexOutlined,
  RadarChartOutlined,
  ReloadOutlined,
  SwapOutlined
} from '@ant-design/icons';
import dayjs from 'dayjs';
import Button from '@/components/ui/AppButton';
import { networkTrafficAPI } from '@/features/network-traffic/network-traffic-api';
import {
  CATEGORY_COLORS,
  CATEGORY_LABELS,
  describeEgressRoute,
  formatBytes,
  formatDurationMs,
  formatSpeed,
  isFailedTrace
} from '@/features/network-traffic/network-traffic-presentation';
import type { NetworkLiveSnapshot, NetworkTraceRecord, PoolConnection } from '@/features/network-traffic/types';
import {
  appDeskAPI,
  describeAppDeskError,
  extractProxyPort,
  sanitizeProxyUrl,
  type AppDeskInspectProcess,
  type AppDeskInspectSnapshot,
  type AppDeskInspectSocket,
  type AppDeskInstance
} from './app-desk-api';

interface AppDeskInspectDrawerProps {
  instance: AppDeskInstance | null;
  open: boolean;
  onClose: () => void;
  selectorLabel?: (selector?: string) => string | undefined;
}

type InspectTab = 'overview' | 'requests' | 'traces';
type SocketFilter = 'network' | 'all';

const ROUTE_TAG_COLOR: Record<string, string> = {
  aih_proxy: 'success',
  bypass: 'error',
  aih_gateway: 'purple',
  sys_proxy: 'warning',
  external_tun: 'gold',
  direct: 'default',
  local_ipc: 'default',
  listen: 'default'
};

function inferProviderId(inst: AppDeskInstance): string {
  const hay = `${inst.name || ''} ${inst.appId || ''}`.toLowerCase();
  const ordered = [
    'codebuddycn',
    'workbuddycn',
    'codebuddy',
    'workbuddy',
    'opencode',
    'claude',
    'codex',
    'gemini',
    'qodercn',
    'qoder',
    'grok',
    'zcode',
    'cline',
    'agy',
    'kimi',
    'kiro'
  ];
  return ordered.find((p) => hay.includes(p)) || '';
}

function formatRss(bytes: number): string {
  if (!bytes || bytes <= 0) return '—';
  const mb = bytes / (1024 * 1024);
  if (mb >= 1024) return `${(mb / 1024).toFixed(2)} GB`;
  return `${mb.toFixed(1)} MB`;
}

function verdictIcon(tone: string) {
  switch (tone) {
    case 'success':
      return <CheckCircleOutlined />;
    case 'danger':
      return <CloseCircleOutlined />;
    case 'warning':
      return <ExclamationCircleOutlined />;
    default:
      return <SwapOutlined />;
  }
}

export default function AppDeskInspectDrawer({
  instance,
  open,
  onClose,
  selectorLabel
}: AppDeskInspectDrawerProps) {
  const navigate = useNavigate();
  const [tab, setTab] = useState<InspectTab>('overview');
  const [socketFilter, setSocketFilter] = useState<SocketFilter>('network');
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [inspectSnap, setInspectSnap] = useState<AppDeskInspectSnapshot | null>(null);
  const [inspectUnsupported, setInspectUnsupported] = useState(false);
  const [liveSnap, setLiveSnap] = useState<NetworkLiveSnapshot | null>(null);
  const [traces, setTraces] = useState<NetworkTraceRecord[]>([]);
  const mountedRef = useRef(true);
  const requestSeqRef = useRef(0);

  const instanceId = instance?.id || '';
  const activeInstance = inspectSnap?.instance || instance;
  const instPort = extractProxyPort(activeInstance?.proxyUrl);

  const instanceRef = useRef<AppDeskInstance | null>(instance);
  instanceRef.current = instance;
  const instPortRef = useRef(instPort);
  instPortRef.current = instPort;

  const fetchAll = useCallback(async (quiet = false) => {
    if (!instanceId || !open) return;
    const currentInstance = instanceRef.current;
    const currentPort = instPortRef.current;
    const seq = ++requestSeqRef.current;
    if (!quiet) setLoading(true);
    try {
      const livePromise = networkTrafficAPI.live().catch(() => null);
      const live = await livePromise;
      if (!mountedRef.current || seq !== requestSeqRef.current) return;
      if (live) setLiveSnap(live);

      const sysProxyPort = live?.host?.systemProxyEnabled
        ? extractProxyPort(live.host.systemProxyUrl)
        : '';

      const inspectPromise = appDeskAPI.inspect(instanceId, sysProxyPort).catch((err: unknown) => {
        if (!quiet) setError(describeAppDeskError(err, '进程核验读取失败'));
        return undefined;
      });

      const providerGuess = currentInstance ? inferProviderId(currentInstance) : '';
      const traceQuery = currentInstance?.accountRef
        ? { accountRef: currentInstance.accountRef, limit: 60 }
        : providerGuess
          ? { provider: providerGuess, limit: 60 }
          : currentPort
            ? { search: `:${currentPort}`, limit: 60 }
            : { limit: 40 };

      const [inspectRes, traceRes] = await Promise.all([
        inspectPromise,
        networkTrafficAPI.list(traceQuery).catch(() => null)
      ]);
      if (!mountedRef.current || seq !== requestSeqRef.current) return;

      if (inspectRes === null) {
        setInspectUnsupported(true);
        setInspectSnap(null);
      } else if (inspectRes) {
        setInspectUnsupported(false);
        setInspectSnap(inspectRes);
        setError('');
      }

      if (traceRes) {
        const rows = traceRes.items || [];
        // 若实例无 accountRef 也无 provider，只保留与该实例代理端口匹配的追踪记录，避免混入无关流量。
        if (!currentInstance?.accountRef && !providerGuess && currentPort) {
          setTraces(rows.filter((r) => extractProxyPort(r.egressProxy) === currentPort));
        } else {
          setTraces(rows);
        }
      }
    } finally {
      if (mountedRef.current && seq === requestSeqRef.current) {
        setLoading(false);
      }
    }
  }, [instanceId, open]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (!open || !instanceId) return;
    setTab('overview');
    setError('');
    setInspectSnap(null);
    setInspectUnsupported(false);
    void fetchAll(false);
  }, [open, instanceId, fetchAll]);

  useEffect(() => {
    if (!open || !instanceId || !autoRefresh) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        void fetchAll(true);
      }
    }, 2500);
    return () => window.clearInterval(timer);
  }, [open, instanceId, autoRefresh, fetchAll]);

  // 匹配属于此实例代理端口或账号的实时连接（mihomo / sing-box）。
  const matchedFlows = useMemo<PoolConnection[]>(() => {
    const all = liveSnap?.poolConnections || [];
    if (!activeInstance) return [];
    const targetPortNum = instPort ? Number(instPort) : 0;
    const laneTag = inspectSnap?.proxyLane?.lane?.toUpperCase() || '';
    const ref = (activeInstance.accountRef || '').trim();
    return all.filter((conn) => {
      if (targetPortNum > 0 && conn.lanePort === targetPortNum) return true;
      if (laneTag && conn.lane.toUpperCase() === laneTag) return true;
      if (ref && conn.accountRef === ref) return true;
      return false;
    });
  }, [liveSnap, activeInstance, instPort, inspectSnap]);

  const resolvedNodeId = inspectSnap?.proxyLane?.nodeId
    || matchedFlows[0]?.nodeId
    || traces.find((t) => t.egressNodeId)?.egressNodeId
    || '';

  const resolvedNodeLabel = matchedFlows[0]?.nodeLabel
    || inspectSnap?.proxyLane?.nodeLabel
    || traces.find((t) => t.egressNodeName)?.egressNodeName
    || (activeInstance?.proxySelector && selectorLabel ? selectorLabel(activeInstance.proxySelector) : activeInstance?.proxySelector)
    || activeInstance?.egressLabel
    || '';

  const resolvedExitIp = matchedFlows[0]?.exitIp
    || activeInstance?.egressIp
    || traces.find((t) => t.egressExitIp)?.egressExitIp
    || '';

  const resolvedRegion = matchedFlows[0]?.region
    || activeInstance?.proxyRegion
    || traces.find((t) => t.egressRegion)?.egressRegion
    || '';

  const visibleSockets = useMemo(() => {
    const all = inspectSnap?.sockets || [];
    if (socketFilter === 'all') return all;
    return all.filter((s) => s.routeKind !== 'local_ipc' && s.routeKind !== 'listen');
  }, [inspectSnap, socketFilter]);

  const verdict = useMemo(() => {
    if (inspectSnap?.verdict) {
      // 若实时流已有转发且套接字空闲，补充实时流核验结论。
      if (inspectSnap.verdict.code === 'proxy_idle' && matchedFlows.length > 0 && inspectSnap.counts.bypass === 0) {
        return {
          code: 'verified_flow',
          tone: 'success',
          title: `车道 :${instPort} 活跃转发中（${matchedFlows.length} 条实时流 · 0 旁路）`,
          detail: '代理内核实况流正在通过该实例绑定的车道转发请求，且内核套接字未发现旁路。'
        };
      }
      return inspectSnap.verdict;
    }
    if (!activeInstance) {
      return { code: 'idle', tone: 'neutral', title: '等待采集', detail: '' };
    }
    if (activeInstance.proxied) {
      if (matchedFlows.length > 0) {
        return {
          code: 'verified_flow',
          tone: 'success',
          title: `代理车道 :${instPort || '6152'} 活跃转发中（${matchedFlows.length} 条实时流）`,
          detail: inspectUnsupported
            ? '当前服务端尚未启用内核套接字核验接口，已通过代理内核实时流确认转发链路。'
            : '正在加载进程套接字核验数据…'
        };
      }
      return {
        code: 'proxy_ready',
        tone: activeInstance.proxyHealth === 'down' ? 'danger' : 'info',
        title: activeInstance.proxyHealth === 'down'
          ? `本地代理 :${instPort || '6152'} 不可达`
          : `已绑定 AIH 代理 :${instPort || '6152'}`,
        detail: inspectUnsupported
          ? '升级服务端后可展示进程树与 lsof 0-旁路核验明细。'
          : '正在采集进程树与实时套接字…'
      };
    }
    return {
      code: 'direct',
      tone: 'neutral',
      title: activeInstance.launchMode === 'relay' ? 'AIH Relay 中转模式' : '本机直连模式',
      detail: '未单独绑定 AIH 代理端口。'
    };
  }, [inspectSnap, matchedFlows.length, instPort, activeInstance, inspectUnsupported]);

  const jumpToEgressNode = () => {
    const target = resolvedNodeId || resolvedNodeLabel;
    onClose();
    if (target) {
      navigate(`/toolkit?panel=egress-pool&node=${encodeURIComponent(target)}`);
    } else {
      navigate('/toolkit?panel=egress-pool');
    }
  };

  const jumpToTraffic = (requestId?: string) => {
    const qs = new URLSearchParams({ panel: 'network-traffic' });
    if (requestId) {
      qs.set('tab', 'history');
      qs.set('requestId', requestId);
    } else if (activeInstance?.accountRef) {
      qs.set('tab', matchedFlows.length > 0 ? 'live' : 'history');
      qs.set('accountRef', activeInstance.accountRef);
    } else if (instPort) {
      qs.set('tab', matchedFlows.length > 0 ? 'live' : 'history');
      qs.set('search', `:${instPort}`);
    } else if (resolvedNodeLabel) {
      qs.set('tab', 'history');
      qs.set('search', resolvedNodeLabel);
    }
    onClose();
    navigate(`/toolkit?${qs.toString()}`);
  };

  const procColumns: ColumnsType<AppDeskInspectProcess> = [
    {
      title: 'PID',
      dataIndex: 'pid',
      width: 82,
      render: (v: number) => <span className="app-desk-mono">{v}</span>
    },
    {
      title: 'PPID',
      dataIndex: 'ppid',
      width: 82,
      render: (v: number) => <span className="app-desk-mono app-desk-muted">{v}</span>
    },
    {
      title: '进程名',
      dataIndex: 'command',
      ellipsis: true,
      render: (v: string) => <span className="app-desk-mono">{v}</span>
    },
    {
      title: 'CPU',
      dataIndex: 'cpuPct',
      width: 72,
      align: 'right',
      render: (v: number) => <span className="app-desk-mono">{v.toFixed(1)}%</span>
    },
    {
      title: '内存',
      dataIndex: 'rssBytes',
      width: 86,
      align: 'right',
      render: (v: number) => <span className="app-desk-mono">{formatRss(v)}</span>
    }
  ];

  const flowColumns: ColumnsType<PoolConnection> = [
    {
      title: '目标域名 (SNI)',
      key: 'host',
      ellipsis: true,
      render: (_v, c) => (
        <div className="app-desk-inspect-stack">
          <span className="app-desk-mono">{c.targetHost || c.destination || '—'}</span>
          <span className="app-desk-inspect-sub">
            {c.network.toUpperCase()} · {c.lane || 'GLOBAL'}{c.lanePort ? ` :${c.lanePort}` : ''}
          </span>
        </div>
      )
    },
    {
      title: '出口节点',
      key: 'node',
      ellipsis: true,
      render: (_v, c) => (
        <div className="app-desk-inspect-stack">
          <span>{c.nodeLabel || c.nodeTag || '—'}</span>
          <span className="app-desk-inspect-sub app-desk-mono">
            {[c.exitIp, c.region].filter(Boolean).join(' · ') || '—'}
          </span>
        </div>
      )
    },
    {
      title: '实时速率 / 流量',
      key: 'traffic',
      width: 158,
      align: 'right',
      render: (_v, c) => (
        <div className="app-desk-inspect-stack" style={{ alignItems: 'flex-end' }}>
          <span className="app-desk-mono">↑ {formatSpeed(c.uploadBps)} · ↓ {formatSpeed(c.downloadBps)}</span>
          <span className="app-desk-inspect-sub app-desk-mono">
            {formatBytes(c.upload)} / {formatBytes(c.download)}
          </span>
        </div>
      )
    }
  ];

  const socketColumns: ColumnsType<AppDeskInspectSocket> = [
    {
      title: '进程 / PID',
      key: 'proc',
      width: 130,
      ellipsis: true,
      render: (_v, s) => (
        <div className="app-desk-inspect-stack">
          <span className="app-desk-mono">{s.command}</span>
          <span className="app-desk-inspect-sub app-desk-mono">PID {s.pid} · {s.proto}</span>
        </div>
      )
    },
    {
      title: '远端 / 本地端点',
      key: 'endpoint',
      ellipsis: true,
      render: (_v, s) => (
        <div className="app-desk-inspect-stack">
          <span className="app-desk-mono" title={s.remote || s.local}>{s.remote || s.local}</span>
          <span className="app-desk-inspect-sub app-desk-mono">{s.state || '—'} · {s.routeNote}</span>
        </div>
      )
    },
    {
      title: '核验归类',
      key: 'route',
      width: 102,
      align: 'right',
      render: (_v, s) => (
        <Tag color={ROUTE_TAG_COLOR[s.routeKind] || 'default'} style={{ margin: 0 }}>
          {s.routeLabel}
        </Tag>
      )
    }
  ];

  const traceColumns: ColumnsType<NetworkTraceRecord> = [
    {
      title: '时间',
      dataIndex: 'timestampMs',
      width: 74,
      render: (ms: number) => <span className="app-desk-mono">{dayjs(ms).format('HH:mm:ss')}</span>
    },
    {
      title: '来源 / 目标',
      key: 'target',
      ellipsis: true,
      render: (_v, rec) => (
        <div className="app-desk-inspect-stack">
          <div className="app-desk-inspect-inline">
            <Tag color={CATEGORY_COLORS[rec.category] || 'default'} style={{ margin: 0 }}>
              {CATEGORY_LABELS[rec.category] || rec.category}
            </Tag>
            <span className="app-desk-mono">{rec.targetHost || '—'}</span>
          </div>
          <span className="app-desk-inspect-sub" title={rec.model || rec.endpoint}>
            {rec.model || rec.endpoint || '—'} · {describeEgressRoute(rec)}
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
          <div className="app-desk-inspect-stack" style={{ alignItems: 'flex-end' }}>
            <Tag color={failed ? 'error' : 'success'} style={{ margin: 0 }}>
              {rec.errorCode || (rec.statusCode > 0 ? String(rec.statusCode) : 'OK')}
            </Tag>
            <span className="app-desk-inspect-sub app-desk-mono">
              {formatDurationMs(rec.durationMs)} · {formatBytes(rec.rxBytes)}
            </span>
          </div>
        );
      }
    },
    {
      title: '',
      key: 'go',
      width: 38,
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

  const firstHopLabel = activeInstance
    ? `${activeInstance.name}${inspectSnap?.processes.length ? ` (${inspectSnap.processes.length} 进程)` : ''}`
    : '—';
  const secondHopLabel = activeInstance?.proxied
    ? `${inspectSnap?.proxyLane?.lane ? `${inspectSnap.proxyLane.lane} ` : ''}:${instPort || '6152'}`
    : activeInstance?.launchMode === 'relay'
      ? 'AIH 本地网关'
      : liveSnap?.host?.externalTunState === 'active'
        ? `${liveSnap.host.externalTunOwner || '外部'} TUN`
        : '本机直连';
  const thirdHopLabel = resolvedNodeLabel
    || (activeInstance?.proxied ? '出口代理节点' : activeInstance?.launchMode === 'relay' ? '上游 Provider' : '外网直达');

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="min(740px, 100vw)"
      destroyOnClose={false}
      title={
        <div className="app-desk-inspect-header">
          <div className="app-desk-inspect-title-wrap">
            <span className="app-desk-inspect-title">{activeInstance?.name || '应用链路详情'}</span>
            {activeInstance?.kind ? <span className="app-desk-kind-badge">{activeInstance.kind}</span> : null}
            {activeInstance ? (
              <span className="app-desk-status-chip" data-tone={activeInstance.live ? 'running' : 'exited'}>
                <span className="app-desk-status-dot" aria-hidden="true" />
                <span>{activeInstance.live ? '运行中' : '已退出'}</span>
              </span>
            ) : null}
          </div>
          <div className="app-desk-inspect-header-tools">
            <span className="app-desk-inspect-auto">
              <Switch size="small" checked={autoRefresh} onChange={setAutoRefresh} aria-label="自动刷新核验" />
              <span>实时</span>
            </span>
            <Button size="small" icon={<ReloadOutlined spin={loading} />} onClick={() => void fetchAll(false)}>
              刷新
            </Button>
          </div>
        </div>
      }
    >
      {!activeInstance ? null : (
        <div className="app-desk-inspect-body">
          {/* 端到端链路核验主卡：完整 1px 描边，无左侧粗竖条、无整块 Alert */}
          <section className="app-desk-inspect-hero" data-tone={verdict.tone} aria-label="端到端链路核验">
            <div className="app-desk-inspect-verdict-row">
              <span className="app-desk-inspect-verdict-pill" data-tone={verdict.tone}>
                {verdictIcon(verdict.tone)}
                <span>{verdict.title}</span>
              </span>
              {inspectSnap?.sampledAtMs ? (
                <span className="app-desk-inspect-sampled">
                  核验于 {dayjs(inspectSnap.sampledAtMs).format('HH:mm:ss')}
                </span>
              ) : null}
            </div>
            {verdict.detail ? <p className="app-desk-inspect-verdict-detail">{verdict.detail}</p> : null}

            {/* 视觉化端到端链路路径 */}
            <div className="app-desk-route-chain" role="list" aria-label="端到端转发路径">
              <div className="app-desk-route-hop" role="listitem">
                <span className="app-desk-route-hop-k">应用进程</span>
                <strong title={firstHopLabel}>{firstHopLabel}</strong>
              </div>
              <ArrowRightOutlined className="app-desk-route-arrow" aria-hidden="true" />
              <div className="app-desk-route-hop" role="listitem" data-active={activeInstance.proxied ? 'true' : undefined}>
                <span className="app-desk-route-hop-k">本地入口</span>
                <strong className="app-desk-mono" title={secondHopLabel}>{secondHopLabel}</strong>
              </div>
              <ArrowRightOutlined className="app-desk-route-arrow" aria-hidden="true" />
              <div className="app-desk-route-hop" role="listitem">
                <span className="app-desk-route-hop-k">实际出口</span>
                <strong title={thirdHopLabel}>{thirdHopLabel}</strong>
                {(resolvedExitIp || resolvedRegion) ? (
                  <small className="app-desk-mono">{[resolvedExitIp, resolvedRegion].filter(Boolean).join(' · ')}</small>
                ) : null}
              </div>
            </div>

            <div className="app-desk-inspect-stats">
              <div className="app-desk-inspect-stat">
                <span>AIH 代理套接字</span>
                <strong className="app-desk-mono">{inspectSnap ? inspectSnap.counts.aihProxy : '—'}</strong>
              </div>
              <div className="app-desk-inspect-stat" data-alert={inspectSnap && inspectSnap.counts.bypass > 0 ? 'true' : undefined}>
                <span>直连旁路</span>
                <strong className="app-desk-mono">{inspectSnap ? inspectSnap.counts.bypass : '—'}</strong>
              </div>
              <div className="app-desk-inspect-stat">
                <span>代理实时流</span>
                <strong className="app-desk-mono">{matchedFlows.length}</strong>
              </div>
              <div className="app-desk-inspect-stat">
                <span>AIH 追踪记录</span>
                <strong className="app-desk-mono">{traces.length}</strong>
              </div>
            </div>

            {/* 跨面板无缝衔接：应用看台 -> 出口池 / 流量观测 */}
            <div className="app-desk-inspect-handoff">
              {(activeInstance.proxied || resolvedNodeId || resolvedNodeLabel) ? (
                <Button size="small" icon={<NodeIndexOutlined />} onClick={jumpToEgressNode}>
                  查看所属出口节点
                </Button>
              ) : null}
              <Button size="small" icon={<RadarChartOutlined />} onClick={() => jumpToTraffic()}>
                在流量观测中深挖
              </Button>
              {error ? <span className="app-desk-inspect-err">{error}</span> : null}
            </div>
          </section>

          <div className="app-desk-inspect-tabs">
            <Segmented
              value={tab}
              onChange={(v) => setTab(v as InspectTab)}
              options={[
                { value: 'overview', label: `链路总览 (${inspectSnap?.processes.length ?? activeInstance.pids?.length ?? 0})` },
                { value: 'requests', label: `进程实时请求 (${matchedFlows.length + visibleSockets.length})` },
                { value: 'traces', label: `AIH Provider 追踪 (${traces.length})` }
              ]}
            />
          </div>

          {loading && !inspectSnap && !liveSnap ? (
            <div className="app-desk-inspect-loading">
              <Spin />
              <span>正在采集进程链路与实况连接…</span>
            </div>
          ) : tab === 'overview' ? (
            <div className="app-desk-inspect-section-stack">
              <dl className="app-desk-inspect-facts">
                <dt>实例 ID</dt>
                <dd className="app-desk-mono">{activeInstance.id}</dd>
                <dt>启动路径</dt>
                <dd className="app-desk-mono">{activeInstance.path || activeInstance.executable || '—'}</dd>
                <dt>代理地址</dt>
                <dd className="app-desk-mono">
                  {activeInstance.proxied ? (sanitizeProxyUrl(activeInstance.proxyUrl) || `127.0.0.1:${instPort || '6152'}`) : '未绑定'}
                </dd>
                <dt>代理方式</dt>
                <dd>
                  {activeInstance.proxied
                    ? `${activeInstance.proxyMode || 'proxy'}${activeInstance.guardActive ? ` · 严格隔离 (${activeInstance.guardBackend || 'guard'})` : ''}`
                    : activeInstance.launchMode === 'relay' ? 'AIH Relay 中转' : '原生直连'}
                </dd>
                <dt>关联账号</dt>
                <dd className="app-desk-mono">{activeInstance.accountRef || '—'}</dd>
                <dt>宿主机环境</dt>
                <dd>
                  {[
                    liveSnap?.host?.poolRunning ? `出口池 (${liveSnap.host.poolCore || 'core'})` : '出口池未启动',
                    liveSnap?.host?.systemProxyEnabled ? `系统代理 ${liveSnap.host.systemProxyUrl}` : '无系统代理',
                    liveSnap?.host?.externalTunState === 'active' ? `外部 TUN (${liveSnap.host.externalTunOwner || 'active'})` : null
                  ].filter(Boolean).join(' · ')}
                </dd>
              </dl>

              <div className="app-desk-inspect-card">
                <div className="app-desk-inspect-card-head">
                  <strong>进程树明细</strong>
                  <span className="app-desk-inspect-sub app-desk-mono">
                    {inspectSnap?.processes.length || 0} 个进程
                  </span>
                </div>
                <Table<AppDeskInspectProcess>
                  size="small"
                  rowKey="pid"
                  columns={procColumns}
                  dataSource={inspectSnap?.processes || []}
                  pagination={false}
                  locale={{
                    emptyText: (
                      <Empty
                        image={Empty.PRESENTED_IMAGE_SIMPLE}
                        description={
                          !activeInstance.live
                            ? '实例已退出'
                            : inspectUnsupported
                              ? '当前服务端未启用进程树接口'
                              : inspectSnap && !inspectSnap.socketSupported
                                ? '当前平台暂不采集进程树'
                                : '暂无进程记录'
                        }
                      />
                    )
                  }}
                />
              </div>
            </div>
          ) : tab === 'requests' ? (
            <div className="app-desk-inspect-section-stack">
              <div className="app-desk-inspect-card">
                <div className="app-desk-inspect-card-head">
                  <strong>代理车道实时连接 (SNI)</strong>
                  <span className="app-desk-inspect-sub app-desk-mono">{matchedFlows.length} 条活跃</span>
                </div>
                <Table<PoolConnection>
                  size="small"
                  rowKey="id"
                  columns={flowColumns}
                  dataSource={matchedFlows}
                  pagination={false}
                  locale={{
                    emptyText: (
                      <Empty
                        image={Empty.PRESENTED_IMAGE_SIMPLE}
                        description={activeInstance.proxied ? '当前代理车道暂无活跃外网连接' : '该实例未绑定 AIH 代理车道'}
                      />
                    )
                  }}
                />
              </div>

              <div className="app-desk-inspect-card">
                <div className="app-desk-inspect-card-head">
                  <strong>内核套接字核验 (lsof)</strong>
                  <Segmented
                    size="small"
                    value={socketFilter}
                    onChange={(v) => setSocketFilter(v as SocketFilter)}
                    options={[
                      { value: 'network', label: '外网与代理' },
                      { value: 'all', label: `全部 (${inspectSnap?.sockets.length || 0})` }
                    ]}
                  />
                </div>
                <Table<AppDeskInspectSocket>
                  size="small"
                  rowKey={(s, idx) => `${s.pid}-${s.proto}-${s.local}-${s.remote}-${idx}`}
                  columns={socketColumns}
                  dataSource={visibleSockets}
                  pagination={false}
                  locale={{
                    emptyText: (
                      <Empty
                        image={Empty.PRESENTED_IMAGE_SIMPLE}
                        description={
                          inspectUnsupported
                            ? '当前服务端版本未启用 /desk/inspect，请重启最新服务端'
                            : inspectSnap && !inspectSnap.socketSupported
                              ? 'Windows 平台请结合上方代理车道实时连接核验'
                              : '当前筛选下无活跃套接字'
                        }
                      />
                    )
                  }}
                />
              </div>
            </div>
          ) : (
            <div className="app-desk-inspect-card">
              <div className="app-desk-inspect-card-head">
                <strong>关联的 AIH Provider 请求追踪</strong>
                <Button size="small" type="link" onClick={() => jumpToTraffic()}>
                  打开完整账本
                </Button>
              </div>
              <Table<NetworkTraceRecord>
                size="small"
                rowKey="id"
                columns={traceColumns}
                dataSource={traces}
                pagination={false}
                locale={{
                  emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无关联的 AIH Provider 请求记录" />
                }}
              />
            </div>
          )}
        </div>
      )}
    </Drawer>
  );
}

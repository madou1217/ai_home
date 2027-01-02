import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { Drawer, Empty, Input, Segmented, Select, Table, Tag, Tooltip, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import {
  DesktopOutlined,
  ExperimentOutlined,
  NodeIndexOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  SearchOutlined
} from '@ant-design/icons';
import dayjs from 'dayjs';
import Button from '@/components/ui/AppButton';
import { appDeskAPI, extractProxyPort, type AppDeskInstance } from '@/features/app-desk/app-desk-api';
import { accountsAPI } from '@/services/api';
import type { Account } from '@/types';
import EgressModeVerifyModal from './EgressModeVerifyModal';
import { networkTrafficAPI } from './network-traffic-api';
import {
  CATEGORY_COLORS,
  CATEGORY_LABELS,
  EGRESS_MODE_LABELS,
  describeEgressRoute,
  formatBytes,
  formatDurationMs,
  formatSpeed,
  isFailedTrace,
  shortAccountRef
} from './network-traffic-presentation';
import type {
  InFlightRequest,
  NetworkLiveSnapshot,
  NetworkTraceRecord,
  NetworkTrafficSummary,
  PoolConnection
} from './types';
import './NetworkTrafficPanel.css';

const EMPTY_SUMMARY: NetworkTrafficSummary = {
  total: 0,
  succeeded: 0,
  failed: 0,
  avgTtfbMs: 0,
  totalTxBytes: 0,
  totalRxBytes: 0,
  avgTxBps: 0,
  avgRxBps: 0,
  byCategory: [],
  byEgressMode: []
};

function sumByCategory(summary: NetworkTrafficSummary, match: (key: string) => boolean): number {
  return (summary.byCategory || []).reduce((acc, item) => (match(item.key) ? acc + item.count : acc), 0);
}

export default function NetworkTrafficPanel() {
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const [tab, setTab] = useState<'history' | 'live'>(() => (params.get('tab') === 'live' ? 'live' : 'history'));
  const [paused, setPaused] = useState(false);
  const [connected, setConnected] = useState(false);
  const [verifyOpen, setVerifyOpen] = useState(false);
  const [selected, setSelected] = useState<NetworkTraceRecord | null>(null);

  const [category, setCategory] = useState<string>(params.get('category') || 'all');
  const [provider, setProvider] = useState<string | undefined>(params.get('provider') || undefined);
  const [accountRef, setAccountRef] = useState<string | undefined>(params.get('accountRef') || undefined);
  const [egressMode, setEgressMode] = useState<string | undefined>(params.get('egressMode') || undefined);
  const [status, setStatus] = useState<string>('all');
  const [search, setSearch] = useState<string>(params.get('requestId') || params.get('search') || params.get('node') || '');

  const [items, setItems] = useState<NetworkTraceRecord[]>([]);
  const [nextCursor, setNextCursor] = useState('');
  const [summary, setSummary] = useState<NetworkTrafficSummary>(EMPTY_SUMMARY);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [live, setLive] = useState<NetworkLiveSnapshot | null>(null);
  const [runningApps, setRunningApps] = useState<AppDeskInstance[]>([]);
  const [accounts, setAccounts] = useState<Map<string, Account>>(new Map());
  const refreshTimer = useRef<number | null>(null);
  const openedRequestIdRef = useRef<string>('');

  // 响应从应用看台 / 出口池跳转带来的查询参数（如 ?tab=live / ?search=... / ?accountRef=...）。
  useEffect(() => {
    const nextTab = params.get('tab');
    if (nextTab === 'live' || nextTab === 'history') setTab(nextTab);
    const nextCat = params.get('category');
    if (nextCat) setCategory(nextCat);
    const nextProv = params.get('provider');
    if (nextProv !== null) setProvider(nextProv || undefined);
    const nextRef = params.get('accountRef');
    if (nextRef !== null) setAccountRef(nextRef || undefined);
    const nextMode = params.get('egressMode');
    if (nextMode !== null) setEgressMode(nextMode || undefined);
    const nextSearch = params.get('requestId') || params.get('search') || params.get('node');
    if (nextSearch) setSearch(nextSearch);
  }, [params]);

  useEffect(() => {
    accountsAPI.list()
      .then((res) => {
        const list = res.accounts || [];
        setAccounts(new Map(list.map((a) => [a.accountRef, a])));
      })
      .catch(() => {});
  }, []);

  const loadHistory = useCallback(async (cursor?: string) => {
    const append = Boolean(cursor);
    if (append) setLoadingMore(true);
    else setLoading(true);
    try {
      const res = await networkTrafficAPI.list({
        category,
        provider,
        accountRef,
        egressMode,
        status,
        search: search.trim() || undefined,
        cursor,
        limit: 50
      });
      setSummary(res.summary || EMPTY_SUMMARY);
      setNextCursor(res.nextCursor || '');
      setItems((prev) => (append ? [...prev, ...(res.items || [])] : (res.items || [])));
    } catch {
      if (!append) setItems([]);
    } finally {
      if (append) setLoadingMore(false);
      else setLoading(false);
    }
  }, [category, provider, accountRef, egressMode, status, search]);

  const loadLive = useCallback(async () => {
    try {
      const [snap, desk] = await Promise.all([
        networkTrafficAPI.live(),
        appDeskAPI.getDesk().catch(() => null)
      ]);
      setLive(snap);
      if (desk) setRunningApps((desk.instances || []).filter((i) => i.live));
    } catch {
      // keep previous snapshot
    }
  }, []);

  useEffect(() => {
    void loadHistory();
  }, [loadHistory]);

  // 通过 `?requestId=...` 从应用看台或出口池跳转过来时，自动展开对应请求详情抽屉一次。
  useEffect(() => {
    const targetReqId = (params.get('requestId') || '').trim();
    if (!targetReqId || openedRequestIdRef.current === targetReqId || items.length === 0) return;
    const hit = items.find((item) => item.requestId === targetReqId) || (items.length === 1 ? items[0] : null);
    if (hit) {
      openedRequestIdRef.current = targetReqId;
      setSelected(hit);
    }
  }, [params, items]);

  useEffect(() => {
    void loadLive();
    if (paused) return;
    const id = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        void loadLive();
      }
    }, 2000);
    return () => window.clearInterval(id);
  }, [loadLive, paused]);

  useEffect(() => {
    if (paused) {
      setConnected(false);
      return;
    }
    const source = networkTrafficAPI.watch();
    source.onopen = () => setConnected(true);
    source.onerror = () => setConnected(false);
    source.onmessage = () => {
      setConnected(true);
      if (refreshTimer.current !== null) return;
      refreshTimer.current = window.setTimeout(() => {
        refreshTimer.current = null;
        void loadHistory();
      }, 1000);
    };
    return () => {
      if (refreshTimer.current !== null) {
        window.clearTimeout(refreshTimer.current);
        refreshTimer.current = null;
      }
      source.close();
      setConnected(false);
    };
  }, [paused, loadHistory]);

  const accountOptions = useMemo(
    () => [...accounts.values()]
      .filter((a) => !provider || a.provider === provider)
      .map((a) => ({
        value: a.accountRef,
        label: `${a.provider}${a.displayId ? ` #${a.displayId}` : ''} · ${a.email || shortAccountRef(a.accountRef)}`
      })),
    [accounts, provider]
  );

  const accountLabel = useCallback((ref: string) => {
    if (!ref) return '—';
    const acc = accounts.get(ref);
    if (!acc) return shortAccountRef(ref);
    return `${acc.provider}${acc.displayId ? ` #${acc.displayId}` : ''}`;
  }, [accounts]);

  const relayCount = sumByCategory(summary, (k) => k === 'relay');
  const cliCount = sumByCategory(summary, (k) => k === 'native_cli');
  const internalCount = sumByCategory(summary, (k) => k.startsWith('internal_'));
  const appByPort = useMemo(() => {
    const map = new Map<number, AppDeskInstance>();
    for (const inst of runningApps) {
      const p = Number(extractProxyPort(inst.proxyUrl));
      if (p > 0) map.set(p, inst);
    }
    return map;
  }, [runningApps]);

  const liveSearchNeedle = search.trim().toLowerCase();
  const filteredInFlight = useMemo(() => {
    const rows = live?.inFlight || [];
    if (!liveSearchNeedle) return rows;
    return rows.filter((r) => [
      r.requestId, r.provider, r.accountRef, r.targetHost, r.endpoint, r.model,
      r.egressNodeName, r.egressNodeId, r.egressExitIp, r.egressProxy
    ].join(' ').toLowerCase().includes(liveSearchNeedle));
  }, [live, liveSearchNeedle]);

  const filteredPoolConnections = useMemo(() => {
    const rows = live?.poolConnections || [];
    if (!liveSearchNeedle) return rows;
    return rows.filter((c) => {
      const app = c.lanePort ? appByPort.get(c.lanePort) : undefined;
      return [
        c.lane, c.lanePort ? `:${c.lanePort}` : '', c.accountRef, c.provider,
        app?.name || '', c.targetHost, c.destination, c.nodeLabel, c.nodeTag,
        c.nodeId, c.exitIp, c.region
      ].join(' ').toLowerCase().includes(liveSearchNeedle);
    });
  }, [live, liveSearchNeedle, appByPort]);

  const activeCount = (live?.inFlight?.length || 0) + (live?.poolConnections?.length || 0);
  const host = live?.host;

  const historyColumns: ColumnsType<NetworkTraceRecord> = [
    {
      title: '时间',
      dataIndex: 'timestampMs',
      width: 82,
      render: (ms: number) => <span className="net-traffic-mono" style={{ whiteSpace: 'nowrap' }}>{dayjs(ms).format('HH:mm:ss')}</span>
    },
    {
      title: '来源 / 账号',
      key: 'source',
      width: 104,
      render: (_value, rec) => (
        <div className="net-traffic-cell-stack">
          <Tag color={CATEGORY_COLORS[rec.category] || 'default'} style={{ width: 'fit-content', margin: 0 }}>
            {CATEGORY_LABELS[rec.category] || rec.category}
          </Tag>
          <span className="net-traffic-cell-sub">{rec.accountRef ? accountLabel(rec.accountRef) : (rec.provider || '系统')}</span>
        </div>
      )
    },
    {
      title: '目标 / 协议',
      key: 'target',
      width: 150,
      ellipsis: true,
      render: (_value, rec) => (
        <div className="net-traffic-cell-stack">
          <span className="net-traffic-mono net-traffic-ellipsis" title={`${rec.targetHost}${rec.endpoint}`}>
            {rec.targetHost || '—'} · {(rec.transport || rec.method || 'http').toUpperCase()}
          </span>
          <span className="net-traffic-cell-sub" title={rec.model || rec.endpoint}>{rec.model || rec.endpoint || '—'}</span>
        </div>
      )
    },
    {
      title: '实际出口线路',
      key: 'egress',
      width: 174,
      ellipsis: true,
      render: (_value, rec) => (
        <div className="net-traffic-cell-stack">
          <span className="net-traffic-ellipsis" title={describeEgressRoute(rec)}>{describeEgressRoute(rec)}</span>
          {rec.egressRegion ? <span className="net-traffic-cell-sub">{rec.egressRegion}</span> : null}
        </div>
      )
    },
    {
      title: '上行 / 速度',
      key: 'tx',
      width: 86,
      align: 'right',
      render: (_value, rec) => (
        <div className="net-traffic-cell-stack" style={{ alignItems: 'flex-end' }}>
          <span className="net-traffic-mono">{formatBytes(rec.txBytes)}</span>
          <span className="net-traffic-cell-sub net-traffic-mono">{formatSpeed(rec.txBps)}</span>
        </div>
      )
    },
    {
      title: '下行 / 速度',
      key: 'rx',
      width: 86,
      align: 'right',
      render: (_value, rec) => (
        <div className="net-traffic-cell-stack" style={{ alignItems: 'flex-end' }}>
          <span className="net-traffic-mono">{formatBytes(rec.rxBytes)}</span>
          <span className="net-traffic-cell-sub net-traffic-mono">{formatSpeed(rec.rxBps)}</span>
        </div>
      )
    },
    {
      title: '耗时',
      key: 'dur',
      width: 100,
      align: 'right',
      render: (_value, rec) => (
        <div className="net-traffic-cell-stack" style={{ alignItems: 'flex-end' }}>
          <span className="net-traffic-mono">{formatDurationMs(rec.durationMs)}</span>
          <span className="net-traffic-cell-sub net-traffic-mono">
            {rec.ttfbMs > 0 ? `TTFB ${formatDurationMs(rec.ttfbMs)}` : '—'}
          </span>
        </div>
      )
    },
    {
      title: '状态',
      key: 'status',
      width: 62,
      align: 'center',
      render: (_value, rec) => {
        const failed = isFailedTrace(rec);
        const label = rec.errorCode ? rec.errorCode : (rec.statusCode > 0 ? String(rec.statusCode) : 'OK');
        return (
          <Tooltip title={rec.errorDetail || undefined}>
            <Tag color={failed ? 'error' : 'success'} style={{ margin: 0 }}>{label}</Tag>
          </Tooltip>
        );
      }
    }
  ];

  const inFlightColumns: ColumnsType<InFlightRequest> = [
    {
      title: '来源 / 账号',
      key: 'src',
      width: 170,
      render: (_v, r) => (
        <div className="net-traffic-cell-stack">
          <Tag color={CATEGORY_COLORS[r.category] || 'default'} style={{ width: 'fit-content', margin: 0 }}>
            {CATEGORY_LABELS[r.category] || r.category}
          </Tag>
          <span className="net-traffic-cell-sub">{accountLabel(r.accountRef)}</span>
        </div>
      )
    },
    {
      title: '目标 / 模型',
      key: 'tgt',
      render: (_v, r) => (
        <div className="net-traffic-cell-stack">
          <span className="net-traffic-mono">{r.targetHost} · {r.transport.toUpperCase()}</span>
          <span className="net-traffic-cell-sub">{r.model || r.endpoint || '—'}</span>
        </div>
      )
    },
    {
      title: '出口线路',
      key: 'egress',
      render: (_v, r) => <span>{describeEgressRoute(r)}</span>
    },
    {
      title: '上行 / 实时速度',
      key: 'tx',
      width: 150,
      align: 'right',
      render: (_v, r) => <span className="net-traffic-mono">{formatBytes(r.txBytes)} · {formatSpeed(r.txBps)}</span>
    },
    {
      title: '下行 / 实时速度',
      key: 'rx',
      width: 150,
      align: 'right',
      render: (_v, r) => <span className="net-traffic-mono">{formatBytes(r.rxBytes)} · {formatSpeed(r.rxBps)}</span>
    },
    {
      title: '已耗时',
      dataIndex: 'elapsedMs',
      width: 100,
      align: 'right',
      render: (ms: number) => <span className="net-traffic-mono">{formatDurationMs(ms)}</span>
    }
  ];

  const poolConnColumns: ColumnsType<PoolConnection> = [
    {
      title: '发起方 / 车道',
      key: 'acct',
      width: 210,
      render: (_v, c) => {
        const app = c.lanePort ? appByPort.get(c.lanePort) : undefined;
        const acct = c.accountRef ? accountLabel(c.accountRef) : '';
        return (
          <div className="net-traffic-cell-stack">
            {app ? (
              <Tooltip title="前往应用看台查看该进程链路与 0-旁路核验">
                <button
                  type="button"
                  className="net-traffic-link-btn"
                  onClick={() => navigate(`/toolkit?panel=app-desk&inspect=${encodeURIComponent(app.id)}`)}
                >
                  <DesktopOutlined />
                  <span>{app.name}</span>
                </button>
              </Tooltip>
            ) : (
              <span className="net-traffic-mono">{acct || c.provider || c.lane || 'GLOBAL'}</span>
            )}
            <span className="net-traffic-cell-sub net-traffic-mono">
              {c.lane || 'GLOBAL'}{c.lanePort ? ` :${c.lanePort}` : ''}
              {app && acct ? ` · ${acct}` : ''}
            </span>
          </div>
        );
      }
    },
    {
      title: '目标地址',
      key: 'dest',
      render: (_v, c) => (
        <div className="net-traffic-cell-stack">
          <span className="net-traffic-mono">{c.targetHost || c.destination || '—'}</span>
          <span className="net-traffic-cell-sub">{c.network.toUpperCase()}</span>
        </div>
      )
    },
    {
      title: '节点 / 出口 IP',
      key: 'node',
      render: (_v, c) => {
        const nodeKey = c.nodeId || c.nodeLabel || c.nodeTag;
        return (
          <div className="net-traffic-cell-stack">
            {nodeKey ? (
              <Tooltip title="前往出口池观测该节点实时流量与 AIH 追踪">
                <button
                  type="button"
                  className="net-traffic-link-btn"
                  onClick={() => navigate(`/toolkit?panel=egress-pool&node=${encodeURIComponent(nodeKey)}`)}
                >
                  <NodeIndexOutlined />
                  <span>{c.nodeLabel || c.nodeTag || '—'}</span>
                </button>
              </Tooltip>
            ) : (
              <span>—</span>
            )}
            <span className="net-traffic-cell-sub net-traffic-mono">
              {[c.exitIp, c.region].filter(Boolean).join(' · ') || c.chains.join(' → ')}
            </span>
          </div>
        );
      }
    },
    {
      title: '上传 / 速度',
      key: 'up',
      width: 150,
      align: 'right',
      render: (_v, c) => <span className="net-traffic-mono">{formatBytes(c.upload)} · {formatSpeed(c.uploadBps)}</span>
    },
    {
      title: '下载 / 速度',
      key: 'down',
      width: 150,
      align: 'right',
      render: (_v, c) => <span className="net-traffic-mono">{formatBytes(c.download)} · {formatSpeed(c.downloadBps)}</span>
    }
  ];

  const resetFilters = () => {
    setCategory('all');
    setProvider(undefined);
    setAccountRef(undefined);
    setEgressMode(undefined);
    setStatus('all');
    setSearch('');
    const next = new URLSearchParams(params);
    next.delete('category');
    next.delete('provider');
    next.delete('accountRef');
    next.delete('egressMode');
    next.delete('requestId');
    next.delete('search');
    next.delete('node');
    setParams(next, { replace: true });
  };

  return (
    <section className="toolkit-page toolkit-domain-panel net-traffic" aria-labelledby="toolkit-net-traffic">
      <header className="toolkit-panel-header net-traffic-header">
        <div className="net-traffic-title-group">
          <div className="net-traffic-title-row">
            <h2 id="toolkit-net-traffic">流量观测</h2>
            <span className="net-traffic-pill" data-tone={paused ? 'warn' : connected ? 'ok' : undefined}>
              <span className="net-traffic-pill-dot" aria-hidden="true" />
              {paused ? '已暂停' : connected ? '实时连接' : '轮询同步'}
            </span>
          </div>
          <div className="net-traffic-host-pills">
            <span className="net-traffic-pill" data-tone={host?.poolRunning ? 'ok' : 'warn'}>
              出口池：{host?.poolRunning ? `运行中 (${host.poolCore || 'core'})` : '未启动'}
            </span>
            <span className="net-traffic-pill" data-tone={host?.systemProxyEnabled ? 'ok' : undefined}>
              系统代理：{host?.systemProxyEnabled ? (host.systemProxyUrl || '已启用') : '未启用'}
            </span>
            <span className="net-traffic-pill" data-tone={host?.externalTunState === 'active' ? 'ok' : undefined}>
              外部 TUN：{host?.externalTunState === 'active' ? `${host.externalTunOwner || 'active'}` : (host?.externalTunState || '未检测')}
            </span>
          </div>
        </div>
        <div className="net-traffic-actions">
          <Button icon={<ExperimentOutlined />} onClick={() => setVerifyOpen(true)}>
            实测出口模式
          </Button>
          <Button
            icon={paused ? <PlayCircleOutlined /> : <PauseCircleOutlined />}
            onClick={() => setPaused((v) => !v)}
          >
            {paused ? '恢复实时' : '暂停'}
          </Button>
          <Button icon={<ReloadOutlined />} onClick={() => { void loadHistory(); void loadLive(); }}>
            刷新
          </Button>
        </div>
      </header>

      <div className="net-traffic-kpis">
        <div className="net-traffic-kpi">
          <span className="net-traffic-kpi-label">活跃连接 / 进行中</span>
          <span className="net-traffic-kpi-value">{activeCount}</span>
          <span className="net-traffic-kpi-sub">
            ↑ {formatSpeed(host?.uploadBps)} · ↓ {formatSpeed(host?.downloadBps)}
          </span>
        </div>
        <div className="net-traffic-kpi">
          <span className="net-traffic-kpi-label">Relay 中转</span>
          <span className="net-traffic-kpi-value">{relayCount}</span>
          <span className="net-traffic-kpi-sub">均速 ↑ {formatSpeed(summary.avgTxBps)} · ↓ {formatSpeed(summary.avgRxBps)}</span>
        </div>
        <div className="net-traffic-kpi">
          <span className="net-traffic-kpi-label">CLI 原生</span>
          <span className="net-traffic-kpi-value">{cliCount}</span>
          <span className="net-traffic-kpi-sub">启动线路实录</span>
        </div>
        <div className="net-traffic-kpi">
          <span className="net-traffic-kpi-label">内部请求</span>
          <span className="net-traffic-kpi-value">{internalCount}</span>
          <span className="net-traffic-kpi-sub">OAuth / 额度 / 模型 / 探测</span>
        </div>
        <div className="net-traffic-kpi">
          <span className="net-traffic-kpi-label">失败 / 超时</span>
          <span className="net-traffic-kpi-value">{summary.failed}</span>
          <span className="net-traffic-kpi-sub">
            共 {summary.total} 条 · TTFB {formatDurationMs(summary.avgTtfbMs)}
          </span>
        </div>
      </div>

      <div className="net-traffic-toolbar">
        <Segmented
          value={tab}
          onChange={(v) => setTab(v as 'history' | 'live')}
          options={[
            { value: 'history', label: `请求线路明细 (${summary.total})` },
            { value: 'live', label: `实时连接与测速 (${activeCount})` }
          ]}
        />
        <span className="net-traffic-cell-sub net-traffic-mono">
          累计 ↑ {formatBytes(summary.totalTxBytes)} · ↓ {formatBytes(summary.totalRxBytes)}
        </span>
      </div>

      {tab === 'history' ? (
        <>
          <div className="net-traffic-filters">
            <Segmented
              size="small"
              value={category}
              onChange={(v) => setCategory(String(v))}
              options={[
                { value: 'all', label: '全部' },
                { value: 'aih_provider', label: 'AIH Provider' },
                { value: 'relay', label: 'Relay 中转' },
                { value: 'native_cli', label: 'CLI 原生' },
                { value: 'internal', label: '内部请求' }
              ]}
            />
            <Select
              size="small"
              allowClear
              placeholder="Provider"
              value={provider}
              onChange={setProvider}
              style={{ width: 128 }}
              options={['codex', 'claude', 'agy', 'gemini', 'opencode', 'codebuddycn', 'kimi', 'kiro', 'zcode'].map((p) => ({ value: p, label: p }))}
            />
            <Select
              size="small"
              allowClear
              showSearch
              optionFilterProp="label"
              placeholder="全部账号"
              value={accountRef}
              onChange={setAccountRef}
              style={{ width: 200 }}
              options={accountOptions}
            />
            <Select
              size="small"
              allowClear
              placeholder="出口模式"
              value={egressMode}
              onChange={setEgressMode}
              style={{ width: 120 }}
              options={Object.entries(EGRESS_MODE_LABELS)
                .filter(([k]) => k !== 'legacy_unknown')
                .map(([value, label]) => ({ value, label }))}
            />
            <Select
              size="small"
              value={status}
              onChange={setStatus}
              style={{ width: 96 }}
              options={[
                { value: 'all', label: '全部状态' },
                { value: 'ok', label: '成功' },
                { value: 'failed', label: '失败' }
              ]}
            />
            <Input
              size="small"
              allowClear
              prefix={<SearchOutlined />}
              placeholder="搜索请求 ID / 域名 / 模型 / 节点"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              style={{ width: 220 }}
            />
            {(category !== 'all' || provider || accountRef || egressMode || status !== 'all' || search) ? (
              <Button size="small" type="link" onClick={resetFilters}>清除</Button>
            ) : null}
          </div>

          <div className="net-traffic-section">
            <Table<NetworkTraceRecord>
              size="small"
              rowKey="id"
              loading={loading}
              columns={historyColumns}
              dataSource={items}
              pagination={false}
              tableLayout="fixed"
              scroll={{ x: 844 }}
              onRow={(rec) => ({
                onClick: () => setSelected(rec),
                style: { cursor: 'pointer' }
              })}
              locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无流量观测记录" /> }}
            />
            {nextCursor ? (
              <div className="net-traffic-load-more">
                <Button size="small" loading={loadingMore} onClick={() => void loadHistory(nextCursor)}>
                  加载更多
                </Button>
              </div>
            ) : null}
          </div>
        </>
      ) : (
        <>
          <div className="net-traffic-filters">
            <Input
              size="small"
              allowClear
              prefix={<SearchOutlined />}
              placeholder="筛选实时连接：应用名 / 端口 :56800 / 节点 / 域名 / 出口 IP"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              style={{ width: 320 }}
            />
            {liveSearchNeedle ? (
              <>
                <span className="net-traffic-cell-sub">
                  命中 {filteredInFlight.length + filteredPoolConnections.length} / {activeCount} 条
                </span>
                <Button size="small" type="link" onClick={resetFilters}>清除</Button>
              </>
            ) : null}
          </div>

          <div className="net-traffic-section">
            <div className="net-traffic-section-head">
              <span>进行中请求 (aih-server)</span>
              <span className="net-traffic-cell-sub net-traffic-mono">{filteredInFlight.length} 条</span>
            </div>
            <Table<InFlightRequest>
              size="small"
              rowKey="id"
              columns={inFlightColumns}
              dataSource={filteredInFlight}
              pagination={false}
              tableLayout="fixed"
              scroll={{ x: 860 }}
              locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={liveSearchNeedle ? '当前筛选无匹配进行中请求' : '当前无进行中请求'} /> }}
            />
          </div>

          <div className="net-traffic-section">
            <div className="net-traffic-section-head">
              <span>出口池实时连接 ({host?.poolCore || 'sing-box'})</span>
              <span className="net-traffic-cell-sub net-traffic-mono">
                {filteredPoolConnections.length} 条 · 总计 ↑ {formatBytes(host?.uploadTotal)} · ↓ {formatBytes(host?.downloadTotal)}
              </span>
            </div>
            <Table<PoolConnection>
              size="small"
              rowKey="id"
              columns={poolConnColumns}
              dataSource={filteredPoolConnections}
              pagination={false}
              tableLayout="fixed"
              scroll={{ x: 860 }}
              locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={liveSearchNeedle ? '当前筛选无匹配出口池连接' : '当前无出口池活跃连接'} /> }}
            />
          </div>
        </>
      )}

      <Drawer
        open={Boolean(selected)}
        title="请求线路详情"
        onClose={() => setSelected(null)}
        width="min(520px, 100vw)"
        extra={
          selected && (selected.egressNodeId || selected.egressNodeName) ? (
            <Button
              size="small"
              icon={<NodeIndexOutlined />}
              onClick={() => {
                const target = selected.egressNodeId || selected.egressNodeName;
                setSelected(null);
                navigate(`/toolkit?panel=egress-pool&node=${encodeURIComponent(target)}`);
              }}
            >
              在出口池中查看节点
            </Button>
          ) : null
        }
      >
        {selected ? (
          <dl className="net-traffic-drawer-facts">
            <dt>来源类别</dt>
            <dd><Tag color={CATEGORY_COLORS[selected.category] || 'default'}>{CATEGORY_LABELS[selected.category] || selected.category}</Tag></dd>
            <dt>时间</dt>
            <dd className="net-traffic-mono">{dayjs(selected.timestampMs).format('YYYY-MM-DD HH:mm:ss.SSS')}</dd>
            <dt>请求 ID</dt>
            <dd><Typography.Text copyable={Boolean(selected.requestId)} className="net-traffic-mono">{selected.requestId || '—'}</Typography.Text></dd>
            <dt>账号</dt>
            <dd>{selected.accountRef ? `${accountLabel(selected.accountRef)} (${selected.accountRef})` : '—'}</dd>
            <dt>会话 ID</dt>
            <dd className="net-traffic-mono">{selected.sessionId || '—'}</dd>
            <dt>目标 / 接口</dt>
            <dd className="net-traffic-mono">{selected.method} {selected.targetHost}{selected.endpoint}</dd>
            <dt>协议 / 模型</dt>
            <dd>{selected.transport || '—'}{selected.model ? ` · ${selected.model}` : ''}</dd>
            <dt>出口模式</dt>
            <dd>{EGRESS_MODE_LABELS[selected.egressMode] || selected.egressMode || '—'}</dd>
            <dt>实际节点</dt>
            <dd>{selected.egressNodeName || selected.egressNodeId || '—'}</dd>
            <dt>出口 IP / 地区</dt>
            <dd className="net-traffic-mono">{[selected.egressExitIp, selected.egressRegion].filter(Boolean).join(' · ') || '—'}</dd>
            <dt>代理地址</dt>
            <dd className="net-traffic-mono">{selected.egressProxy || '—'}</dd>
            <dt>宿主路径提示</dt>
            <dd>{selected.hostRouteHint || '—'}</dd>
            <dt>上行流量 / 速度</dt>
            <dd className="net-traffic-mono">{formatBytes(selected.txBytes)} · {formatSpeed(selected.txBps)}</dd>
            <dt>下行流量 / 速度</dt>
            <dd className="net-traffic-mono">{formatBytes(selected.rxBytes)} · {formatSpeed(selected.rxBps)}</dd>
            <dt>耗时分解</dt>
            <dd className="net-traffic-mono">
              总 {formatDurationMs(selected.durationMs)} · DNS {formatDurationMs(selected.dnsMs)} · TLS {formatDurationMs(selected.tlsMs)} · TTFB {formatDurationMs(selected.ttfbMs)}
            </dd>
            <dt>状态码 / 错误</dt>
            <dd>
              <Tag color={isFailedTrace(selected) ? 'error' : 'success'}>
                {selected.errorCode || (selected.statusCode > 0 ? `HTTP ${selected.statusCode}` : 'OK')}
              </Tag>
            </dd>
            {selected.errorDetail ? (
              <>
                <dt>错误详情</dt>
                <dd className="net-traffic-mono">{selected.errorDetail}</dd>
              </>
            ) : null}
          </dl>
        ) : null}
      </Drawer>

      <EgressModeVerifyModal open={verifyOpen} onClose={() => setVerifyOpen(false)} />
    </section>
  );
}

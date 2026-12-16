import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Space, message } from 'antd';
import { GlobalOutlined, ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import BulkEgressModal from '@/features/egress-upstream/BulkEgressModal';
import ProviderNetworkLayers from './ProviderNetworkLayers';
import ProviderNetworkStrategies from './ProviderNetworkStrategies';
import ProviderNetworkRouting from './ProviderNetworkRouting';
import ProviderNetworkDiagnostics from './ProviderNetworkDiagnostics';
import ProviderNetworkTable from './ProviderNetworkTable';
import ProviderNetworkUpstreams from './ProviderNetworkUpstreams';
import { egressUpstreamAPI } from '@/features/egress-upstream/egress-upstream-api';
import { describeGeo, describeProbeResult } from '@/features/egress-upstream/egress-upstream-presentation';
import { egressErrorText, egressRequestError as describeError, type BulkEgressTarget } from '@/features/egress-upstream/bulk-egress';
import type {
  EgressAccountProbeResult,
  EgressDiagnostics,
  EgressRoutingPolicy,
  EgressRoutingTestResult,
  EgressStrategyStatus,
  EgressUpstreamView
} from '@/features/egress-upstream/types';
import { accountsAPI, toolkitAPI, watchEgressUpstreams } from '@/services/api';
import type { Account, AccountEgressMode, ProxyStatusResponse } from '@/types';
import { buildProviderNetworkRows, type ProviderNetworkRow } from './provider-network-model';
import './provider-network.css';

export interface ProviderNetworkSettingsProps {
  provider: string;
}

interface ConfiguringState {
  title: string;
  targets: BulkEgressTarget[];
  upstreamId?: string;
  initialMode?: AccountEgressMode;
  initialProxyUrl?: string;
  initialSshId?: string;
}

/**
 * Toolkit → agent/harness 高级设置 → 网络。
 *
 * 默认出口跟随 OAuth 授权时使用的服务端网络；账号可以独立设置出口（出口池 /
 * 代理地址 / 系统代理 / 直连）。这里只消费账号出口与上游地区策略的既有事实，
 * 不维护第二份网络配置。
 */
export default function ProviderNetworkSettings({ provider }: ProviderNetworkSettingsProps) {
  const normalizedProvider = provider.trim().toLowerCase();
  const [view, setView] = useState<EgressUpstreamView | null>(null);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState('');
  const [probes, setProbes] = useState<Record<string, EgressAccountProbeResult>>({});
  const [probingNodes, setProbingNodes] = useState(false);
  const [configuring, setConfiguring] = useState<ConfiguringState | null>(null);
  const [proxyStatus, setProxyStatus] = useState<ProxyStatusResponse | null>(null);
  const [diagnostics, setDiagnostics] = useState<EgressDiagnostics | null>(null);
  const [strategies, setStrategies] = useState<EgressStrategyStatus[]>([]);
  const [routing, setRouting] = useState<EgressRoutingPolicy | null>(null);
  const [routingRestart, setRoutingRestart] = useState(true);
  const [routingSaving, setRoutingSaving] = useState(false);
  const [routingTestTarget, setRoutingTestTarget] = useState('');
  const [routingTestResult, setRoutingTestResult] = useState<EgressRoutingTestResult | null>(null);
  const [routingTesting, setRoutingTesting] = useState(false);
  const [routingStatus, setRoutingStatus] = useState('');
  const [routingStatusTone, setRoutingStatusTone] = useState<'info' | 'success' | 'error'>('info');
  const [sshNames, setSshNames] = useState<Record<string, string>>({});

  const viewRequest = useRef(0);
  const fullRequest = useRef(0);
  const savedRouting = useRef<EgressRoutingPolicy | null>(null);

  // 推送与探测只回读上游，不能重载路由表单，也不能让慢的初次请求覆盖新判定。
  const refreshUpstreams = useCallback(async () => {
    const id = ++viewRequest.current;
    try {
      const next = await egressUpstreamAPI.view();
      if (id !== viewRequest.current) return;
      setView(next);
      setError('');
    } catch (error) {
      if (id === viewRequest.current) setError(describeError(error));
    }
  }, []);

  const load = useCallback(async () => {
    const id = ++fullRequest.current;
    const previous = savedRouting.current;
    setLoading(true);
    const [accountsResult, proxyResult, diagnosticsResult, candidatesResult, strategiesResult, routingResult] = await Promise.allSettled([
      accountsAPI.list(),
      toolkitAPI.getProxy(),
      egressUpstreamAPI.diagnostics(),
      toolkitAPI.listProxyCandidates(),
      egressUpstreamAPI.strategies(),
      egressUpstreamAPI.routing(),
      refreshUpstreams()
    ]);
    if (id !== fullRequest.current) return;
    if (accountsResult.status === 'fulfilled') {
      setAccounts((accountsResult.value.accounts || []).filter(
        (account) => String(account.provider || '').trim().toLowerCase() === normalizedProvider
      ));
    }
    setProxyStatus(proxyResult.status === 'fulfilled' ? proxyResult.value : null);
    setDiagnostics(diagnosticsResult.status === 'fulfilled' ? diagnosticsResult.value : null);
    if (candidatesResult.status === 'fulfilled') {
      const names: Record<string, string> = {};
      for (const item of candidatesResult.value) {
        names[item.id] = item.name;
      }
      setSshNames(names);
    }
    setStrategies(strategiesResult.status === 'fulfilled' ? strategiesResult.value : []);
    if (routingResult.status === 'fulfilled' && routingResult.value && savedRouting.current === previous) {
      const next = routingResult.value;
      savedRouting.current = next;
      // 表单编辑始终创建新对象；手动刷新也只更新未修改的草稿。
      setRouting((current) => current === previous ? next : current);
    }
    setLoading(false);
  }, [normalizedProvider, refreshUpstreams]);

  useEffect(() => {
    setAccounts([]);
    setConfiguring(null);
    setProbes({});
    void load();
    const source = watchEgressUpstreams();
    source.onmessage = () => { void refreshUpstreams(); };
    return () => {
      fullRequest.current++;
      viewRequest.current++;
      source.close();
    };
  }, [load, refreshUpstreams]);

  const providerUpstreams = useMemo(
    () => (view?.upstreams || []).filter(
      (upstream) => (upstream.providers || []).some(
        (item) => String(item || '').trim().toLowerCase() === normalizedProvider
      )
    ),
    [normalizedProvider, view]
  );

  const rows = useMemo(
    () => buildProviderNetworkRows(accounts, providerUpstreams, provider),
    [accounts, provider, providerUpstreams]
  );

  // 弹窗保存的是目标和初值，节点、证据与账号绑定始终取当前视图。
  const configuringUpstream = configuring?.targets.length === 1
    ? rows.find((row) => row.accountRef === configuring.targets[0].accountRef)?.upstream || null
    : providerUpstreams.find((item) => item.id === configuring?.upstreamId) || null;

  const targetFor = useCallback((row: ProviderNetworkRow): BulkEgressTarget => ({
    provider: row.entry?.provider || normalizedProvider,
    accountRef: row.accountRef,
    label: row.label
  }), [normalizedProvider]);

  const openSingle = useCallback((row: ProviderNetworkRow) => {
    const currentMode = row.entry?.egress?.mode;
    const currentValue = String(row.entry?.egress?.proxyUrl || '');
    const knownMode = currentMode && currentMode !== 'node' && currentMode !== 'group'
      ? currentMode as AccountEgressMode
      : undefined;
    setConfiguring({
      title: `设置出口 · ${row.label}`,
      targets: [targetFor(row)],
      upstreamId: row.upstream?.id,
      initialMode: knownMode,
      initialProxyUrl: knownMode === 'url' ? currentValue : '',
      initialSshId: knownMode === 'ssh' ? currentValue : ''
    });
  }, [targetFor]);

  const openAll = useCallback(() => {
    if (!rows.length) return;
    setConfiguring({
      title: `为全部账号设置出口 · ${rows.length} 个账号`,
      targets: rows.map(targetFor),
      upstreamId: providerUpstreams.length === 1 ? providerUpstreams[0].id : undefined
    });
  }, [providerUpstreams, rows, targetFor]);

  const openStrategy = useCallback((strategy: EgressStrategyStatus) => {
    if (!rows.length) return;
    setConfiguring({
      title: `${strategy.label} · 应用到全部账号`,
      targets: rows.map(targetFor),
      upstreamId: providerUpstreams.length === 1 ? providerUpstreams[0].id : undefined,
      initialMode: strategy.id as AccountEgressMode
    });
  }, [providerUpstreams, rows, targetFor]);

  const refreshNetwork = async () => {
    setBusy('network');
    try {
      await egressUpstreamAPI.refreshNetwork();
      message.success('本机出口位置已更新');
      await refreshUpstreams();
    } catch (refreshError) {
      message.error(describeError(refreshError));
    } finally {
      setBusy('');
    }
  };

  const restoreDefault = async (row: ProviderNetworkRow) => {
    setBusy(`restore:${row.accountRef}`);
    try {
      const { ok, binding, apply } = await accountsAPI.saveAccountEgress(row.entry?.provider || normalizedProvider, row.accountRef, null);
      if (!ok || binding !== null || (apply && (!apply.ok || apply.applied === false))) {
        const detail = egressErrorText(apply?.error) || egressErrorText(apply?.reason) || '未能确认解除绑定';
        const rollback = apply?.rolledBack ? '已恢复原绑定' : apply?.rolledBack === false || apply?.rollbackError ? '回滚失败' : '请核对绑定';
        message.warning(`${detail}，${rollback}`);
      } else {
        message.success('已解除绑定，恢复默认网络设置');
        setProbes((current) => {
          const next = { ...current };
          delete next[row.accountRef];
          return next;
        });
      }
      await load();
    } catch (restoreError) {
      message.error(describeError(restoreError));
    } finally {
      setBusy('');
    }
  };

  const testConnection = async (row: ProviderNetworkRow) => {
    if (!row.upstream) {
      message.warning('该账号没有可探测的上游主机');
      return;
    }
    setBusy(`probe:${row.accountRef}`);
    try {
      const result = await egressUpstreamAPI.probeAccount(row.upstream.id, row.accountRef);
      const detail = egressErrorText(result.reason) || egressErrorText(result.message) || egressErrorText(result.error);
      const status = !result.ok && result.status !== 'blocked' ? 'skipped' : result.status;
      setProbes((current) => ({ ...current, [row.accountRef]: { ...result, status, reason: detail } }));
      if (status === 'reachable') message.success('连接可用');
      else if (status === 'blocked') message.warning(`连接不可用：${detail || '被拒绝'}`);
      else message.warning(detail || '本次未执行探测');
      await refreshUpstreams();
    } catch (probeError) {
      message.error(describeError(probeError));
    } finally {
      setBusy('');
    }
  };

  const probeNodes = async (nodes: string[]) => {
    if (!configuringUpstream || !nodes.length || probingNodes) return;
    setProbingNodes(true);
    try {
      const result = await egressUpstreamAPI.probe(configuringUpstream.id, nodes);
      const feedback = describeProbeResult({ ...result, error: egressErrorText(result.error), message: egressErrorText(result.message) });
      message[feedback.tone](feedback.text);
      await refreshUpstreams();
    } catch (probeError) {
      message.error(describeError(probeError));
    } finally {
      setProbingNodes(false);
    }
  };

  const updateRoutingRule = useCallback((index: number, patch: Partial<EgressRoutingPolicy['rules'][number]>) => {
    setRouting((current) => {
      if (!current) return current;
      const rules = current.rules.map((rule, ruleIndex) => (ruleIndex === index ? { ...rule, ...patch } : rule));
      return { ...current, rules };
    });
  }, []);

  const addRoutingRule = useCallback(() => {
    setRouting((current) => current ? {
      ...current,
      rules: [...current.rules, {
        id: `r${Date.now().toString(36)}`,
        type: 'domain-suffix',
        value: '',
        action: 'proxy'
      }]
    } : current);
  }, []);

  const removeRoutingRule = useCallback((index: number) => {
    setRouting((current) => current ? { ...current, rules: current.rules.filter((_, i) => i !== index) } : current);
  }, []);

  const moveRoutingRule = useCallback((index: number, delta: number) => {
    setRouting((current) => {
      if (!current) return current;
      const next = index + delta;
      if (next < 0 || next >= current.rules.length) return current;
      const rules = [...current.rules];
      [rules[index], rules[next]] = [rules[next], rules[index]];
      return { ...current, rules };
    });
  }, []);

  const updateRoutingDNS = useCallback((patch: Partial<EgressRoutingPolicy['dns']>) => {
    setRouting((current) => current ? { ...current, dns: { ...current.dns, ...patch } } : current);
  }, []);

  const testRouting = async () => {
    if (!routingTestTarget.trim()) return;
    setRoutingTesting(true);
    try {
      setRoutingTestResult(await egressUpstreamAPI.testRouting(routingTestTarget.trim()));
    } catch (error) {
      message.error(describeError(error));
      setRoutingTestResult(null);
    } finally {
      setRoutingTesting(false);
    }
  };

  const saveRouting = async () => {
    if (!routing) return;
    setRoutingSaving(true);
    setRoutingStatus('');
    try {
      const payload: EgressRoutingPolicy = {
        ...routing,
        dns: {
          ...routing.dns,
          servers: routing.dns.servers.map((server) => server.trim()).filter(Boolean)
        }
      };
      const result = await egressUpstreamAPI.saveRouting(payload, routingRestart);
      if (!result.ok) throw new Error(egressErrorText(result.error) || '路由/DNS 保存失败');
      const next = result.policy || payload;
      savedRouting.current = next;
      setRouting((current) => current === routing ? next : current);
      if (result.applied === false) {
        setRoutingStatusTone('error');
        setRoutingStatus(egressErrorText(result.error) || '已保存，但出口池重启失败；下次池启动生效。');
        message.warning('已保存，但出口池重启失败');
      } else {
        const suffix = routingRestart && view?.pool?.ready ? '，出口池已重启。' : '；下次池启动生效。';
        setRoutingStatusTone('success');
        setRoutingStatus(`路由/DNS 已保存${suffix}`);
        message.success('路由/DNS 已保存');
      }
      await refreshUpstreams();
    } catch (error) {
      setRoutingStatusTone('error');
      setRoutingStatus(describeError(error));
      message.error(describeError(error));
    } finally {
      setRoutingSaving(false);
    }
  };


  if (loading && !view && !accounts.length) {
    return <div className="pn pn--loading">正在读取账号与网络出口…</div>;
  }

  const direct = view?.network?.direct || null;

  return (
    <section className="pn" aria-label="网络与出口">
      <header className="pn-head">
        <div>
          <strong>网络与出口</strong>
          <span>
            未绑定时使用默认网络。可按账号选择出口池、SSH 出口、代理地址、系统代理、外部 TUN 或直连。
            直连不注入账号代理，实际网络路径仍受系统设置影响。
          </span>
        </div>
        <Space size={6}>
          <Button
            size="small"
            icon={<GlobalOutlined />}
            loading={busy === 'network'}
            onClick={() => void refreshNetwork()}
          >
            重新检测本机出口
          </Button>
          <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
            刷新
          </Button>
        </Space>
      </header>

      {error ? <InlineNote tone="error">网络出口读取失败：{error}</InlineNote> : null}

      <div className="pn-stats">
        <span>
          本机默认出口：
          <strong>{direct ? describeGeo(direct.geo) : '位置未知'}</strong>
          {direct?.stale ? <small className="pn-muted"> · 位置可能过期</small> : null}
        </span>
        <span>
          出口池：
          <strong>{view?.pool?.ready ? `${view.pool.nodeCount} 个节点` : view?.pool?.starting ? '启动中' : view ? '未就绪' : '未知'}</strong>
          {view?.pool?.ready && view.pool.geoKnown < view.pool.nodeCount
            ? <small className="pn-muted"> · {view.pool.nodeCount - view.pool.geoKnown} 个待查位置</small>
            : null}
        </span>
        <span>
          上游：
          <strong>{providerUpstreams.length ? providerUpstreams.map((upstream) => upstream.host).join('、') : '未发现'}</strong>
        </span>
      </div>

      <ProviderNetworkLayers proxyStatus={proxyStatus} />

      <ProviderNetworkStrategies
        strategies={strategies}
        canApply={rows.length > 0}
        onApply={openStrategy}
      />

      {routing ? (
        <ProviderNetworkRouting
          routing={routing}
          restart={routingRestart}
          onRestartChange={setRoutingRestart}
          saving={routingSaving}
          testTarget={routingTestTarget}
          onTestTargetChange={setRoutingTestTarget}
          testResult={routingTestResult}
          testing={routingTesting}
          status={routingStatus}
          statusTone={routingStatusTone}
          onUpdateRule={updateRoutingRule}
          onAddRule={addRoutingRule}
          onRemoveRule={removeRoutingRule}
          onMoveRule={moveRoutingRule}
          onUpdateDNS={updateRoutingDNS}
          onTest={() => void testRouting()}
          onSave={() => void saveRouting()}
        />
      ) : null}

      {diagnostics ? <ProviderNetworkDiagnostics diagnostics={diagnostics} /> : null}

      <ProviderNetworkTable
        rows={rows}
        probes={probes}
        busy={busy}
        sshNames={sshNames}
        onOpen={openSingle}
        onProbe={(row) => void testConnection(row)}
        onRestore={(row) => void restoreDefault(row)}
        onOpenAll={openAll}
      />

      <ProviderNetworkUpstreams upstreams={providerUpstreams} hasView={Boolean(view)} />

      <BulkEgressModal
        open={Boolean(configuring)}
        title={configuring?.title}
        initialMode={configuring?.initialMode}
        initialProxyUrl={configuring?.initialProxyUrl}
        initialSshId={configuring?.initialSshId}
        strategies={strategies}
        upstream={configuringUpstream}
        groups={view?.groups || []}
        poolReady={Boolean(view?.pool?.ready)}
        targets={configuring?.targets || []}
        probing={probingNodes}
        onProbe={probeNodes}
        onClose={(changed) => {
          setConfiguring(null);
          if (changed) {
            setProbes((current) => {
              const next = { ...current };
              for (const target of configuring?.targets || []) delete next[target.accountRef];
              return next;
            });
            void load();
          }
        }}
      />
    </section>
  );
}

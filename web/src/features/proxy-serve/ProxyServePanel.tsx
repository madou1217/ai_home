import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Card, Input, InputNumber, Segmented, Select, Space, Switch, Tag, Typography, message } from 'antd';
import {
  CheckCircleOutlined,
  CloudServerOutlined,
  DeploymentUnitOutlined,
  DisconnectOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  StopOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { useActiveDeviceScope, useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { useProxyCandidates } from './use-proxy-candidates';
import {
  appsAPI,
  describeProxyServeError,
  proxyServeAPI,
  type LocalApp,
  type ProxyServeFabricPath,
  type ProxyServeFabricPeer,
  type ProxyServeService,
  type ProxyServeSSHConnection,
  type ProxyServeView
} from './proxy-serve-api';
import './ProxyServePanel.css';

const POLL_INTERVAL_MS = 5000;

type ProxyTransport = 'server' | 'ssh-peer' | 'fabric';

function anonymousHTTP(value?: string) {
  return value && /^http:\/\/127\.0\.0\.1:\d+\/?$/.test(value) ? value : '';
}

function maskedURL(value: string) {
  return value.replace(/^(\w+:\/\/)[^/]*@/, '$1***@');
}

function formatStartedAt(value?: number) {
  if (!value) return '';
  return new Date(value).toLocaleTimeString([], {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit'
  });
}

/**
 * 本机代理入口面板。
 *
 * WebUI 启停本机 Server 的入口，租约与健康检查由入口持有。SSH 对等模式在远端启动远端自己的代理入口，只把入口端口
 * 转发回来；远端 Management Key 不出对端。系统代理 / TUN 需要提权，
 * 页面只给可复制命令，不在管理面静默改系统网络或创建 TUN。
 */
export default function ProxyServePanel() {
  return <ProxyServeWorkspace key={useActiveDeviceScope()} />;
}

function ProxyServeWorkspace() {
  const { isCurrent, target } = useDeviceOperationScope();
  const viewGeneration = useRef(0);
  const candidates = useProxyCandidates();
  const [view, setView] = useState<ProxyServeView | null>(null);
  const [sshConnections, setSSHConnections] = useState<ProxyServeSSHConnection[]>([]);
  const [fabricPeers, setFabricPeers] = useState<ProxyServeFabricPeer[]>([]);
  const [fabricPaths, setFabricPaths] = useState<ProxyServeFabricPath[]>([]);
  const [fabricPeer, setFabricPeer] = useState('');
  const [fabricPathId, setFabricPathId] = useState('');
  const [fabricError, setFabricError] = useState('');
  const [transport, setTransport] = useState<ProxyTransport>('server');
  const [peer, setPeer] = useState('');
  const [peerVia, setPeerVia] = useState('');
  const [peerAih, setPeerAih] = useState('');
  const [selector, setSelector] = useState('auto');
  const [remoteSelector, setRemoteSelector] = useState('auto');
  const [socks5, setSocks5] = useState(true);
  const [httpPort, setHttpPort] = useState(6152);
  const [socksPort, setSocksPort] = useState(6153);
  const [anonymous, setAnonymous] = useState(true);
  const [apps, setApps] = useState<LocalApp[]>([]);
  const [appID, setAppID] = useState('');
  const [appBusy, setAppBusy] = useState('');
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [service, setService] = useState<ProxyServeService | null>(null);
  const [serviceDraft, setServiceDraft] = useState<{ selector: string; socks5: boolean }>();
  const [serviceError, setServiceError] = useState('');
  const [sshError, setSSHError] = useState('');

  const session = view?.session;
  const running = Boolean(session?.running);
  const peerMode = transport === 'ssh-peer';
  const fabricMode = transport === 'fabric';
  const remoteMode = peerMode || fabricMode;

  const runningPeer = session?.transport === 'ssh-peer';
  const runningFabric = session?.transport === 'fabric';
  const activeProblem = running && !runningPeer && !runningFabric && session?.selector
    ? candidates.issue(session.selector, true) : '';
  const localProblem = candidates.issue(selector);
  // A saved login task is independent of the one-shot entry. Never overwrite
  // its pinned node or SOCKS setting when editing the temporary listener.
  const serviceOptions = serviceDraft || (service?.installed
    ? { selector: service.selector || '', socks5: !service.noSocks } : { selector, socks5 });
  const serviceProblem = serviceOptions.selector ? candidates.issue(serviceOptions.selector) : '请选择常驻出口';
  const startProblem = remoteMode ? (!remoteSelector.trim() ? '请输入远端选择器' : '') : localProblem;
  const portConflict = socks5 && (httpPort || 6152) === (socksPort || 6153);
  const selectedApp = apps.find(item => item.id === appID);
  const launchURL = running ? anonymousHTTP(session?.httpUrl) : '';
  const appProblem = selectedApp?.proxyMode === 'system' ? '此应用使用 Windows 系统网络，不能指定单应用代理。'
    : !running ? '带代理启动前，请先启动入口。' : !launchURL ? '带代理启动需要匿名 HTTP 入口。' : activeProblem;

  const refreshView = useCallback(async () => {
    const token = ++viewGeneration.current;
    try {
      const next = await proxyServeAPI.view(target);
      if (token !== viewGeneration.current || !isCurrent()) return;
      setView(next);
      setError('');
    } catch (loadError) {
      if (token === viewGeneration.current && isCurrent()) setError(describeProxyServeError(loadError));
    }
  }, [target, isCurrent]);

  const load = useCallback(async () => {
    const token = ++viewGeneration.current;
    setLoading(true);
    const [viewResult, serviceResult, sshResult, appsResult, fabricResult] = await Promise.allSettled([
      proxyServeAPI.view(target),
      proxyServeAPI.serviceStatus(target),
      proxyServeAPI.listSSHConnections(target),
      appsAPI.list(),
      proxyServeAPI.listFabricSnapshot(target)
    ]);
    if (!isCurrent()) return;
    if (token !== viewGeneration.current) {
      setLoading(false);
      return;
    }
    if (viewResult.status === 'fulfilled') {
      setView(viewResult.value);
      setError('');
    } else {
      setError(describeProxyServeError(viewResult.reason));
    }
    if (serviceResult.status === 'fulfilled') {
      setService(serviceResult.value);
      setServiceError('');
    } else {
      setService(null);
      setServiceError(describeProxyServeError(serviceResult.reason));
    }
    if (sshResult.status === 'fulfilled') {
      setSSHConnections(sshResult.value);
      setSSHError('');
    } else {
      setSSHConnections([]);
      setSSHError(describeProxyServeError(sshResult.reason));
    }
    if (fabricResult.status === 'fulfilled') {
      setFabricPeers(fabricResult.value.peers);
      setFabricPaths(fabricResult.value.paths);
      setFabricError('');
    } else {
      setFabricPeers([]);
      setFabricPaths([]);
      setFabricError(describeProxyServeError(fabricResult.reason));
    }
    setApps(appsResult.status === 'fulfilled' ? appsResult.value : []);
    setLoading(false);
  }, [target, isCurrent]);

  useEffect(() => {
    void load();
  }, [load]);

  // 子进程可能自行退出（租约续期失败/出口不可用）；页面可见时轻量轮询状态。
  useEffect(() => {
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible' && !busy && !loading) void refreshView();
    }, POLL_INTERVAL_MS);
    const onVisibility = () => {
      if (document.visibilityState === 'visible' && !busy && !loading) void refreshView();
    };
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [busy, loading, refreshView]);

  // 已保存的 SSH 连接被删除时清空对等选择，避免提交已知无效连接。
  useEffect(() => {
    if (!peer) return;
    if (!sshConnections.some((item) => item.id === peer)) setPeer('');
  }, [peer, sshConnections]);

  useEffect(() => {
    if (!peerVia) return;
    if (!sshConnections.some((item) => item.id === peerVia)) setPeerVia('');
  }, [peerVia, sshConnections]);

  const peerLabel = useCallback(
    (connectionID?: string) => {
      if (!connectionID) return '';
      const connection = sshConnections.find((item) => item.id === connectionID);
      return connection?.label || connectionID;
    },
    [sshConnections]
  );

  const peerOptions = useMemo(
    () =>
      sshConnections.map((connection) => ({
        value: connection.id,
        label: `${connection.label} · ${connection.user}@${connection.host}:${connection.port}`
      })),
    [sshConnections]
  );

  const viaOptions = useMemo(
    () =>
      sshConnections
        .filter((connection) => connection.id !== peer)
        .map((connection) => ({
          value: connection.id,
          label: `经 ${connection.label} 跳板`
        })),
    [peer, sshConnections]
  );

  const trustedFabricPeers = useMemo(
    () => fabricPeers.filter((item) => item.state === 'trusted'),
    [fabricPeers]
  );

  const fabricPeerOptions = useMemo(
    () => trustedFabricPeers.map((item) => ({
      value: item.node,
      label: `${item.node} · Epoch ${item.epoch}`
    })),
    [trustedFabricPeers]
  );

  const matchingFabricPaths = useMemo(
    () => fabricPaths.filter((item) => !fabricPeer || item.target === fabricPeer),
    [fabricPaths, fabricPeer]
  );

  const selectedFabricPath = useMemo(
    () => matchingFabricPaths.find((item) => item.id === fabricPathId) || matchingFabricPaths[0] || null,
    [fabricPathId, matchingFabricPaths]
  );

  const changeTransport = (value: ProxyTransport) => {
    setTransport(value);
    setRemoteSelector('auto');
  };

  const start = async () => {
    if (!isCurrent() || startProblem || portConflict || busy || loading || running || service?.loaded) return;
    if (peerMode && !peer) {
      message.warning('请选择 SSH 对等节点');
      return;
    }
    if (fabricMode && !fabricPeer) {
      message.warning('请选择已信任的 Fabric 节点');
      return;
    }
    ++viewGeneration.current;
    setBusy('start');
    setError('');
    try {
      const next = await proxyServeAPI.start({
        selector: remoteMode ? remoteSelector.trim() : selector,
        noSocks: !socks5,
        httpPort,
        socksPort,
        anonymous,
        peer: peerMode ? peer : undefined,
        peerVia: peerMode && peerVia ? peerVia : undefined,
        peerAih: peerMode && peerAih.trim() ? peerAih.trim() : undefined,
        fabric: fabricMode ? fabricPeer : undefined,
        fabricPath: fabricMode && (fabricPathId || selectedFabricPath?.id) ? (fabricPathId || selectedFabricPath?.id) : undefined,
      }, target);
      if (!isCurrent()) return;
      setView((current) => ({
        ...next,
        cliAvailable: current?.cliAvailable ?? true
      }));
      message.success(
        fabricMode
          ? '已通过 Fabric 节点开启代理入口'
          : peerMode
            ? '已通过 SSH 借用对等节点入口'
            : '本机代理入口已开启'
      );
    } catch (startError) {
      if (!isCurrent()) return;
      const text = describeProxyServeError(startError);
      setError(text);
      message.error(text);
    } finally {
      setBusy('');
    }
  };

  const stop = async () => {
    if (!isCurrent() || busy || loading) return;
    ++viewGeneration.current;
    setBusy('stop');
    try {
      const next = await proxyServeAPI.stop(target);
      if (!isCurrent()) return;
      setView((current) => ({
        ...next,
        cliAvailable: current?.cliAvailable ?? true
      }));
      message.success('本机代理入口已停止');
    } catch (stopError) {
      if (!isCurrent()) return;
      message.error(describeProxyServeError(stopError));
    } finally {
      setBusy('');
    }
  };

  const refreshService = async () => {
    if (!isCurrent() || busy || loading) return;
    setBusy('service-refresh');
    try {
      setService(await proxyServeAPI.serviceStatus(target));
      setServiceError('');
    } catch (serviceLoadError) {
      if (!isCurrent()) return;
      const text = describeProxyServeError(serviceLoadError);
      setServiceError(text);
      message.error(text);
    } finally {
      setBusy('');
    }
  };

  const installService = async () => {
    if (!isCurrent() || serviceProblem || !service || running || busy || loading) return;
    if (remoteMode) {
      message.warning('常驻服务只支持本机 Server 来源');
      return;
    }
    setBusy('service-install');
    setServiceError('');
    try {
      const next = await proxyServeAPI.installService({ selector: serviceOptions.selector, noSocks: !serviceOptions.socks5 }, target);
      if (!isCurrent()) return;
      setService(next);
      setServiceDraft(undefined);
      message.success(service?.installed ? '常驻服务配置已更新' : '常驻服务已安装');
    } catch (serviceInstallError) {
      if (!isCurrent()) return;
      const text = describeProxyServeError(serviceInstallError);
      setServiceError(text);
      message.error(text);
    } finally {
      setBusy('');
    }
  };

  const uninstallService = async () => {
    if (!isCurrent() || busy || loading) return;
    setBusy('service-uninstall');
    setServiceError('');
    try {
      const next = await proxyServeAPI.uninstallService(target);
      if (!isCurrent()) return;
      setService(next);
      setServiceDraft(undefined);
      message.success('常驻服务已移除');
    } catch (serviceUninstallError) {
      if (!isCurrent()) return;
      const text = describeProxyServeError(serviceUninstallError);
      setServiceError(text);
      message.error(text);
    } finally {
      setBusy('');
    }
  };

  const launchApp = async (proxy: boolean) => {
    if (!isCurrent() || !selectedApp || busy || appBusy || (proxy && appProblem)) return;
    setAppBusy(proxy ? 'proxy' : 'plain');
    try {
      const result = await appsAPI.launch({ id: appID, proxy, remember: false, proxyUrl: proxy ? launchURL : undefined });
      if (!isCurrent()) return;
      message.success(
        proxy
          ? `已启动 ${result.app.name}（独立实例，代理 ${result.proxyUrl}，${result.proxyLabel}）`
          : `已启动 ${result.app.name}`
      );
      if (proxy && result.app.proxyMode === 'environment') {
        message.info('该应用通过环境变量读取代理；若它忽略 HTTP(S)_PROXY，代理不会生效。');
      }
    } catch (launchError) {
      if (!isCurrent()) return;
      message.error(describeProxyServeError(launchError));
    } finally {
      setAppBusy('');
    }
  };

  // Never interpolate a display name or remote free text into a command.
  const commandSelector = !remoteMode && !localProblem && /^(auto|pool|node_[a-zA-Z0-9_-]+|(?:ssh|id):[a-zA-Z0-9_-]+)$/.test(selector)
    ? `--selector ${selector}` : '';
  const systemCommand = `aih proxy serve ${commandSelector} --system --system-dry-run`;
  const tunCommand = `aih proxy serve ${commandSelector} --tun --tun-dry-run`;

  return (
    <section className="toolkit-page toolkit-domain-panel proxy-serve" aria-labelledby="toolkit-proxy-serve">
      <header className="toolkit-panel-header">
        <div>
          <div className="toolkit-panel-kicker">LOCAL PROXY INGRESS</div>
          <h2 id="toolkit-proxy-serve">本机代理入口</h2>
          <Typography.Text type="secondary">
            借用出口（SSH 主机 / 出口池 / 节点），在本机开启 HTTP 和 SOCKS5 入口，可选租约认证。也可以经已保存的 SSH
            连接，在远端 AIH 上启动入口并只把端口转发回来。
          </Typography.Text>
        </div>
        <Space size={6}>
          <Button icon={<ReloadOutlined />} loading={loading} disabled={Boolean(busy)} onClick={() => { void load(); void candidates.refresh(); }}>
            刷新
          </Button>
        </Space>
      </header>

      {error ? <InlineNote tone="error">代理入口状态读取或操作失败：{error}</InlineNote> : null}
      {view && !view.cliAvailable ? (
        <InlineNote tone="warning">{view.cliReason || '未找到与 Server 同目录的 aih-go 可执行文件'}</InlineNote>
      ) : null}
      {!running && startProblem ? <InlineNote tone="warning">{startProblem}。未更改原选择。</InlineNote> : null}
      {running && activeProblem ? <InlineNote tone="warning">入口仍在监听。{activeProblem}。</InlineNote> : null}
      {!running && service?.loaded ? <InlineNote tone="warning">常驻服务已加载，请先移除常驻服务再启动临时入口。</InlineNote> : null}
      {session?.error === 'proxy_control_unavailable' && running ? <InlineNote tone="warning">常驻控制通道不可用，看台可能显示另一个入口。</InlineNote> : null}
      {sshError && peerMode ? <InlineNote tone="warning">SSH 连接读取失败：{sshError}</InlineNote> : null}
      {fabricError && fabricMode ? <InlineNote tone="warning">Fabric 拓扑读取失败：{fabricError}</InlineNote> : null}

      <Card
        size="small"
        title={
          <Space>
            <DeploymentUnitOutlined />
            <strong>入口会话</strong>
          </Space>
        }
        extra={
          <Tag
            bordered={false}
            color={running ? 'success' : 'default'}
            icon={running ? <CheckCircleOutlined /> : <DisconnectOutlined />}
          >
            {running ? '运行中' : '未运行'}
          </Tag>
        }
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          {running ? (
            <>
              <div className="proxy-serve-meta">
                <span>
                  出口：<strong>{(!runningPeer && !runningFabric && candidates.bySelector.get(session?.selector || '')?.name) || session?.name || '解析中'}</strong>
                </span>
                {runningFabric ? (
                  <span>
                    链路：Fabric → {session?.fabric || session?.peer || '已信任节点'}
                    {session?.fabricPath ? ` (${session.fabricPath})` : ''}
                  </span>
                ) : runningPeer ? (
                  <span>
                    链路：SSH 对等 → {peerLabel(session?.peer)}
                    {session?.via ? `（经 ${peerLabel(session.via)}）` : ''}
                  </span>
                ) : (
                  <span>链路：本机 Server</span>
                )}
                {(runningPeer || runningFabric) && session?.path?.mode ? (
                  <Tag
                    bordered={false}
                    color={session.path.mode.includes('direct') ? 'success' : 'default'}
                  >
                    {runningFabric
                      ? `Fabric · ${session.path.mode}`
                      : session.path.mode === 'direct-p2p'
                        ? '直连 P2P · SSH'
                        : session.path.mode === 'peer-relay'
                          ? '对等中继 · SSH'
                          : '路径未知'}
                  </Tag>
                ) : null}
                <span>
                  选择器：<code>{session?.selector || 'auto'}</code>
                </span>
                {session?.pid ? <span>PID：{session.pid}</span> : null}
                {session?.startedAt ? <span>启动于 {formatStartedAt(session.startedAt)}</span> : null}
              </div>
              {(runningPeer || runningFabric) && (session?.path?.source || session?.path?.evidenceSource || session?.path?.pathId) ? (
                <Space size={6} wrap>
                  {session.path.pathId || session.path.path ? (
                    <Tag bordered={false}>PathID: {session.path.pathId || session.path.path}</Tag>
                  ) : null}
                  {session.path.mode ? <Tag bordered={false}>Mode: {session.path.mode}</Tag> : null}
                  {session.path.transport ? <Tag bordered={false}>Transport: {session.path.transport}</Tag> : null}
                  {session.path.evidenceSource || session.path.source ? (
                    <Tag bordered={false}>Evidence: {session.path.evidenceSource || session.path.source}</Tag>
                  ) : null}
                  {typeof session.path.relayBytes === 'number' ? (
                    <Tag bordered={false}>Relay: {session.path.relayBytes} B</Tag>
                  ) : null}
                </Space>
              ) : null}
              <div className="proxy-serve-urls">
                {session?.httpUrl ? (
                  <div className="proxy-serve-url">
                    <span>HTTP</span>
                    <Typography.Text code copyable={{ text: session.httpUrl }}>
                      {maskedURL(session.httpUrl)}
                    </Typography.Text>
                  </div>
                ) : null}
                {session?.socks5Url ? (
                  <div className="proxy-serve-url">
                    <span>SOCKS5</span>
                    <Typography.Text code copyable={{ text: session.socks5Url }}>
                      {maskedURL(session.socks5Url)}
                    </Typography.Text>
                  </div>
                ) : null}
              </div>
              <InlineNote tone="info" description={launchURL ? '本机应用无需凭据即可连接。' : '复制的完整 URL 包含凭据，请勿分享。'}>
                入口只监听本机回环地址。
              </InlineNote>
              <Space>
                <Button
                  danger
                  icon={<StopOutlined />}
                  loading={busy === 'stop'}
                  disabled={Boolean(busy || loading || appBusy)}
                  onClick={() => void stop()}
                >
                  停止入口
                </Button>
              </Space>
            </>
          ) : (
            <>
              {session?.error ? <InlineNote tone="error">上次入口已退出：{session.error}</InlineNote> : null}
              <div className="proxy-serve-controls">
                <label className="proxy-serve-field">
                  <span>入口来源</span>
                  <Segmented
                    value={transport}
                    onChange={(value) => changeTransport(value as ProxyTransport)}
                    options={[
                      { label: '本机 Server', value: 'server' },
                      { label: 'SSH 对等节点', value: 'ssh-peer' },
                      { label: 'Fabric 节点', value: 'fabric' }
                    ]}
                  />
                </label>
              </div>
              {fabricMode ? (
                <>
                  <div className="proxy-serve-controls">
                    <label className="proxy-serve-field">
                      <span>Fabric 对等节点</span>
                      <Select
                        style={{ minWidth: 320, maxWidth: '100%' }}
                        value={fabricPeer || undefined}
                        placeholder={fabricPeerOptions.length ? '选择已信任的 Fabric 节点' : '暂无已信任 Fabric 节点'}
                        options={fabricPeerOptions}
                        onChange={(value: string) => {
                          setFabricPeer(value);
                          setRemoteSelector('auto');
                          setFabricPathId('');
                        }}
                        popupMatchSelectWidth={false}
                      />
                    </label>
                    <label className="proxy-serve-field">
                      <span>候选路径（可选）</span>
                      <Select
                        style={{ minWidth: 240, maxWidth: '100%' }}
                        value={fabricPathId || undefined}
                        placeholder={matchingFabricPaths.length ? '自动选路' : '无已登记路径'}
                        options={matchingFabricPaths.map((item) => ({
                          value: item.id,
                          label: `${item.id} · ${item.mode || item.transport} · ${item.endpoint}`
                        }))}
                        onChange={setFabricPathId}
                        allowClear
                        popupMatchSelectWidth={false}
                      />
                    </label>
                  </div>
                  {selectedFabricPath ? (
                    <Space size={6} wrap>
                      <Tag bordered={false}>PathID: {selectedFabricPath.id}</Tag>
                      <Tag bordered={false} color={selectedFabricPath.mode.includes('direct') ? 'success' : 'default'}>
                        Mode: {selectedFabricPath.mode || 'unknown'}
                      </Tag>
                      <Tag bordered={false}>Transport: {selectedFabricPath.transport || 'fabric'}</Tag>
                      <Tag bordered={false}>Evidence: {selectedFabricPath.evidenceSource || 'configured'}</Tag>
                      {typeof selectedFabricPath.relayBytes === 'number' ? (
                        <Tag bordered={false}>Relay: {selectedFabricPath.relayBytes} B</Tag>
                      ) : null}
                    </Space>
                  ) : (
                    <InlineNote tone="info">
                      请在 Network Fabric 面板完成节点配对并登记候选路径；路径证据仅反映当前拓扑配置或实测样本。
                    </InlineNote>
                  )}
                </>
              ) : null}
              {peerMode ? (
                <div className="proxy-serve-controls">
                  <label className="proxy-serve-field">
                    <span>对等节点</span>
                    <Select
                      style={{ minWidth: 320, maxWidth: '100%' }}
                      value={peer || undefined}
                      placeholder="选择已保存的 SSH 连接"
                      options={peerOptions}
                      onChange={(value) => { setPeer(value); if (peerVia === value) setPeerVia(''); setRemoteSelector('auto'); }}
                      popupMatchSelectWidth={false}
                    />
                  </label>
                  <label className="proxy-serve-field">
                    <span>跳板（可选）</span>
                    <Select
                      style={{ minWidth: 220, maxWidth: '100%' }}
                      value={peerVia || undefined}
                      placeholder="直连对等节点"
                      options={viaOptions}
                      onChange={(value) => setPeerVia(value || '')}
                      allowClear
                      popupMatchSelectWidth={false}
                    />
                  </label>
                </div>
              ) : null}
              <div className="proxy-serve-controls">
                <label className="proxy-serve-field">
                  <span>{remoteMode ? '远端选择器' : '出口选择器'}</span>
                  {remoteMode ? (
                    <Input
                      style={{ width: 320, maxWidth: '100%' }}
                      value={remoteSelector}
                      placeholder="auto / pool / 远端节点 ID"
                      onChange={(event) => setRemoteSelector(event.target.value)}
                    />
                  ) : (
                    <Select
                      style={{ minWidth: 320, maxWidth: '100%' }}
                      value={selector}
                      options={candidates.options} showSearch optionFilterProp="label"
                      onChange={setSelector}
                      popupMatchSelectWidth={false}
                    />
                  )}
                </label>
                <label className="proxy-serve-field proxy-serve-switch">
                  <span>同时提供 SOCKS5</span>
                  <Switch checked={socks5} onChange={setSocks5} />
                </label>
              </div>
              <div className="proxy-serve-controls">
                <label className="proxy-serve-field">
                  <span>HTTP 端口（0 使用默认）</span>
                  <InputNumber precision={0} min={0} max={65535} value={httpPort} onChange={(value) => setHttpPort(Number(value) || 0)} />
                </label>
                <label className="proxy-serve-field">
                  <span>SOCKS5 端口（0 使用默认）</span>
                  <InputNumber precision={0} min={0} max={65535} value={socksPort} onChange={(value) => setSocksPort(Number(value) || 0)} />
                </label>
                <label className="proxy-serve-field proxy-serve-switch">
                  <span>匿名入口（无需 aih:password）</span>
                  <Switch checked={anonymous} onChange={setAnonymous} />
                </label>
              </div>
              {peerMode ? (
                <div className="proxy-serve-controls">
                  <label className="proxy-serve-field">
                    <span>远端 aih 路径（可选）</span>
                    <Input
                      style={{ width: 420, maxWidth: '100%' }}
                      value={peerAih}
                      placeholder="留空自动探测（Windows 可填 C:\\Users\\...\\aih-go.exe）"
                      onChange={(event) => setPeerAih(event.target.value)}
                    />
                  </label>
                </div>
              ) : null}
              {peerMode ? (
                <InlineNote
                  tone="info"
                  description="无跳板的 SSH 直连报告 direct-p2p；带 --peer-via 或连接记录含 egressConnectionId 报告 peer-relay。Tailscale/WireGuard 只是其他传输实现，不是直连 P2P 的定义。"
                >
                  远端运行它自己的 aih proxy serve，远端 Management Key 不出对端。
                </InlineNote>
              ) : null}
              {portConflict ? <InlineNote tone="warning">HTTP 和 SOCKS5 不能使用同一端口。</InlineNote> : null}
              <Space>
                <Button
                  type="primary"
                  icon={<PlayCircleOutlined />}
                  loading={busy === 'start'}
                  disabled={Boolean(busy || startProblem || portConflict || loading || service?.loaded || !view || (remoteMode && !view.cliAvailable) || (peerMode && !peer) || (fabricMode && !fabricPeer))}
                  onClick={() => void start()}
                >
                  启动入口
                </Button>
              </Space>
            </>
          )}
        </Space>
      </Card>

      <Card
        size="small"
        title={
          <Space>
            <DeploymentUnitOutlined />
            <strong>应用代理启动</strong>
          </Space>
        }
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Typography.Text type="secondary">
            快捷启动不修改已记住的网络设置。带代理启动使用上方正在运行的入口，环境变量方式是否生效取决于应用。
          </Typography.Text>
          <Space wrap>
            <Select
              showSearch
              style={{ minWidth: 320, maxWidth: '100%' }}
              placeholder="选择本机应用（可搜索名称或别名）"
              value={appID || undefined}
              optionFilterProp="label"
              options={apps.map((app) => ({
                value: app.id,
                label: `${app.name}（${app.kind} · 代理: ${app.proxyLabel}）`
              }))}
              onChange={setAppID}
              popupMatchSelectWidth={false}
            />
            <Button disabled={!selectedApp || Boolean(appBusy || busy)} loading={appBusy === 'plain'} onClick={() => void launchApp(false)}>
              普通启动
            </Button>
            <Button
              type="primary"
              disabled={!selectedApp || Boolean(appBusy || busy || appProblem)}
              loading={appBusy === 'proxy'}
              onClick={() => void launchApp(true)}
            >
              带代理启动
            </Button>
            {appProblem ? <Typography.Text type="secondary">{appProblem}</Typography.Text> : null}
          </Space>
        </Space>
      </Card>

      <Card
        size="small"
        title={
          <Space>
            <CloudServerOutlined />
            <strong>常驻服务</strong>
          </Space>
        }
        extra={
          <Tag bordered={false} color={service?.installed ? (service.loaded ? 'success' : 'warning') : 'default'}>
            {service?.installed ? (service.loaded ? '已加载' : '已安装未加载') : '未安装'}
          </Tag>
        }
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Typography.Text type="secondary">
            安装为 launchd / systemd --user / Windows 登录任务，登录后自动运行
            <code> aih proxy serve</code>；不会修改系统代理或创建 TUN。
          </Typography.Text>
          {remoteMode ? (
            <InlineNote tone="info">
              常驻服务只使用本机 Server 来源；SSH / Fabric 对等入口需要手动启动，不写入登录任务。
            </InlineNote>
          ) : null}
          {serviceError ? <InlineNote tone="error">常驻服务状态读取或操作失败：{serviceError}</InlineNote> : null}
          {service?.installed ? (
            <div className="proxy-serve-meta">
              <span>
                选择器：<code>{service.selector || '未记录'}</code>
              </span>
              <span>SOCKS5：{service.noSocks ? '关闭' : '开启'}</span>
              {service.pid ? <span>PID：{service.pid}</span> : null}
              {service.log ? (
                <span>
                  日志：<code>{service.log}</code>
                </span>
              ) : null}
            </div>
          ) : null}
          <div className="proxy-serve-controls">
            <label className="proxy-serve-field">
              <span>常驻出口选择器</span>
              <Select
                style={{ minWidth: 320, maxWidth: '100%' }}
                value={serviceOptions.selector || undefined}
                options={candidates.options} showSearch optionFilterProp="label"
                onChange={(value) => setServiceDraft({ ...serviceOptions, selector: value })}
                popupMatchSelectWidth={false}
                disabled={remoteMode}
              />
            </label>
            <label className="proxy-serve-field proxy-serve-switch">
              <span>同时提供 SOCKS5</span>
              <Switch checked={serviceOptions.socks5} disabled={remoteMode} onChange={(value) => setServiceDraft({ ...serviceOptions, socks5: value })} />
            </label>
          </div>
          {serviceProblem && (running || serviceProblem !== startProblem) ? <InlineNote tone="warning">常驻出口：{serviceProblem}</InlineNote> : null}
          <Space>
            <Button
              type="primary"
              icon={<CloudServerOutlined />}
              loading={busy === 'service-install'}
              disabled={Boolean(busy || loading || running || !service || serviceProblem || remoteMode || !view?.cliAvailable)}
              onClick={() => void installService()}
            >
              {service?.installed ? '更新常驻配置' : '安装常驻服务'}
            </Button>
            {service?.installed ? (
              <Button
                danger
                icon={<StopOutlined />}
                loading={busy === 'service-uninstall'}
                disabled={Boolean(busy || loading)}
                onClick={() => void uninstallService()}
              >
                移除常驻服务
              </Button>
            ) : null}
            <Button
              icon={<ReloadOutlined />}
              loading={busy === 'service-refresh'}
              disabled={Boolean(busy || loading)}
              onClick={() => void refreshService()}
            >
              刷新状态
            </Button>
          </Space>
          {service?.installed && running ? (
            <InlineNote tone="warning">
              常驻服务与页面上的「入口会话」会争用租约和端口，请只保留其中一种运行方式。
            </InlineNote>
          ) : null}
        </Space>
      </Card>

      {commandSelector ? (
        <Card size="small" title="系统网络预检">
          <Space direction="vertical" size={8} style={{ width: '100%' }}>
            <Typography.Text type="secondary">
              在 Server 主机终端运行，不会修改系统。如果已有 VPN、TUN 或系统代理，请先核对路由和代理归属，避免重复接管。
            </Typography.Text>
            {[['Windows 系统代理', systemCommand], ['macOS 系统代理', `${systemCommand} --system-service "Wi-Fi"`], ['TUN', tunCommand]].map(([title, command]) => (
              <div className="proxy-serve-command" key={title}>
                <span>{title}</span>
                <Typography.Text code copyable={{ text: command }}>{command}</Typography.Text>
              </div>
            ))}
            <Typography.Text type="secondary">
              macOS 请替换为实际网络服务名。TUN 的 DNS 直连，HTTP 上游不承载其他 UDP。预检成功不代表已接管。
            </Typography.Text>
          </Space>
        </Card>
      ) : null}
    </section>
  );
}

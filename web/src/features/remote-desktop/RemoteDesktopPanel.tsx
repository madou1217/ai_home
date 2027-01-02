import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { history } from '@umijs/max';
import { useActiveDeviceScope, useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { Card, Input, Modal, Segmented, Select, Space, Switch, Tag, Typography, message } from 'antd';
import {
  ApiOutlined,
  CheckCircleOutlined,
  CopyOutlined,
  DesktopOutlined,
  DisconnectOutlined,
  ExportOutlined,
  EyeInvisibleOutlined,
  EyeOutlined,
  FullscreenOutlined,
  KeyOutlined,
  LinkOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  PoweroffOutlined,
  RadarChartOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  SyncOutlined,
  VideoCameraOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import HudSkeleton from '@/components/ui/HudSkeleton';
import { writeToolkitPanel } from '@/pages/toolkit-url-state';
import {
  createRemoteDesktopAPI,
  type MultipathMode,
  type RemoteDesktopHostCredentials,
  type RemoteDesktopLaneSnapshot,
  type RemoteDesktopRelayView,
  type RemoteDesktopStatusResponse
} from './remote-desktop-api';
import { useDesktopHosts } from './use-desktop-hosts';
import './RemoteDesktopPanel.css';

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB'];
  let idx = 0;
  let value = bytes;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return `${value >= 100 || idx === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[idx]}`;
}

function transportLabel(path?: string): string {
  switch (path) {
    case 'lan-direct':
      return 'LAN 直连 QUIC';
    case 'tailscale-quic':
      return 'Tailscale QUIC';
    case 'quic-p2p-ipv6':
      return 'IPv6 直连 QUIC';
    case 'quic-p2p-stun':
      return 'IPv4 直连 QUIC';
    case 'tcp-mux-direct':
      return '直连 TCP-MUX';
    case 'relay-ws':
      return '云中继';
    default:
      return path || '未连接';
  }
}

function laneRoleTag(lane: RemoteDesktopLaneSnapshot) {
  if (lane.state !== 'healthy') {
    return <Tag bordered={false} color="warning">降级</Tag>;
  }
  switch (lane.role) {
    case 'primary':
      return <Tag bordered={false} color="success">主路</Tag>;
    case 'bonding':
      return <Tag bordered={false} color="processing">聚合中</Tag>;
    default:
      return <Tag bordered={false}>热备</Tag>;
  }
}

function extractApiError(err: unknown, fallback: string): string {
  if (err && typeof err === 'object') {
    const e = err as { response?: { data?: { error?: { message?: string } } }; message?: string };
    const serverMsg = e.response?.data?.error?.message;
    if (serverMsg && serverMsg.trim()) return serverMsg.trim();
    if (e.message && e.message.trim()) return e.message.trim();
  }
  return fallback;
}

export default function RemoteDesktopPanel() {
  const scope = useActiveDeviceScope();
  return <RemoteDesktopWorkspace key={scope} />;
}

function RemoteDesktopWorkspace() {
  const { target, isCurrent } = useDeviceOperationScope();
  const remoteDesktopAPI = useMemo(() => createRemoteDesktopAPI(target), [target]);
  const [data, setData] = useState<RemoteDesktopStatusResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const hosts = useDesktopHosts(remoteDesktopAPI, data?.bridge);
  const { hostId } = hosts;
  const connectionRevision = useRef(0);
  const statusRevision = useRef(0);
  const [connectionAction, setConnectionAction] = useState<'connect' | 'disconnect' | null>(null);
  const [clientBusy, setClientBusy] = useState(false);
  const [bitrateKbps, setBitrateKbps] = useState(1500);
  const [pin, setPin] = useState('');
  const [pinName, setPinName] = useState('AI Home Mac');
  const [submittingPin, setSubmittingPin] = useState(false);
  const [applyingPreset, setApplyingPreset] = useState(false);
  const [credentials, setCredentials] = useState<{ hostId: string; value: RemoteDesktopHostCredentials } | null>(null);
  const creds = credentials?.hostId === hostId ? credentials.value : null;
  const [credsLoading, setCredsLoading] = useState(false);
  const [credsError, setCredsError] = useState('');
  const [maskPassword, setMaskPassword] = useState(true);

  const [mpSaving, setMpSaving] = useState(false);
  const [probingRelays, setProbingRelays] = useState(false);
  const [probedRelays, setProbedRelays] = useState<Record<string, RemoteDesktopRelayView>>({});
  const [relayModalOpen, setRelayModalOpen] = useState(false);
  const [newRelayName, setNewRelayName] = useState('');
  const [newRelayUrl, setNewRelayUrl] = useState('');
  const [newRelaySecret, setNewRelaySecret] = useState('');

  const loadStatus = useCallback(async (silent = false) => {
    const revision = ++statusRevision.current;
    const connection = connectionRevision.current;
    const current = () => revision === statusRevision.current && connection === connectionRevision.current && isCurrent();
    if (!silent) setLoading(true);
    try {
      const next = await remoteDesktopAPI.getStatus();
      if (current()) setData(next);
    } catch (err) {
      if (!current()) return;
      if (!silent) {
        message.error(extractApiError(err, '读取远程桌面状态失败'));
      }
    } finally {
      if (!silent) setLoading(false);
    }
  }, [remoteDesktopAPI, isCurrent]);

  useEffect(() => {
    // Start the next poll after completion: a slow remote read must not be
    // continually superseded before the first usable bridge status arrives.
    let stopped = false;
    let timer: number | undefined;
    const poll = async (silent: boolean) => {
      await loadStatus(silent);
      if (!stopped && isCurrent()) timer = window.setTimeout(() => void poll(true), 3500);
    };
    void poll(false);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [isCurrent, loadStatus]);

  const credentialsRevision = useRef(0);
  const loadCredentials = useCallback(async (refresh = false) => {
    if (!hostId) return;
    const revision = ++credentialsRevision.current;
    setCredsLoading(true);
    setCredsError('');
    try {
      const next = await remoteDesktopAPI.getCredentials(hostId, refresh);
      if (revision === credentialsRevision.current) setCredentials({ hostId, value: next });
    } catch (err) {
      if (revision !== credentialsRevision.current || !isCurrent()) return;
      setCredsError(extractApiError(err, '暂未能读取远端 Apollo 凭据（串流高负载期可稍后重试）'));
    } finally {
      if (revision === credentialsRevision.current) setCredsLoading(false);
    }
  }, [hostId, isCurrent, remoteDesktopAPI]);

  useEffect(() => {
    setCredentials(null);
    setCredsLoading(false);
    setCredsError('');
    setMaskPassword(true);
    setPin('');
    void loadCredentials();
    return () => { credentialsRevision.current += 1; };
  }, [loadCredentials]);

  const bridge = data?.bridge;
  const connected = bridge?.state === 'connected';
  const disconnecting = connectionAction === 'disconnect';
  const connectionPending = connectionAction === 'connect' || bridge?.state === 'connecting';
  const local = data?.local;
  const clientRunning = !!local?.clientRunning;
  const captureSession = (connected ? bridge?.remoteHostInfo : local)?.captureSession;
  const multipath = data?.multipath;
  const activeMode: MultipathMode = bridge?.multipathMode || multipath?.mode || 'auto';
  const lanes = bridge?.lanes || [];

  const copyText = async (val: string, label: string) => {
    try {
      await navigator.clipboard.writeText(val);
      message.success(`已复制${label}`);
    } catch {
      message.info(`${label}：${val}`);
    }
  };

  // A late connect receipt must not undo a newer disconnect or launch a
  // client on a different device. Only the latest action owns the busy state.
  const changeConnection = async (action: 'connect' | 'disconnect', announce = true) => {
    if (!isCurrent() || (action === 'connect' && (!hostId || !bridge))) return;
    const revision = ++connectionRevision.current;
    const current = () => revision === connectionRevision.current && isCurrent();
    setConnectionAction(action);
    try {
      if (action === 'disconnect') {
        const res = await remoteDesktopAPI.disconnect();
        if (!current()) return;
        if (!res.ok || res.bridge?.state !== 'disconnected') throw new Error('未能确认断开，请刷新状态核对。');
        message.success(connectionPending ? '已取消建立远程桌面连接' : '远程桌面通道已断开');
      } else {
        const res = await remoteDesktopAPI.connect(hostId, bridge?.connectRevision);
        if (!current()) return;
        if (res.canceled) {
          message.info('已取消建立远程桌面连接');
          return;
        }
        if (announce) message.success('远程桌面已连接');
      }
      return revision;
    } catch (err) {
      if (current()) message.error(extractApiError(err, action === 'connect' ? '建立远程桌面连接失败' : '断开通道失败'));
      return;
    } finally {
      if (current()) {
        await loadStatus(true);
        if (current()) setConnectionAction(null);
      }
    }
  };

  const handleLaunch = async (appName?: string) => {
    if (!hostId || connectionPending || disconnecting) return;
    setClientBusy(true);
    try {
      // Establish the bridge through the same receipt path. The launch itself
      // must never reconnect after a cancellation or a lost connection.
      if (!connected) {
        const revision = await changeConnection('connect', false);
        if (connectionRevision.current !== revision || !isCurrent()) return;
      }
      const revision = connectionRevision.current;
      const res = await remoteDesktopAPI.launchMoonlight({
        hostId,
        appName,
        bitrateKbps,
        autoConnect: false
      });
      if (!isCurrent() || connectionRevision.current !== revision) return;
      if (res.canceled) {
        message.info('已取消建立远程桌面连接');
      } else {
        message.success(appName ? `已通过远程桌面插件启动 Moonlight (${appName})` : '已通过远程桌面插件打开 Moonlight（请连接 127.0.0.1）');
      }
      window.setTimeout(() => { if (isCurrent()) void loadStatus(true); }, 600);
    } catch (err) {
      if (!isCurrent()) return;
      message.error(extractApiError(err, '启动 Moonlight 失败'));
    } finally {
      setClientBusy(false);
    }
  };

  const handleStopMoonlight = async () => {
    setClientBusy(true);
    try {
      await remoteDesktopAPI.stopMoonlight();
      message.success('已关闭 Moonlight 客户端');
      await loadStatus(true);
    } catch (err) {
      if (!isCurrent()) return;
      message.error(extractApiError(err, '关闭 Moonlight 失败'));
    } finally {
      setClientBusy(false);
    }
  };

  const handleModeChange = async (nextMode: MultipathMode) => {
    setMpSaving(true);
    try {
      await remoteDesktopAPI.updateMultipath({ mode: nextMode });
      message.success(
        nextMode === 'aggregate'
          ? '已选择独立出口聚合；只有验证了不同物理出口才会分片'
          : nextMode === 'redundant'
            ? '已选择独立出口冗余；同一出口的多个端口不会重复发送'
            : '已切换为自动优选（主路传输，其他连接备用）'
      );
      await loadStatus(true);
    } catch (err) {
      if (!isCurrent()) return;
      message.error(extractApiError(err, '切换聚合策略失败'));
    } finally {
      setMpSaving(false);
    }
  };

  const handleProbeRelays = async () => {
    setProbingRelays(true);
    try {
      const res = await remoteDesktopAPI.probeRelays();
      const map: Record<string, RemoteDesktopRelayView> = {};
      for (const item of res.relays || []) {
        map[item.id] = item;
      }
      setProbedRelays(map);
      message.success('中继节点探测完成');
    } catch (err) {
      if (!isCurrent()) return;
      message.error(extractApiError(err, '探测中继节点失败'));
    } finally {
      setProbingRelays(false);
    }
  };

  const handleToggleRelay = async (relayId: string, enabled: boolean) => {
    const list = (multipath?.relays || []).map((r) => ({
      id: r.id,
      name: r.name,
      url: r.url,
      fallbackUrl: r.fallbackUrl,
      enabled: r.id === relayId ? enabled : r.enabled,
      lanes: r.lanes,
      insecureSkipVerify: r.insecureSkipVerify
    }));
    setMpSaving(true);
    try {
      await remoteDesktopAPI.updateMultipath({ relays: list });
      message.success(enabled ? '已启用该中继节点（重连通道后生效）' : '已停用该中继节点');
      await loadStatus(true);
    } catch (err) {
      if (!isCurrent()) return;
      message.error(extractApiError(err, '更新中继节点失败'));
    } finally {
      setMpSaving(false);
    }
  };

  const handleAddRelay = async () => {
    if (!newRelayUrl.trim()) {
      message.warning('请填写中继服务地址（如 https://39.104.59.31/_aih_mp_relay）');
      return;
    }
    const existing = (multipath?.relays || []).map((r) => ({
      id: r.id,
      name: r.name,
      url: r.url,
      fallbackUrl: r.fallbackUrl,
      enabled: r.enabled,
      lanes: r.lanes,
      insecureSkipVerify: r.insecureSkipVerify
    }));
    existing.push({
      id: `relay-${Date.now().toString(36)}`,
      name: newRelayName.trim() || newRelayUrl.trim(),
      url: newRelayUrl.trim(),
      fallbackUrl: '',
      secret: newRelaySecret.trim(),
      enabled: true,
      lanes: 1,
      insecureSkipVerify: true
    } as typeof existing[number] & { secret?: string });

    setMpSaving(true);
    try {
      await remoteDesktopAPI.updateMultipath({ relays: existing });
      message.success('已保存备用中继节点（重连后生效）');
      setRelayModalOpen(false);
      setNewRelayName('');
      setNewRelayUrl('');
      setNewRelaySecret('');
      await loadStatus(true);
    } catch (err) {
      if (!isCurrent()) return;
      message.error(extractApiError(err, '保存中继节点失败'));
    } finally {
      setMpSaving(false);
    }
  };

  const handleSubmitPin = async () => {
    if (!hostId) return;
    const cleaned = pin.trim();
    if (!/^\d{4}$/.test(cleaned)) {
      message.warning('请输入 Moonlight 弹窗显示的 4 位数字 PIN');
      return;
    }
    setSubmittingPin(true);
    try {
      await remoteDesktopAPI.submitPairPin({
        hostId,
        pin: cleaned,
        name: pinName.trim() || 'AI Home Mac'
      });
      message.success('配对 PIN 已直接提交至远端 Apollo / Sunshine');
      setPin('');
      await loadStatus(true);
    } catch (err) {
      if (!isCurrent()) return;
      message.error(extractApiError(err, '提交配对 PIN 失败'));
    } finally {
      setSubmittingPin(false);
    }
  };

  const handleApplyPreset = async (label: string, config: Record<string, unknown>) => {
    if (!hostId) {
      message.warning('请先选择目标远端主机');
      return;
    }
    setApplyingPreset(true);
    try {
      await remoteDesktopAPI.applyPreset({ hostId, config });
      message.success(`已向远端宿主应用：${label}`);
    } catch (err) {
      if (!isCurrent()) return;
      message.error(extractApiError(err, '应用远端宿主预设失败'));
    } finally {
      setApplyingPreset(false);
    }
  };

  const openCertManager = () => {
    if (window.location.pathname.endsWith('/toolkit')) {
      writeToolkitPanel('cert-manager');
      window.dispatchEvent(new PopStateEvent('popstate'));
      return;
    }
    history.push('/plugins?plugin=aih.cert-manager');
  };

  return (
    <section className="toolkit-page toolkit-domain-panel remote-desktop-panel" aria-labelledby="toolkit-remote-desktop">
      <header className="toolkit-panel-header">
        <div>
          <div className="toolkit-panel-kicker">REMOTE DESKTOP · APOLLO / MOONLIGHT</div>
          <h2 id="toolkit-remote-desktop">远程桌面</h2>
          <Typography.Text type="secondary">
            选择要连接的电脑，系统会自动选择可用的连接方式。
          </Typography.Text>
        </div>
        <Space size={6} className="remote-desktop-header-actions">
          {!local ? (
            <Tag bordered={false}>正在读取客户端状态</Tag>
          ) : local.clientInstalled ? (
            clientRunning ? (
              <Tag bordered={false} color="success">Moonlight 运行中</Tag>
            ) : (
              <Tag bordered={false} color="processing">本机 Moonlight 已就绪</Tag>
            )
          ) : (
            <Tag bordered={false} color="warning">本机未装 Moonlight</Tag>
          )}
          <Button icon={<ReloadOutlined />} loading={loading || hosts.loading} onClick={() => { void hosts.refresh(); void loadStatus(false); }}>
            刷新
          </Button>
        </Space>
      </header>

      {bridge?.autoReconnect && !connected ? (
        <InlineNote tone="warning">
          <Space size={6}>
            <SyncOutlined spin={connectionPending} />
            <span>
              自动重连中
              {bridge.reconnectAttempt ? `（第 ${bridge.reconnectAttempt} 次）` : ''}
              {bridge.nextReconnectInMs ? `，约 ${Math.max(1, Math.round(bridge.nextReconnectInMs / 1000))} 秒后重试` : ''}
            </span>
          </Space>
        </InlineNote>
      ) : null}

      {bridge?.lastError && !connected ? (
        <InlineNote tone="error">最近连接异常：{bridge.lastError}</InlineNote>
      ) : null}

      {loading && !local && hosts.loading && hosts.options.length === 0 ? (
        <HudSkeleton variant="cards" count={4} columns={2} label="正在读取远程桌面状态" />
      ) : (
      <>
      <Card
        size="small"
        title={
          <Space>
            <DesktopOutlined />
            <strong>连接与插件启动</strong>
          </Space>
        }
        extra={
          <Tag
            bordered={false}
            color={connected ? 'success' : 'default'}
            icon={connected ? <CheckCircleOutlined /> : <DisconnectOutlined />}
          >
            {connected ? '已连接' : connectionPending ? '连接中' : '未连接'}
          </Tag>
        }
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <div className="remote-desktop-controls">
            <div className="remote-desktop-selectors">
              <label className="remote-desktop-field remote-desktop-field--host">
                <span>目标远端主机</span>
                <Select
                  aria-label="目标远端主机"
                  placeholder={hosts.loading ? '正在查找远端主机…' : hosts.options.length ? '选择已配对的电脑' : '未找到可用主机，请刷新'}
                  loading={hosts.loading}
                  disabled={connected || connectionPending || disconnecting || clientBusy || applyingPreset || submittingPin}
                  value={hostId || undefined}
                  onChange={hosts.select}
                  options={hosts.options}
                  notFoundContent={hosts.loading ? '正在查找…' : '未找到安装了 Apollo 或 Sunshine 的远端主机'}
                />
                {hosts.error ? <Typography.Text type="warning" role="status">{hosts.error}</Typography.Text> : null}
              </label>

              <label className="remote-desktop-field">
                <span>串流画质预设</span>
                <Select
                  aria-label="桌面串流码率"
                  value={bitrateKbps}
                  onChange={setBitrateKbps}
                  options={[
                    { value: 1500, label: '1.5 Mbps · 720p / 30 fps' },
                    { value: 2000, label: '2 Mbps · 720p / 30 fps' },
                    { value: 5000, label: '5 Mbps · 1080p / 60 fps' },
                    { value: 10000, label: '10 Mbps · 1080p / 60 fps' }
                  ]}
                />
              </label>
            </div>

            <div className="remote-desktop-action-bar">
              {connectionPending ? (
                <Button
                  danger
                  icon={<DisconnectOutlined />}
                  loading={disconnecting}
                  disabled={!bridge?.connectRevision && bridge?.state !== 'connecting'}
                  onClick={() => void changeConnection('disconnect')}
                >
                  取消连接
                </Button>
              ) : !connected ? (
                <Button
                  type="primary"
                  icon={<LinkOutlined />}
                  title={!hostId ? '请先选择目标远端主机' : undefined}
                  disabled={!hostId || !bridge || disconnecting || clientBusy}
                  onClick={() => void changeConnection('connect')}
                >
                  建立远程桌面连接
                </Button>
              ) : (
                <Button
                  danger
                  icon={<DisconnectOutlined />}
                  loading={disconnecting}
                  onClick={() => void changeConnection('disconnect')}
                >
                  断开连接
                </Button>
              )}

              {clientRunning ? (
                <Button
                  danger
                  icon={<PoweroffOutlined />}
                  loading={clientBusy}
                  onClick={() => void handleStopMoonlight()}
                >
                  关闭 Moonlight
                </Button>
              ) : (
                <Button
                  icon={<PlayCircleOutlined />}
                  loading={clientBusy}
                  disabled={!hostId || !bridge || !local?.clientInstalled || connectionPending || disconnecting}
                  onClick={() => void handleLaunch()}
                >
                  启动 Moonlight
                </Button>
              )}

              <Button
                icon={<DesktopOutlined />}
                loading={clientBusy}
                disabled={!hostId || !local?.clientInstalled || !connected || connectionPending || disconnecting}
                onClick={() => void handleLaunch('Desktop')}
              >
                直连桌面 (Desktop)
              </Button>
              {connected ? (
                <Button
                  icon={<SettingOutlined />}
                  onClick={() => window.open(creds?.webUrl || 'https://127.0.0.1:47990', '_blank', 'noopener,noreferrer')}
                >
                  Apollo 后台
                </Button>
              ) : null}
            </div>
          </div>

          <div className="remote-desktop-metrics">
            <div className={`remote-desktop-metric${connected ? ' remote-desktop-metric--active' : ''}`}>
              <span className="remote-desktop-metric-label">当前主路 / 传输路径数</span>
              <span className="remote-desktop-metric-value">
                {connected ? `${transportLabel(bridge?.transportPath)}（${bridge?.activeLanes || lanes.length} 条路径）` : '尚未建立'}
              </span>
              <span className="remote-desktop-metric-sub">
                {connected ? bridge?.remotePeerAddr || '-' : '优选直连，备用 Tailscale 和云中继'}
              </span>
            </div>

            <div className={`remote-desktop-metric${connected ? ' remote-desktop-metric--active' : ''}`}>
              <span className="remote-desktop-metric-label">最优链路延迟 (EWMA RTT)</span>
              <span className="remote-desktop-metric-value">
                {connected && bridge?.rttMs ? `${bridge.rttMs} ms` : '--'}
              </span>
              <span className="remote-desktop-metric-sub">
                {data?.bridgeHealthy
                  ? `远端 ${data.bridgeHostName || bridge?.remoteHostInfo?.hostName || 'Host'} 已响应 /serverinfo`
                  : '定期探测连接健康状态'}
              </span>
            </div>

            <div className="remote-desktop-metric">
              <span className="remote-desktop-metric-label">UDP 数据报</span>
              <span className="remote-desktop-metric-value">
                收 {bridge?.datagramsRecv ?? 0} / 发 {bridge?.datagramsSent ?? 0}
              </span>
              <span className="remote-desktop-metric-sub">
                累计 {formatBytes(bridge?.rxBytes ?? 0)} ↓ · {formatBytes(bridge?.txBytes ?? 0)} ↑ · 丢包 {bridge?.datagramsDropped ?? 0}
              </span>
            </div>

            <div className="remote-desktop-metric">
              <span className="remote-desktop-metric-label">Moonlight 本地接入地址</span>
              <span className="remote-desktop-metric-value">
                <code>{bridge?.localEndpoint || '127.0.0.1'}</code>
                <Button
                  size="small"
                  type="text"
                  icon={<CopyOutlined />}
                  onClick={() => void copyText(bridge?.localEndpoint || '127.0.0.1', '主机地址 127.0.0.1')}
                />
              </span>
              <span className="remote-desktop-metric-sub">
                Moonlight 通过本机回环地址接入远端宿主
              </span>
            </div>
          </div>
        </Space>
      </Card>

      {captureSession && captureSession.state !== 'same-session' ? (
        <Typography.Text type="warning" role="status">
          {captureSession.detail || '采集会话待核对'}（采集会话 {captureSession.hostSessionId}，AIH 会话 {captureSession.serverSessionId}）
        </Typography.Text>
      ) : null}

      {/* Multipath Bonding & Relay Acceleration Card */}
      <Card
        size="small"
        title={
          <Space>
            <ApiOutlined />
            <strong>传输连接与独立出口</strong>
          </Space>
        }
        extra={
          <Space size={8} wrap>
            <Segmented
              size="small"
              disabled={mpSaving}
              value={activeMode}
              onChange={(v) => void handleModeChange(v as MultipathMode)}
              options={[
                { label: '自动优选', value: 'auto' },
                { label: '独立出口聚合', value: 'aggregate' },
                { label: '独立出口冗余', value: 'redundant' }
              ]}
            />
            <Button size="small" icon={<RadarChartOutlined />} loading={probingRelays} onClick={() => void handleProbeRelays()}>
              探测中继
            </Button>
            <Button size="small" icon={<PlusOutlined />} onClick={() => setRelayModalOpen(true)}>
              添加中继
            </Button>
          </Space>
        }
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Typography.Text type="secondary">
            已绑定物理网卡：{bridge?.physicalInterfaces ?? 0} · {bridge?.aggregationActive ? '独立出口分片中' : '当前未启用带宽叠加'}。多个端口不会增加宽带总容量。
          </Typography.Text>
          {lanes.length > 0 ? (
            <div className="remote-desktop-lane-list">
              {lanes.map((lane) => (
                <div key={lane.id} className="remote-desktop-lane-item">
                  <div className="remote-desktop-lane-main">
                    <Space size={6} wrap>
                      <span className="remote-desktop-row-title">{lane.label || lane.id}</span>
                      {laneRoleTag(lane)}
                      <Tag bordered={false}>{transportLabel(lane.kind)}</Tag>
                    </Space>
                    <span className="remote-desktop-mono">
                      {lane.id} · {lane.remoteAddr || lane.family}{lane.localInterface ? ` · 网卡 ${lane.localInterface}` : ' · 物理出口未验证'}
                    </span>
                  </div>
                  <div className="remote-desktop-lane-stats">
                    <span>RTT {lane.rttMs} ms{lane.jitterMs > 0 ? ` (±${lane.jitterMs})` : ''}</span>
                    <span>UDP {lane.datagramsRecv}↓ / {lane.datagramsSent}↑</span>
                    <span>{formatBytes(lane.rxBytes)}↓ / {formatBytes(lane.txBytes)}↑</span>
                  </div>
                </div>
              ))}
            </div>
          ) : (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              建立连接后显示各传输连接、绑定网卡和实际流量。同一 IP 的不同端口及同一网卡的 IPv4 / IPv6 共用带宽。
            </Typography.Text>
          )}

          {(multipath?.relays?.length ?? 0) > 0 ? (
            <div className="remote-desktop-lane-list">
              {(multipath?.relays || []).map((relay) => {
                const probe = probedRelays[relay.id];
                return (
                  <div key={relay.id} className="remote-desktop-row">
                    <div className="remote-desktop-row-heading">
                      <Space size={6} wrap>
                        <span className="remote-desktop-row-title">{relay.name}</span>
                        <Tag bordered={false} color="processing">每节点 1 个连接</Tag>
                        {probe ? (
                          probe.online ? (
                            <Tag bordered={false} color="success">在线 · {probe.rttMs} ms</Tag>
                          ) : (
                            <Tag bordered={false} color="error">离线 ({probe.error || '不可达'})</Tag>
                          )
                        ) : null}
                      </Space>
                      <span className="remote-desktop-mono">{relay.url}</span>
                    </div>
                    <Switch
                      size="small"
                      checked={relay.enabled}
                      loading={mpSaving}
                      onChange={(checked) => void handleToggleRelay(relay.id, checked)}
                    />
                  </div>
                );
              })}
            </div>
          ) : null}
        </Space>
      </Card>

      <Card
        size="small"
        title={
          <Space>
            <KeyOutlined />
            <strong>配对、后台凭据与办公预设</strong>
          </Space>
        }
        extra={
          <Button size="small" icon={<SafetyCertificateOutlined />} onClick={openCertManager}>
            证书管理
          </Button>
        }
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          {/* PIN Pairing */}
          <div className="remote-desktop-row">
            <div className="remote-desktop-row-heading">
              <div className="remote-desktop-row-title">免登远端 PIN 配对</div>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                在 Moonlight 添加 127.0.0.1 后，把弹窗里的 4 位 PIN 直接提交到远端 Apollo
              </Typography.Text>
            </div>
            <Space size={8} wrap>
              <Input
                style={{ width: 110 }}
                maxLength={4}
                inputMode="numeric"
                aria-label="4 位配对 PIN"
                placeholder="4 位 PIN"
                value={pin}
                onChange={(e) => setPin(e.target.value.replace(/\D/g, '').slice(0, 4))}
                onPressEnter={() => void handleSubmitPin()}
              />
              <Input
                style={{ width: 140 }}
                aria-label="配对设备名称"
                placeholder="设备名"
                value={pinName}
                onChange={(e) => setPinName(e.target.value)}
              />
              <Button type="primary" icon={<KeyOutlined />} disabled={!hostId} loading={submittingPin} onClick={() => void handleSubmitPin()}>
                提交配对
              </Button>
            </Space>
          </div>

          {/* Visible Apollo WebUI Credentials */}
          <div className="remote-desktop-row">
            <Space size={8} wrap>
              <span className="remote-desktop-row-title">远端 Apollo 后台账号密码</span>
              {creds ? (
                <>
                  <span className="remote-desktop-cred-chip">
                    <span>账号</span>
                    <strong>{creds.username}</strong>
                    <Button
                      size="small"
                      type="text"
                      icon={<CopyOutlined />}
                      onClick={() => void copyText(creds.username, 'Apollo 账号')}
                    />
                  </span>
                  <span className="remote-desktop-cred-chip">
                    <span>密码</span>
                    <strong>{maskPassword ? '••••••••••••••••' : creds.password}</strong>
                    <Button
                      size="small"
                      type="text"
                      icon={maskPassword ? <EyeOutlined /> : <EyeInvisibleOutlined />}
                      onClick={() => setMaskPassword((v) => !v)}
                    />
                    <Button
                      size="small"
                      type="text"
                      icon={<CopyOutlined />}
                      onClick={() => void copyText(creds.password, 'Apollo 密码')}
                    />
                  </span>
                </>
              ) : credsLoading ? (
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  正在读取远端 Apollo 凭据…
                </Typography.Text>
              ) : (
                <Typography.Text type="warning" style={{ fontSize: 12 }}>
                  {hostId ? credsError || '尚未获取到远端凭据' : '选择远端主机后可查看凭据'}
                </Typography.Text>
              )}
            </Space>
            <Space size={6} wrap>
              <Button
                size="small"
                icon={<ReloadOutlined />}
                loading={credsLoading}
                disabled={!hostId}
                onClick={() => void loadCredentials(true)}
              >
                刷新凭据
              </Button>
              {connected ? (
                <Button
                  size="small"
                  icon={<ExportOutlined />}
                  onClick={() => window.open(creds?.webUrl || 'https://127.0.0.1:47990', '_blank', 'noopener,noreferrer')}
                >
                  打开后台
                </Button>
              ) : null}
            </Space>
          </div>

          {/* Office Presets */}
          <div className="remote-desktop-row">
            <div className="remote-desktop-row-heading">
              <div className="remote-desktop-row-title">远端宿主快捷办公预设</div>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                Apollo RTX 硬件编码 · 自适应虚拟屏（保留已部署的 TLS 证书与现有配置）
              </Typography.Text>
            </div>
            <Space size={8} wrap>
              <Button
                icon={<VideoCameraOutlined />}
                disabled={!hostId}
                loading={applyingPreset}
                onClick={() =>
                  void handleApplyPreset('HEVC 4:4:4 办公高清晰度', {
                    hevc_mode: 3,
                    nvenc_preset: 1,
                    min_threads: 2
                  })
                }
              >
                HEVC 4:4:4 清晰编码
              </Button>
              <Button
                icon={<FullscreenOutlined />}
                disabled={!hostId}
                loading={applyingPreset}
                onClick={() =>
                  void handleApplyPreset('无头虚拟屏优先', {
                    headless_mode: 'enabled'
                  })
                }
              >
                开启虚拟屏模式
              </Button>
            </Space>
          </div>
        </Space>
      </Card>

      {(data?.hostSessions?.length ?? 0) > 0 ? (
        <Card size="small" title={<strong>本机作为被控端的活跃接入</strong>}>
          <Space direction="vertical" size={8} style={{ width: '100%' }}>
            {data?.hostSessions.map((sess) => (
              <div key={sess.sessionId} className="remote-desktop-session-row">
                <span>
                  {sess.remoteAddr || sess.sessionId} · {transportLabel(sess.transportPath)} ({sess.activeLanes || 1} 个传输连接，{sess.physicalInterfaces ?? 0} 个物理网卡，{sess.aggregationActive ? '独立出口聚合中' : '未叠加带宽'})
                </span>
                <span>
                  UDP 收 {sess.datagramsIn} / 发 {sess.datagramsOut} · {formatBytes(sess.txBytes)} ↑
                </span>
              </div>
            ))}
          </Space>
        </Card>
      ) : null}
      </>
      )}

      <Modal
        title="添加备用中继节点 (aih-relay)"
        open={relayModalOpen}
        onCancel={() => setRelayModalOpen(false)}
        onOk={() => void handleAddRelay()}
        confirmLoading={mpSaving}
        okText="保存节点"
        width={520}
      >
        <Space direction="vertical" size={10} style={{ width: '100%' }}>
          <Input placeholder="节点名称（如 Aliyun BGP 北京）" value={newRelayName} onChange={(e) => setNewRelayName(e.target.value)} />
          <Input placeholder="服务地址（如 https://39.104.59.31/_aih_mp_relay）" value={newRelayUrl} onChange={(e) => setNewRelayUrl(e.target.value)} />
          <Input.Password placeholder="HMAC 认证密钥 (AIH_RELAY_SECRET)" value={newRelaySecret} onChange={(e) => setNewRelaySecret(e.target.value)} />
          <Space align="center">
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>同一中继使用一个备用连接，共享本机宽带。</Typography.Text>
          </Space>
        </Space>
      </Modal>
    </section>
  );
}

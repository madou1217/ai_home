import { useCallback, useEffect, useMemo, useState } from 'react';
import { Card, Input, Select, Space, Tag, Typography, message } from 'antd';
import {
  CheckCircleOutlined,
  CopyOutlined,
  DesktopOutlined,
  DisconnectOutlined,
  EyeInvisibleOutlined,
  EyeOutlined,
  KeyOutlined,
  LinkOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  ThunderboltOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { writeToolkitPanel } from '@/pages/toolkit-url-state';
import {
  remoteDesktopAPI,
  type RemoteDesktopHostCredentials,
  type RemoteDesktopStatusResponse
} from './remote-desktop-api';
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
    case 'quic-p2p-stun':
      return '城域网 QUIC P2P (STUN)';
    default:
      return path || '未连接';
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
  const [data, setData] = useState<RemoteDesktopStatusResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [selectedProfileId, setSelectedProfileId] = useState<string>('');
  const [connecting, setConnecting] = useState(false);
  const [launching, setLaunching] = useState(false);
  const [pin, setPin] = useState('');
  const [pinName, setPinName] = useState('AI Home Mac');
  const [submittingPin, setSubmittingPin] = useState(false);
  const [applyingPreset, setApplyingPreset] = useState(false);
  const [creds, setCreds] = useState<RemoteDesktopHostCredentials | null>(null);
  const [credsLoading, setCredsLoading] = useState(false);
  const [credsError, setCredsError] = useState('');
  const [maskPassword, setMaskPassword] = useState(false);

  const loadStatus = useCallback(async (silent = false) => {
    if (!silent) setLoading(true);
    try {
      const next = await remoteDesktopAPI.getStatus();
      setData(next);
      setSelectedProfileId((prev) => {
        if (prev) return prev;
        if (next.bridge.profileId) return next.bridge.profileId;
        const remote = next.servers.find(
          (s) => s.id !== 'local-default' && !/127\.0\.0\.1:9527|localhost:9527/i.test(s.endpoint)
        );
        return remote?.id || next.servers[0]?.id || '';
      });
    } catch (err) {
      if (!silent) {
        message.error(extractApiError(err, '读取远程桌面状态失败'));
      }
    } finally {
      if (!silent) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadStatus(false);
    const timer = window.setInterval(() => {
      void loadStatus(true);
    }, 4000);
    return () => window.clearInterval(timer);
  }, [loadStatus]);

  const loadCredentials = useCallback(async (profileId: string, forceRefresh = false) => {
    if (!profileId) return;
    setCredsLoading(true);
    setCredsError('');
    try {
      const next = await remoteDesktopAPI.getCredentials(profileId, forceRefresh);
      setCreds(next);
    } catch (err) {
      setCredsError(extractApiError(err, '暂未能读取远端 Apollo 凭据（串流高负载期可稍后重试）'));
    } finally {
      setCredsLoading(false);
    }
  }, []);

  useEffect(() => {
    if (selectedProfileId) {
      void loadCredentials(selectedProfileId, false);
    }
  }, [selectedProfileId, loadCredentials]);

  const remoteServers = useMemo(() => {
    const list = data?.servers || [];
    const filtered = list.filter(
      (s) => s.id !== 'local-default' && !/127\.0\.0\.1:9527|localhost:9527/i.test(s.endpoint)
    );
    return filtered.length > 0 ? filtered : list;
  }, [data?.servers]);

  const bridge = data?.bridge;
  const connected = bridge?.state === 'connected';
  const local = data?.local;

  const copyText = async (val: string, label: string) => {
    try {
      await navigator.clipboard.writeText(val);
      message.success(`已复制${label}`);
    } catch {
      message.info(`${label}：${val}`);
    }
  };

  const handleConnect = async () => {
    if (!selectedProfileId) {
      message.warning('请先选择目标远端 Server');
      return;
    }
    setConnecting(true);
    try {
      const res = await remoteDesktopAPI.connect(selectedProfileId);
      if (res.ok) {
        message.success(
          `直连通道已就绪（${transportLabel(res.bridge.transportPath)}${res.bridge.rttMs > 0 ? ` · ${res.bridge.rttMs} ms` : ''}）`
        );
      }
      await loadStatus(true);
      void loadCredentials(selectedProfileId, false);
    } catch (err) {
      message.error(extractApiError(err, '建立 QUIC P2P 通道失败'));
      await loadStatus(true);
    } finally {
      setConnecting(false);
    }
  };

  const handleDisconnect = async () => {
    setConnecting(true);
    try {
      await remoteDesktopAPI.disconnect();
      message.success('远程桌面通道已断开');
      await loadStatus(true);
    } catch (err) {
      message.error(extractApiError(err, '断开通道失败'));
    } finally {
      setConnecting(false);
    }
  };

  const handleLaunch = async (appName?: string) => {
    setLaunching(true);
    try {
      await remoteDesktopAPI.launchMoonlight({
        profileId: selectedProfileId || undefined,
        appName,
        autoConnect: true
      });
      message.success(appName ? `已通过直连通道拉起 Moonlight (${appName})` : '已启动 Moonlight 客户端（请连接 127.0.0.1）');
      await loadStatus(true);
    } catch (err) {
      message.error(extractApiError(err, '启动 Moonlight 失败'));
    } finally {
      setLaunching(false);
    }
  };

  const handleSubmitPin = async () => {
    const cleaned = pin.trim();
    if (!/^\d{4}$/.test(cleaned)) {
      message.warning('请输入 Moonlight 弹窗显示的 4 位数字 PIN');
      return;
    }
    setSubmittingPin(true);
    try {
      await remoteDesktopAPI.submitPairPin({
        profileId: selectedProfileId || undefined,
        pin: cleaned,
        name: pinName.trim() || 'AI Home Mac'
      });
      message.success('配对 PIN 已直接提交至远端 Apollo / Sunshine');
      setPin('');
      await loadStatus(true);
    } catch (err) {
      message.error(extractApiError(err, '提交配对 PIN 失败'));
    } finally {
      setSubmittingPin(false);
    }
  };

  const handleApplyPreset = async (label: string, config: Record<string, unknown>) => {
    if (!selectedProfileId) {
      message.warning('请先选择目标远端 Server');
      return;
    }
    setApplyingPreset(true);
    try {
      await remoteDesktopAPI.applyPreset({ profileId: selectedProfileId, config });
      message.success(`已向远端宿主应用：${label}`);
    } catch (err) {
      message.error(extractApiError(err, '应用远端宿主预设失败'));
    } finally {
      setApplyingPreset(false);
    }
  };

  const openCertManager = () => {
    writeToolkitPanel('cert-manager');
    window.dispatchEvent(new PopStateEvent('popstate'));
  };

  return (
    <section className="toolkit-page toolkit-domain-panel remote-desktop-panel" aria-labelledby="toolkit-remote-desktop">
      <header className="toolkit-panel-header">
        <div>
          <div className="toolkit-panel-kicker">REMOTE DESKTOP · APOLLO + MOONLIGHT</div>
          <h2 id="toolkit-remote-desktop">远程桌面</h2>
          <Typography.Text type="secondary">
            经 Network Fabric 零权限 QUIC P2P 通道（TCP 控制流 + RFC 9221 不可靠 UDP 数据报）直连远端 Apollo / Sunshine，双向剪贴板与大文件由 Lumen 自动承接。
          </Typography.Text>
        </div>
        <Space size={6} className="remote-desktop-header-actions">
          {local?.clientInstalled ? (
            <Tag bordered={false} color="processing">本机 Moonlight 已就绪</Tag>
          ) : (
            <Tag bordered={false} color="warning">本机未装 Moonlight</Tag>
          )}
          <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void loadStatus(false)}>
            刷新
          </Button>
        </Space>
      </header>

      {bridge?.lastError && !connected ? (
        <InlineNote tone="error">最近连接异常：{bridge.lastError}</InlineNote>
      ) : null}

      <Card
        size="small"
        title={
          <Space>
            <DesktopOutlined />
            <strong>直连通道与启动</strong>
          </Space>
        }
        extra={
          <Tag
            bordered={false}
            color={connected ? 'success' : 'default'}
            icon={connected ? <CheckCircleOutlined /> : <DisconnectOutlined />}
          >
            {connected ? `已连通 · ${transportLabel(bridge?.transportPath)}` : '通道待命'}
          </Tag>
        }
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <div className="remote-desktop-controls">
            <label className="remote-desktop-field" style={{ minWidth: 280 }}>
              <span>目标远端主机</span>
              <Select
                placeholder="选择已配对的远端 Server"
                value={selectedProfileId || undefined}
                onChange={(val) => setSelectedProfileId(val)}
                options={remoteServers.map((s) => ({
                  value: s.id,
                  label: `${s.label} (${s.endpoint})`
                }))}
              />
            </label>

            <Space size={8} wrap>
              {!connected ? (
                <Button
                  type="primary"
                  icon={<LinkOutlined />}
                  loading={connecting}
                  onClick={() => void handleConnect()}
                >
                  建立 QUIC P2P 通道
                </Button>
              ) : (
                <Button
                  danger
                  icon={<DisconnectOutlined />}
                  loading={connecting}
                  onClick={() => void handleDisconnect()}
                >
                  断开通道
                </Button>
              )}
              <Button
                icon={<PlayCircleOutlined />}
                loading={launching}
                disabled={!local?.clientInstalled}
                onClick={() => void handleLaunch()}
              >
                启动 Moonlight
              </Button>
              <Button
                icon={<ThunderboltOutlined />}
                loading={launching}
                disabled={!local?.clientInstalled || !connected}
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
            </Space>
          </div>

          <div className="remote-desktop-metrics">
            <div className="remote-desktop-metric">
              <span className="remote-desktop-metric-label">传输路径 / 对端</span>
              <span className="remote-desktop-metric-value">
                {connected ? transportLabel(bridge?.transportPath) : '尚未建立'}
              </span>
              <span className="remote-desktop-metric-sub">
                {connected ? bridge?.remotePeerAddr || '-' : '自动优选 LAN / 城域网 STUN QUIC'}
              </span>
            </div>

            <div className="remote-desktop-metric">
              <span className="remote-desktop-metric-label">端到端延迟 (RTT)</span>
              <span className="remote-desktop-metric-value">
                {connected && bridge?.rttMs ? `${bridge.rttMs} ms` : '--'}
              </span>
              <span className="remote-desktop-metric-sub">
                {data?.bridgeHealthy
                  ? `远端 ${data.bridgeHostName || bridge?.remoteHostInfo?.hostName || 'Host'} 已响应 /serverinfo`
                  : 'TCP 控制走 QUIC Stream · 音视频走 Datagram'}
              </span>
            </div>

            <div className="remote-desktop-metric">
              <span className="remote-desktop-metric-label">RFC 9221 UDP 数据报</span>
              <span className="remote-desktop-metric-value">
                收 {bridge?.datagramsRecv ?? 0} / 发 {bridge?.datagramsSent ?? 0}
              </span>
              <span className="remote-desktop-metric-sub">
                流量 {formatBytes(bridge?.rxBytes ?? 0)} ↓ · {formatBytes(bridge?.txBytes ?? 0)} ↑ · 丢包 {bridge?.datagramsDropped ?? 0}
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
                双向剪贴板与文件自动由 Lumen 同步承接
              </span>
            </div>
          </div>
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
                placeholder="4 位 PIN"
                value={pin}
                onChange={(e) => setPin(e.target.value.replace(/\D/g, '').slice(0, 4))}
                onPressEnter={() => void handleSubmitPin()}
              />
              <Input
                style={{ width: 140 }}
                placeholder="设备名"
                value={pinName}
                onChange={(e) => setPinName(e.target.value)}
              />
              <Button type="primary" loading={submittingPin} onClick={() => void handleSubmitPin()}>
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
                  {credsError || '尚未获取到远端凭据'}
                </Typography.Text>
              )}
            </Space>
            <Space size={6} wrap>
              <Button
                size="small"
                icon={<ReloadOutlined />}
                loading={credsLoading}
                onClick={() => selectedProfileId && void loadCredentials(selectedProfileId, true)}
              >
                刷新凭据
              </Button>
              {connected ? (
                <Button
                  size="small"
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
                size="small"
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
                size="small"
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
                  {sess.remoteAddr || sess.sessionId} · {transportLabel(sess.transportPath)}
                </span>
                <span>
                  UDP 收 {sess.datagramsIn} / 发 {sess.datagramsOut} · {formatBytes(sess.txBytes)} ↑
                </span>
              </div>
            ))}
          </Space>
        </Card>
      ) : null}
    </section>
  );
}

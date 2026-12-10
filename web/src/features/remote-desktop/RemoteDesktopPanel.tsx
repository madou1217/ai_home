import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Input, Select, Space, Tag, message } from 'antd';
import {
  CopyOutlined,
  DesktopOutlined,
  DisconnectOutlined,
  EyeInvisibleOutlined,
  EyeOutlined,
  KeyOutlined,
  LinkOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  SettingOutlined,
  ThunderboltOutlined
} from '@ant-design/icons';
import {
  remoteDesktopAPI,
  type RemoteDesktopHostCredentials,
  type RemoteDesktopStatusResponse
} from './remote-desktop-api';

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

  const loadCredentials = useCallback(async (profileId: string) => {
    if (!profileId) return;
    setCredsLoading(true);
    setCredsError('');
    try {
      const next = await remoteDesktopAPI.getCredentials(profileId);
      setCreds(next);
    } catch (err) {
      setCreds(null);
      setCredsError(extractApiError(err, '未能读取远端 Apollo 后台账号密码'));
    } finally {
      setCredsLoading(false);
    }
  }, []);

  useEffect(() => {
    if (selectedProfileId) {
      void loadCredentials(selectedProfileId);
    }
  }, [selectedProfileId, loadCredentials]);

  const remoteServers = useMemo(() => {
    const list = data?.servers || [];
    const filtered = list.filter((s) => s.id !== 'local-default');
    return filtered.length > 0 ? filtered : list;
  }, [data?.servers]);

  const bridge = data?.bridge;
  const connected = bridge?.state === 'connected';
  const local = data?.local;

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
      message.success('配对 PIN 已直接提交至远端 Apollo/Sunshine');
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

  const copyText = async (val: string, label: string) => {
    try {
      await navigator.clipboard.writeText(val);
      message.success(`已复制${label}`);
    } catch {
      message.info(`${label}：${val}`);
    }
  };

  const copyAddress = async () => {
    await copyText(bridge?.localEndpoint || '127.0.0.1', '主机地址 127.0.0.1');
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      {/* Header card */}
      <div
        style={{
          border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.18))',
          borderRadius: 12,
          padding: '16px 20px',
          background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.65))'
        }}
      >
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
            <DesktopOutlined style={{ fontSize: 18, color: 'var(--aih-accent, #38bdf8)' }} />
            <span style={{ fontSize: 16, fontWeight: 600 }}>远程桌面 · Apollo / Sunshine + Moonlight</span>
            <Tag color={connected ? 'success' : 'default'}>
              {connected ? `已连通 · ${transportLabel(bridge?.transportPath)}` : '通道待命'}
            </Tag>
            {local?.clientInstalled ? (
              <Tag color="cyan">本机 Moonlight 已装</Tag>
            ) : (
              <Tag color="warning">本机未装 Moonlight（应用管理可一键安装）</Tag>
            )}
            {local?.hostInstalled && (
              <Tag color={local.hostOnline ? 'green' : 'default'}>
                本机宿主：{local.hostApp?.toUpperCase()} {local.hostOnline ? '运行中' : '未运行'}
              </Tag>
            )}
          </div>
          <Button
            size="small"
            icon={<ReloadOutlined />}
            loading={loading}
            onClick={() => void loadStatus(false)}
          >
            刷新
          </Button>
        </div>

        {/* Target selector + primary actions */}
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginTop: 14, flexWrap: 'wrap' }}>
          <span style={{ fontSize: 12, opacity: 0.78 }}>目标主机</span>
          <Select
            style={{ minWidth: 260 }}
            placeholder="选择已配对的远端 Server"
            value={selectedProfileId || undefined}
            onChange={(val) => setSelectedProfileId(val)}
            options={remoteServers.map((s) => ({
              value: s.id,
              label: `${s.label} (${s.endpoint})`
            }))}
          />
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
          {connected && (
            <Button
              icon={<SettingOutlined />}
              onClick={() => window.open('https://127.0.0.1:47990', '_blank', 'noopener,noreferrer')}
            >
              Apollo 后台
            </Button>
          )}
        </div>

        {bridge?.lastError && !connected && (
          <div style={{ marginTop: 10, fontSize: 12, color: '#f87171' }}>
            最近连接异常：{bridge.lastError}
          </div>
        )}
      </div>

      {/* Live QUIC Stream + Datagram telemetry grid */}
      <div
        style={{
          display: 'grid',
          gridTemplateColumns: 'repeat(auto-fit, minmax(210px, 1fr))',
          gap: 12
        }}
      >
        <div
          style={{
            border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.16))',
            borderRadius: 10,
            padding: '12px 14px',
            background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.5))'
          }}
        >
          <div style={{ fontSize: 12, opacity: 0.7 }}>传输路径 / 对端</div>
          <div style={{ fontSize: 14, fontWeight: 600, marginTop: 4 }}>
            {connected ? transportLabel(bridge?.transportPath) : '尚未建立'}
          </div>
          <div style={{ fontSize: 12, opacity: 0.72, marginTop: 2 }}>
            {connected ? (bridge?.remotePeerAddr || '-') : '支持 LAN 直连 / STUN 城域网 QUIC'}
          </div>
        </div>

        <div
          style={{
            border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.16))',
            borderRadius: 10,
            padding: '12px 14px',
            background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.5))'
          }}
        >
          <div style={{ fontSize: 12, opacity: 0.7 }}>端到端延迟 (RTT)</div>
          <div style={{ fontSize: 18, fontWeight: 600, marginTop: 4 }}>
            {connected && bridge?.rttMs ? `${bridge.rttMs} ms` : '--'}
          </div>
          <div style={{ fontSize: 12, opacity: 0.72, marginTop: 2 }}>
            {data?.bridgeHealthy
              ? `远端 ${data.bridgeHostName || bridge?.remoteHostInfo?.hostName || 'Host'} 已响应 /serverinfo`
              : 'TCP 控制走 QUIC Stream · 音视频走 Datagram'}
          </div>
        </div>

        <div
          style={{
            border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.16))',
            borderRadius: 10,
            padding: '12px 14px',
            background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.5))'
          }}
        >
          <div style={{ fontSize: 12, opacity: 0.7 }}>RFC 9221 UDP 数据报</div>
          <div style={{ fontSize: 14, fontWeight: 600, marginTop: 4 }}>
            收 {bridge?.datagramsRecv ?? 0} / 发 {bridge?.datagramsSent ?? 0}
          </div>
          <div style={{ fontSize: 12, opacity: 0.72, marginTop: 2 }}>
            流量 {formatBytes(bridge?.rxBytes ?? 0)} ↓ · {formatBytes(bridge?.txBytes ?? 0)} ↑ · 丢包 {bridge?.datagramsDropped ?? 0}
          </div>
        </div>

        <div
          style={{
            border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.16))',
            borderRadius: 10,
            padding: '12px 14px',
            background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.5))'
          }}
        >
          <div style={{ fontSize: 12, opacity: 0.7 }}>Moonlight 本地接入地址</div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginTop: 4 }}>
            <code style={{ fontSize: 14, fontWeight: 600 }}>{bridge?.localEndpoint || '127.0.0.1'}</code>
            <Button size="small" type="text" icon={<CopyOutlined />} onClick={() => void copyAddress()} />
          </div>
          <div style={{ fontSize: 12, opacity: 0.72, marginTop: 2 }}>
            双向剪贴板与文件自动由 Lumen 同步承接
          </div>
        </div>
      </div>

      {/* Zero-manual-login PIN pairing + office presets */}
      <div
        style={{
          border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.16))',
          borderRadius: 12,
          padding: '14px 18px',
          background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.55))',
          display: 'flex',
          flexDirection: 'column',
          gap: 12
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12, flexWrap: 'wrap' }}>
          <Space size={8} wrap>
            <KeyOutlined style={{ color: 'var(--aih-accent, #38bdf8)' }} />
            <span style={{ fontWeight: 600, fontSize: 13 }}>免登远端 PIN 配对</span>
            <span style={{ fontSize: 12, opacity: 0.72 }}>
              在 Moonlight 添加 127.0.0.1 后，将弹窗里的 4 位 PIN 直接提交到远端 Apollo
            </span>
          </Space>
          <Space size={8} wrap>
            <Input
              style={{ width: 120 }}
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
            <Button
              type="primary"
              ghost
              loading={submittingPin}
              onClick={() => void handleSubmitPin()}
            >
              提交配对
            </Button>
          </Space>
        </div>

        <div
          style={{
            borderTop: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.12))',
            paddingTop: 10,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 10,
            flexWrap: 'wrap'
          }}
        >
          <Space size={8} wrap>
            <SettingOutlined style={{ color: 'var(--aih-accent, #38bdf8)' }} />
            <span style={{ fontWeight: 600, fontSize: 13 }}>远端 Apollo 后台账号密码</span>
            {creds ? (
              <>
                <Tag color="geekblue" style={{ margin: 0, fontFamily: 'monospace' }}>
                  账号: {creds.username}
                </Tag>
                <Button
                  size="small"
                  type="text"
                  icon={<CopyOutlined />}
                  onClick={() => void copyText(creds.username, 'Apollo 账号')}
                />
                <Tag color="cyan" style={{ margin: 0, fontFamily: 'monospace' }}>
                  密码: {maskPassword ? '••••••••••••••••' : creds.password}
                </Tag>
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
              </>
            ) : credsLoading ? (
              <span style={{ fontSize: 12, opacity: 0.7 }}>正在读取远端 Apollo 凭据…</span>
            ) : (
              <span style={{ fontSize: 12, color: '#f87171' }}>{credsError || '尚未获取到远端凭据'}</span>
            )}
          </Space>
          <Space size={6} wrap>
            <Button
              size="small"
              icon={<ReloadOutlined />}
              loading={credsLoading}
              onClick={() => selectedProfileId && void loadCredentials(selectedProfileId)}
            >
              刷新凭据
            </Button>
            <Button
              size="small"
              onClick={() => { window.location.href = '/ui/toolkit?panel=cert-manager'; }}
            >
              证书管理
            </Button>
            {connected && (
              <Button
                size="small"
                onClick={() => window.open(creds?.webUrl || 'https://127.0.0.1:47990', '_blank', 'noopener,noreferrer')}
              >
                打开后台 ({creds?.webUrl || 'https://127.0.0.1:47990'})
              </Button>
            )}
          </Space>
        </div>

        <div
          style={{
            borderTop: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.12))',
            paddingTop: 10,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 10,
            flexWrap: 'wrap'
          }}
        >
          <span style={{ fontSize: 12, opacity: 0.78 }}>
            远端宿主快捷办公预设（Apollo RTX 硬件编码 · 自适应虚拟屏）
          </span>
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
      </div>

      {/* Host-side active incoming sessions (if this machine is also serving) */}
      {(data?.hostSessions?.length ?? 0) > 0 && (
        <div
          style={{
            border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.16))',
            borderRadius: 12,
            padding: '12px 16px',
            background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.45))'
          }}
        >
          <div style={{ fontSize: 13, fontWeight: 600, marginBottom: 8 }}>本机作为被控端的活跃接入</div>
          {data?.hostSessions.map((sess) => (
            <div
              key={sess.sessionId}
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                fontSize: 12,
                padding: '6px 0'
              }}
            >
              <span>
                {sess.remoteAddr || sess.sessionId} · {transportLabel(sess.transportPath)}
              </span>
              <span>
                UDP 收 {sess.datagramsIn} / 发 {sess.datagramsOut} · {formatBytes(sess.txBytes)} ↑
              </span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

import { useEffect, useState } from 'react';
import { Descriptions, Drawer, Space, Tag, Tooltip } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import type { ControlPlaneProfile, ControlPlaneServerInfo } from '@/types';
import { fetchControlPlaneServerLiveInfo } from '@/services/control-plane-profiles';
import './ServerPlatformBadge.css';

export type ServerOSFamily = 'macos' | 'ubuntu' | 'debian' | 'windows' | 'linux' | 'unknown';

export function resolveServerOSFamily(info?: ControlPlaneServerInfo | null): ServerOSFamily {
  const raw = String(info?.osFamily || info?.os || '').trim().toLowerCase();
  if (!raw) return 'unknown';
  if (raw.includes('mac') || raw === 'darwin') return 'macos';
  if (raw.includes('ubuntu')) return 'ubuntu';
  if (raw.includes('debian')) return 'debian';
  if (raw.includes('win')) return 'windows';
  if (raw.includes('linux') || raw.includes('fedora') || raw.includes('arch') || raw.includes('alpine') || raw.includes('rhel')) {
    return 'linux';
  }
  return 'unknown';
}

export function formatBytesCompact(bytes?: number): string {
  if (!bytes || bytes <= 0) return '—';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let v = bytes;
  let idx = 0;
  while (v >= 1024 && idx < units.length - 1) {
    v /= 1024;
    idx += 1;
  }
  return idx <= 1 ? `${Math.round(v)} ${units[idx]}` : `${v.toFixed(1)} ${units[idx]}`;
}

export function formatUptimeCompact(sec?: number): string {
  if (!sec || sec <= 0) return '—';
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = Math.floor(sec % 60);
  if (d > 0) return `${d}d ${String(h).padStart(2, '0')}h`;
  if (h > 0) return `${h}h ${String(m).padStart(2, '0')}m`;
  if (m > 0) return `${m}m ${String(s).padStart(2, '0')}s`;
  return `${s}s`;
}

/** Crisp inline SVG host OS platform icon (macOS / Ubuntu / Windows / Linux). */
export function ServerPlatformIcon({
  family,
  size = 14
}: {
  family: ServerOSFamily;
  size?: number;
}) {
  const cls = `srv-os-icon srv-os-icon--${family}`;
  switch (family) {
    case 'macos':
      return (
        <svg className={cls} width={size} height={size} viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
          <path d="M11.18 8.33c-.02-1.8 1.47-2.67 1.54-2.71-.84-1.23-2.15-1.39-2.61-1.41-1.1-.11-2.17.65-2.73.65-.56 0-1.43-.64-2.36-.62-1.21.02-2.33.71-2.96 1.8-1.27 2.2-.32 5.45.91 7.23.6.87 1.32 1.85 2.26 1.81.91-.04 1.25-.59 2.35-.59s1.41.59 2.37.57c.98-.02 1.6-.88 2.2-1.76.69-1.01.98-1.99.99-2.04-.02-.01-1.94-.74-1.96-2.93zM9.42 3.04c.5-.61.84-1.45.75-2.29-.72.03-1.6.48-2.12 1.09-.46.53-.87 1.39-.76 2.21.81.06 1.63-.41 2.13-1.01z" />
        </svg>
      );
    case 'windows':
      return (
        <svg className={cls} width={size} height={size} viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
          <path d="M1.5 2.8 7.2 2v5.4H1.5V2.8zm6.5-.9L14.5 1v6.4H8V1.9zM1.5 8.5h5.7v5.4l-5.7-.8V8.5zm6.5 0h6.5V15L8 14.1V8.5z" />
        </svg>
      );
    case 'ubuntu':
      return (
        <svg className={cls} width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
          <circle cx="8" cy="8" r="4.6" />
          <circle cx="8" cy="2.3" r="1.3" fill="currentColor" stroke="none" />
          <circle cx="3.1" cy="10.9" r="1.3" fill="currentColor" stroke="none" />
          <circle cx="12.9" cy="10.9" r="1.3" fill="currentColor" stroke="none" />
        </svg>
      );
    case 'debian':
    case 'linux':
      return (
        <svg className={cls} width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
          <rect x="2.2" y="2.4" width="11.6" height="8.6" rx="1.8" />
          <path d="M4.6 5.6 6.7 7.1 4.6 8.6" strokeLinecap="round" strokeLinejoin="round" />
          <path d="M7.9 8.6h2.8" strokeLinecap="round" />
          <path d="M5.5 13.4h5" strokeLinecap="round" />
        </svg>
      );
    default:
      return (
        <svg className={cls} width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
          <rect x="2" y="2.5" width="12" height="4.5" rx="1.2" />
          <rect x="2" y="9" width="12" height="4.5" rx="1.2" />
          <circle cx="4.5" cy="4.75" r="0.8" fill="currentColor" stroke="none" />
          <circle cx="4.5" cy="11.25" r="0.8" fill="currentColor" stroke="none" />
        </svg>
      );
  }
}

export function ServerTelemetryStrip({ info }: { info?: ControlPlaneServerInfo | null }) {
  if (!info) return null;
  const family = resolveServerOSFamily(info);
  const osLabel = info.osName || (family !== 'unknown' ? family.toUpperCase() : '');
  const verLabel = info.aihVersion ? `v${info.aihVersion.replace(/^v/i, '')}` : '';
  const hwParts = [
    info.cpuCount ? `${info.cpuCount}C` : '',
    info.memoryTotalBytes ? formatBytesCompact(info.memoryTotalBytes) : ''
  ].filter(Boolean).join(' · ');

  if (!osLabel && !verLabel && !hwParts && !info.uptimeSec && !info.goVersion) {
    return null;
  }

  return (
    <div className="srv-telemetry-strip">
      {osLabel && (
        <Tooltip title={[info.hostname, info.osName, info.arch].filter(Boolean).join(' · ')}>
          <span className={`srv-chip srv-chip--os srv-chip--${family}`}>
            <ServerPlatformIcon family={family} size={13} />
            <span>{osLabel}</span>
            {info.arch ? <span className="srv-chip-sub">{info.arch}</span> : null}
          </span>
        </Tooltip>
      )}
      {verLabel && (
        <Tooltip title={[`AIH ${verLabel}`, info.gitCommit ? `commit ${info.gitCommit}` : '', info.goVersion].filter(Boolean).join(' · ')}>
          <span className="srv-chip srv-chip--ver">
            AIH {verLabel}
            {info.gitCommit ? <span className="srv-chip-sub">{info.gitCommit.slice(0, 7)}</span> : null}
          </span>
        </Tooltip>
      )}
      {hwParts && (
        <span className="srv-chip srv-chip--hw">{hwParts}</span>
      )}
      {info.uptimeSec ? (
        <span className="srv-chip srv-chip--meta">运行 {formatUptimeCompact(info.uptimeSec)}</span>
      ) : null}
      {info.modelsCached ? (
        <span className="srv-chip srv-chip--meta">模型 {info.modelsCached}</span>
      ) : null}
      {info.proxyConfigured ? (
        <span className="srv-chip srv-chip--accent">上游代理</span>
      ) : null}
      {info.openNetwork ? (
        <span className="srv-chip srv-chip--meta">局域网开放</span>
      ) : null}
    </div>
  );
}

export function ServerTelemetryDrawer({
  profile,
  open,
  onClose
}: {
  profile: ControlPlaneProfile | null;
  open: boolean;
  onClose: () => void;
}) {
  const [liveInfo, setLiveInfo] = useState<ControlPlaneServerInfo | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const info = liveInfo || profile?.serverInfo || null;
  const family = resolveServerOSFamily(info);

  const refreshLive = async () => {
    if (!profile) return;
    setLoading(true);
    setError('');
    try {
      const next = await fetchControlPlaneServerLiveInfo(profile);
      if (next) setLiveInfo(next);
    } catch (err) {
      setError(err instanceof Error ? err.message : '实时获取失败，展示最近缓存');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (!open || !profile) {
      setLiveInfo(null);
      setError('');
      return;
    }
    setLiveInfo(profile.serverInfo || null);
    void refreshLive();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, profile?.id]);

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={540}
      destroyOnClose
      title={
        <Space size={8}>
          <ServerPlatformIcon family={family} size={16} />
          <span>{profile?.name || 'Server'}</span>
          {info?.aihVersion ? <Tag color="cyan">v{info.aihVersion.replace(/^v/i, '')}</Tag> : null}
        </Space>
      }
      extra={
        <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void refreshLive()}>
          实时刷新
        </Button>
      }
    >
      {error && (
        <div className="srv-drawer-inline-hint">{error}</div>
      )}

      <div className="srv-drawer-section">
        <div className="srv-drawer-section-title">宿主机与运行时</div>
        <Descriptions size="small" column={2} bordered>
          <Descriptions.Item label="操作系统" span={2}>
            <Space size={6}>
              <ServerPlatformIcon family={family} size={14} />
              <span>{info?.osName || info?.os || '—'}</span>
              {info?.arch ? <Tag>{info.arch}</Tag> : null}
            </Space>
          </Descriptions.Item>
          <Descriptions.Item label="主机名">{info?.hostname || '—'}</Descriptions.Item>
          <Descriptions.Item label="AIH 版本">
            {info?.aihVersion ? `v${info.aihVersion.replace(/^v/i, '')}` : '—'}
            {info?.gitCommit ? ` (${info.gitCommit.slice(0, 7)})` : ''}
          </Descriptions.Item>
          <Descriptions.Item label="硬件规格">
            {info?.cpuCount ? `${info.cpuCount} 核 CPU` : '—'}
            {info?.memoryTotalBytes ? ` · ${formatBytesCompact(info.memoryTotalBytes)}` : ''}
          </Descriptions.Item>
          <Descriptions.Item label="Go 运行时">{info?.goVersion || '—'}</Descriptions.Item>
          <Descriptions.Item label="运行时长">{formatUptimeCompact(info?.uptimeSec)}</Descriptions.Item>
          <Descriptions.Item label="进程状态">
            {info?.pid ? `PID ${info.pid}` : '—'}
            {info?.memoryProcessBytes ? ` · ${formatBytesCompact(info.memoryProcessBytes)}` : ''}
            {info?.goroutines ? ` · ${info.goroutines} 协程` : ''}
          </Descriptions.Item>
          <Descriptions.Item label="网关引擎">{info?.backend || 'go-core'}</Descriptions.Item>
          <Descriptions.Item label="模型 / 厂商">
            {info?.modelsCached ?? '—'} 模型 · {info?.providerCount ?? '—'} 厂商
          </Descriptions.Item>
          <Descriptions.Item label="Endpoint" span={2}>
            <code>{profile?.endpoint || '—'}</code>
          </Descriptions.Item>
          {info?.aiHomeDir ? (
            <Descriptions.Item label="数据目录" span={2}>
              <code>{info.aiHomeDir}</code>
            </Descriptions.Item>
          ) : null}
        </Descriptions>
      </div>

      <div className="srv-drawer-section">
        <div className="srv-drawer-section-title">运行配置（安全脱敏视图）</div>
        <Descriptions size="small" column={2} bordered>
          <Descriptions.Item label="监听端口">{info?.port ?? '—'}</Descriptions.Item>
          <Descriptions.Item label="局域网访问">
            <Tag color={info?.openNetwork ? 'blue' : 'default'}>
              {info?.openNetwork ? '允许局域网' : '仅本机回环'}
            </Tag>
          </Descriptions.Item>
          <Descriptions.Item label="API Key">
            <Tag color={info?.apiKeyConfigured ? 'green' : 'default'}>
              {info?.apiKeyConfigured ? '已配置' : '未设'}
            </Tag>
          </Descriptions.Item>
          <Descriptions.Item label="管理密钥">
            <Tag color={info?.managementKeyConfigured ? 'green' : 'default'}>
              {info?.managementKeyConfigured ? '已配置' : '未设'}
            </Tag>
          </Descriptions.Item>
          <Descriptions.Item label="调度策略">{info?.strategy || '—'}</Descriptions.Item>
          <Descriptions.Item label="Go Core">
            <Tag color={info?.goCoreEnabled !== false ? 'green' : 'default'}>
              {info?.goCoreEnabled !== false ? '已启用' : '兼容模式'}
            </Tag>
          </Descriptions.Item>
          <Descriptions.Item label="上游代理" span={2}>
            {info?.proxyConfigured ? (info.proxyUrlMasked || '已配置') : '直连'}
          </Descriptions.Item>
          <Descriptions.Item label="模型同步">
            {info?.modelCacheSync || '—'}
            {info?.modelsProbeAccounts ? ` · ${info.modelsProbeAccounts} 账号` : ''}
          </Descriptions.Item>
          <Descriptions.Item label="窗口激活">
            {info?.windowActivation ? '开启' : '关闭'}
          </Descriptions.Item>
          <Descriptions.Item label="429 自动重试">
            {info?.upstream429RetryEnabled ? '开启' : '关闭'}
          </Descriptions.Item>
          <Descriptions.Item label="MCP 桥接共享">
            {info?.mcpBridgeSharing || '—'}
          </Descriptions.Item>
          {info?.concurrencySummary ? (
            <Descriptions.Item label="并发与限流" span={2}>
              {info.concurrencySummary}
            </Descriptions.Item>
          ) : null}
        </Descriptions>
      </div>
    </Drawer>
  );
}

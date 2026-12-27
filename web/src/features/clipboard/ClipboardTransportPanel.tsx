import { useState } from 'react';
import { Select, Tooltip } from 'antd';
import Button from '@/components/ui/AppButton';
import {
  ApiOutlined,
  CloudServerOutlined,
  CompassOutlined,
  DownOutlined,
  GlobalOutlined,
  LinkOutlined,
  RadarChartOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined
} from '@ant-design/icons';
import type {
  ClipboardServerProfile,
  ClipboardSettings,
  ClipboardSettingsPatch,
  ClipboardStatus,
  ClipboardTransportStatus
} from './clipboard-api';
import styles from './clipboard.module.css';

export const PREFERRED_TRANSPORT_OPTIONS: Array<{ label: string; value: string }> = [
  { label: '自动优选 (推荐)', value: 'auto' },
  { label: 'LAN 直连', value: 'lan-direct' },
  { label: 'QUIC P2P', value: 'quic-p2p' },
  { label: 'Tailscale', value: 'tailscale' },
  { label: 'WireGuard', value: 'wireguard' },
  { label: 'Rendezvous 打洞', value: 'rendezvous' },
  { label: 'SSH 隧道', value: 'ssh-tunnel' },
  { label: 'Fabric 中继', value: 'fabric-relay' },
  { label: 'Server Relay', value: 'server-relay' }
];

const LANE_OPTIONS: Array<{ label: string; value: number }> = [
  { label: '1 路', value: 1 },
  { label: '2 路', value: 2 },
  { label: '4 路', value: 4 },
  { label: '8 路', value: 8 }
];

export function formatThroughput(bps: number | undefined): string {
  if (!bps || bps <= 0) return '0 B/s';
  if (bps >= 1024 * 1024) return `${(bps / (1024 * 1024)).toFixed(2)} MB/s`;
  if (bps >= 1024) return `${(bps / 1024).toFixed(1)} KB/s`;
  return `${Math.round(bps)} B/s`;
}

function formatTransferBytes(bytes: number | undefined): string {
  if (!bytes || bytes <= 0) return '0 B';
  if (bytes >= 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${bytes} B`;
}

function transportIcon(kind: string) {
  switch (kind) {
    case 'lan-direct':
      return <ApiOutlined />;
    case 'quic-p2p':
      return <ThunderboltOutlined />;
    case 'tailscale':
    case 'wireguard':
      return <SafetyCertificateOutlined />;
    case 'rendezvous':
      return <RadarChartOutlined />;
    case 'ssh-tunnel':
      return <LinkOutlined />;
    case 'fabric-relay':
      return <GlobalOutlined />;
    case 'server-relay':
    default:
      return <CloudServerOutlined />;
  }
}

function stateBadgeText(transport: ClipboardTransportStatus): string {
  if (transport.active || transport.state === 'active') return '最近使用';
  switch (transport.state) {
    case 'ready':
      return '就绪';
    case 'standby':
      return '待命';
    case 'logged_out':
      return '待登录';
    default:
      return transport.available ? '可用' : '不可达';
  }
}

interface ClipboardTransportPanelProps {
  status: ClipboardStatus | null;
  settings: ClipboardSettings | null;
  servers: ClipboardServerProfile[];
  savingSettings: boolean;
  probing: boolean;
  onPatchSettings: (patch: ClipboardSettingsPatch, message: string) => Promise<void>;
  onProbe: () => Promise<void>;
}

export default function ClipboardTransportPanel({
  status,
  settings,
  servers,
  savingSettings,
  probing,
  onPatchSettings,
  onProbe
}: ClipboardTransportPanelProps) {
  const [topologyOpen, setTopologyOpen] = useState(false);
  const transfer = status?.transfer;
  const transports = status?.transports ?? [];
  const readyCount = transports.filter((t) => t.active || t.state === 'active' || t.state === 'ready').length;
  const inFlight = transfer?.inFlight;
  const currentBps = transfer?.currentBps ?? status?.sync.currentBps ?? 0;
  const lastBps = transfer?.lastTransferBps ?? 0;
  const displayRate =
    currentBps > 0
      ? `实时 ${formatThroughput(currentBps)}`
      : lastBps > 0
        ? `最近 ${formatThroughput(lastBps)}`
        : '空闲 0 B/s';

  const activeLabel =
    transfer?.activeTransportLabel ||
    transports.find((t) => t.active)?.label ||
    transfer?.activeTransport ||
    '暂无业务传输';

  const activeRtt = transfer?.activeRttMs ?? transports.find((t) => t.active)?.rttMs;
  const inFlightPct =
    inFlight && inFlight.totalBytes && inFlight.totalBytes > 0
      ? Math.min(100, Math.round(((inFlight.bytesTransferred ?? 0) / inFlight.totalBytes) * 100))
      : 0;

  return (
    <div className={styles.transportSection} aria-label="Network Fabric 多通道传输状态">
      <div className={styles.transportHeader}>
        <div className={styles.transportSummary}>
          <span className={styles.eyebrow}>NETWORK FABRIC</span>
          <span
            className={`${styles.transportHitPill} ${
              transfer?.activeTransport ? styles.transportHitPillActive : ''
            }`}
          >
            <span className={styles.transportDot} />
            <span>最近传输：{activeLabel}</span>
            {activeRtt ? <span className={styles.transportMetric}>{activeRtt} ms</span> : null}
          </span>
          <span className={styles.transportRatePill}>{displayRate}</span>
          {transfer?.fabricP2pEnabled ? (
            <Tooltip
              title={
                transfer.fabricNodeId
                  ? `本机节点 ${transfer.fabricNodeId}${
                      transfer.fabricPeerNodeId ? ` · 对端 ${transfer.fabricPeerNodeId}` : ''
                    }`
                  : 'Fabric P2P 已开启'
              }
            >
              <span
                className={`${styles.fabricBadge} ${
                  transfer.fabricPaired ? styles.fabricBadgePaired : ''
                }`}
              >
                {transfer.fabricPaired ? 'Fabric P2P 已配对' : 'Fabric P2P 就绪'}
              </span>
            </Tooltip>
          ) : null}
        </div>

        <div className={styles.transportActions}>
          <span className={styles.controlCluster}>
            <span className={styles.controlLabel}>传输策略</span>
            <Select
              size="small"
              className={styles.transportSelect}
              value={settings?.preferredTransport || 'auto'}
              disabled={savingSettings || !settings}
              options={PREFERRED_TRANSPORT_OPTIONS.map((option) => {
                const path = transports.find((t) => (t.kind || t.name) === option.value);
                const ready = path?.available && (path.state === 'ready' || path.state === 'active');
                return { ...option, disabled: option.value !== 'auto' && !ready };
              })}
              onChange={(value: string) =>
                void onPatchSettings({ preferredTransport: value }, '已更新传输优选策略')
              }
            />
          </span>
          <span className={styles.controlCluster}>
            <Tooltip title="同一出口的并行请求共享宽带容量；此配置不会增加独立网络出口。"><span className={styles.controlLabel}>分片并发</span></Tooltip>
            <Select
              size="small"
              className={styles.laneSelect}
              value={settings?.transferLanes || 4}
              disabled={savingSettings || !settings}
              options={LANE_OPTIONS}
              onChange={(value: number) =>
                void onPatchSettings({ transferLanes: value }, `已设置分片并发上限为 ${value}`)
              }
            />
          </span>
          <Button
            size="small"
            icon={<CompassOutlined spin={probing} />}
            loading={probing}
            onClick={() => void onProbe()}
          >
            探测路径
          </Button>
          {transports.length > 0 ? (
            <Button
              size="small"
              aria-expanded={topologyOpen}
              onClick={() => setTopologyOpen((prev) => !prev)}
              className={styles.topologyToggle}
            >
              <span>通道拓扑 {readyCount}/{transports.length}</span>
              <DownOutlined className={`${styles.topologyChevron} ${topologyOpen ? styles.topologyChevronOpen : ''}`} />
            </Button>
          ) : null}
        </div>
      </div>

      {inFlight ? (
        <div className={styles.inFlightRow}>
          <span className={styles.inFlightLabel}>
            {inFlight.direction === 'download' ? '正在接收' : '正在发送'}
            {inFlight.preview ? ` · ${inFlight.preview}` : ''}
          </span>
          <div className={styles.inFlightTrack} aria-label="传输进度">
            <div className={styles.inFlightFill} style={{ width: `${inFlightPct}%` }} />
          </div>
          <span className={styles.inFlightMeta}>
            {formatTransferBytes(inFlight.bytesTransferred)} / {formatTransferBytes(inFlight.totalBytes)}
            {' · '}
            {formatThroughput(inFlight.currentBps)}
            {inFlight.lanes ? ` · ${inFlight.lanes} 个并发分片` : ''}
          </span>
        </div>
      ) : null}

      {transports.length > 0 ? (
        <div
          className={`${styles.pathCollapse} ${topologyOpen ? styles.pathCollapseOpen : ''}`}
          aria-hidden={!topologyOpen}
        >
          <div className={styles.pathCollapseInner}>
            <div className={styles.pathGrid}>
              {transports.map((t) => {
                const kind = t.kind || t.name;
                const isActive = Boolean(t.active || t.state === 'active');
                const isReady = t.state === 'ready';
                const isStandby = t.state === 'standby';
                const isLoggedOut = t.state === 'logged_out';
                const cardClass = isActive
                  ? styles.pathCardActive
                  : isReady
                    ? styles.pathCardReady
                    : isStandby || isLoggedOut
                      ? styles.pathCardStandby
                      : styles.pathCardUnavailable;

                return (
                  <Tooltip
                    key={kind}
                    title={[t.endpoint, t.detail].filter(Boolean).join(' · ') || t.label || t.name}
                  >
                    <div className={`${styles.pathCard} ${cardClass}`}>
                      <div className={styles.pathCardTop}>
                        <span className={styles.pathTitle}>
                          <span className={styles.pathIcon}>{transportIcon(kind)}</span>
                          <span>{t.label || t.name}</span>
                        </span>
                        <span className={styles.pathStateTag}>{stateBadgeText(t)}</span>
                      </div>
                      <div className={styles.pathCardMeta}>
                        {t.rttMs && t.rttMs > 0 ? <span>{t.rttMs} ms</span> : null}
                        {t.throughputBps && t.throughputBps > 0 ? (
                          <span>{formatThroughput(t.throughputBps)}</span>
                        ) : null}
                        <span className={styles.pathDetail}>{t.detail || t.endpoint || '-'}</span>
                      </div>
                      {['tailscale', 'ssh-tunnel', 'server-relay', 'fabric-relay', 'rendezvous'].includes(kind) ? (
                        <Select
                          size="small"
                          aria-label={`${t.label || t.name} Server 配置`}
                          placeholder={['fabric-relay','rendezvous'].includes(kind) ? '绑定协调 Server' : '绑定 Server 配置'}
                          allowClear
                          style={{ width: '100%', marginTop: 8 }}
                          disabled={savingSettings || !settings}
                          value={settings?.transportProfiles?.[kind] || undefined}
                          options={servers.map((server) => ({ label: server.label, value: server.id }))}
                          onChange={(value: string | undefined) => void onPatchSettings({
                            transportProfiles: { ...settings?.transportProfiles, [kind]: value || '' }
                          }, `已更新 ${t.label || t.name} 的 Server 配置`)}
                        />
                      ) : null}
                    </div>
                  </Tooltip>
                );
              })}
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}

import { Tag, Tooltip } from 'antd';
import { CloudServerOutlined, DesktopOutlined } from '@ant-design/icons';
import { useActiveServerContext } from '@/services/server-context';
import { resolveServerOSFamily, ServerPlatformIcon } from './ServerPlatformBadge';
import styles from './ControlPlaneProfileSelect.module.css';

/* 顶部当前 server 徽标（R1）：始终显示"数据来自哪台 server"，附带宿主平台图标与版本提示。 */
export default function CurrentServerBadge() {
  const ctx = useActiveServerContext();
  if (!ctx.profile) {
    return (
      <Tooltip title="尚未配置 Server">
        <Tag icon={<DesktopOutlined />} className={styles.badge}>未连接</Tag>
      </Tooltip>
    );
  }
  const info = ctx.profile.serverInfo;
  const osFamily = resolveServerOSFamily(info);
  const verSuffix = info?.aihVersion ? ` v${info.aihVersion.replace(/^v/i, '')}` : '';
  const detailTitle = [
    ctx.isLocal ? '本机 Server' : `远端 Server：${ctx.endpoint}`,
    info?.osName ? `${info.osName}${info.arch ? ` (${info.arch})` : ''}` : '',
    info?.aihVersion ? `AIH v${info.aihVersion.replace(/^v/i, '')}` : '',
    info?.hostname || ''
  ].filter(Boolean).join(' · ');

  if (ctx.isLocal) {
    const icon = osFamily !== 'unknown'
      ? <ServerPlatformIcon family={osFamily} size={12} />
      : <DesktopOutlined />;
    return (
      <Tooltip title={detailTitle}>
        <Tag icon={icon} color="default" className={styles.badge}>
          本机{verSuffix}
        </Tag>
      </Tooltip>
    );
  }
  const shortName = ctx.displayName;
  const remoteIcon = osFamily !== 'unknown'
    ? <ServerPlatformIcon family={osFamily} size={12} />
    : <CloudServerOutlined />;
  return (
    <Tooltip title={detailTitle}>
      <Tag
        icon={remoteIcon}
        color="processing"
        className={`${styles.badge} ${styles.badgeRemote}`}
      >
        远端 · {shortName}{verSuffix}
      </Tag>
    </Tooltip>
  );
}

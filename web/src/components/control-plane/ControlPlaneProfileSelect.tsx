import { isSameServerOrigin } from '@/services/webui-auth-transport';
import { useEffect, useMemo, useState } from 'react';
import { Dropdown, message } from 'antd';
import type { MenuProps } from 'antd';
import { CloudServerOutlined, DesktopOutlined, DownOutlined, SettingOutlined } from '@ant-design/icons';
import {
  addActiveControlPlaneProfileChangeListener,
  resolveActiveControlPlaneProfile,
  resolveCurrentControlPlaneProfile,
  selectCurrentControlPlaneProfile,
  syncCurrentControlPlaneProfile
} from '@/services/control-plane-selection';
import {
  addControlPlaneProfilesChangeListener,
  isControlPlaneProfileReady,
  listControlPlaneProfiles,
  syncSharedControlPlaneProfiles
} from '@/services/control-plane-profiles';
import type { ControlPlaneProfile } from '@/types';
import { buildServerRouteRows } from '@/services/server-route-presentation';
import { buildAppHref } from '@/services/app-navigation';
import styles from './ControlPlaneProfileSelect.module.css';

type ControlPlaneProfileSelectSize = 'default' | 'compact';
const DEFAULT_MANAGE_HREF = buildAppHref('/servers');

interface ControlPlaneProfileSelectProps {
  id?: string;
  activeProfileId?: string;
  label?: string;
  ariaLabel?: string;
  disabled?: boolean;
  size?: ControlPlaneProfileSelectSize;
  collapsed?: boolean;
  className?: string;
  selectClassName?: string;
  manageHref?: string;
  manageLabel?: string;
  emptyLabel?: string;
  showManageLink?: boolean;
  showSummary?: boolean;
  testId?: string;
  onChange?: (profile: ControlPlaneProfile | null, profileId: string) => void;
}

// Go 账号 Preview 不应初始化正式 Node Server profile 同步器。
const isGoAccountsPreview = process.env.AIH_GO_ACCOUNTS_PREVIEW === '1';

function joinClassNames(...items: Array<string | undefined | false>) {
  return items.filter(Boolean).join(' ');
}

function getWindowEventTarget() {
  if (typeof window === 'undefined') return null;
  if (typeof window.addEventListener !== 'function') return null;
  if (typeof window.removeEventListener !== 'function') return null;
  return window;
}

function getProfileLabel(profile: ControlPlaneProfile, logicalName?: string) {
  const name = String(logicalName || profile.name || profile.endpoint || profile.id).trim();
  if (profile.state === 'ready') return name;
  const state = profile.state === 'degraded'
    ? '异常'
    : '离线';
  return `${name} (${state})`;
}

function isLocalProfileEndpoint(endpoint?: string) {
  if (typeof window === 'undefined') return false;
  return isSameServerOrigin(String(endpoint || ''), window.location.origin);
}

// 显示已配置的设备名，回环隧道不能按主机名误标为本机。
function getProfileShortName(profile: ControlPlaneProfile | null, logicalName?: string) {
  if (!profile) return '未连接';
  if (isLocalProfileEndpoint(profile.endpoint)) return '本机';
  return `远端 · ${String(logicalName || profile.name || profile.endpoint || profile.id)}`;
}

function resolveProfileSelection(profiles: ControlPlaneProfile[], activeProfileId?: string) {
  return activeProfileId
    ? resolveActiveControlPlaneProfile(profiles, activeProfileId).profileId
    : resolveCurrentControlPlaneProfile(profiles).profileId;
}

export default function ControlPlaneProfileSelect(props: ControlPlaneProfileSelectProps) {
  if (isGoAccountsPreview) return null;
  return <ControlPlaneProfileSelectBody {...props} />;
}

function ControlPlaneProfileSelectBody({
  activeProfileId = '',
  ariaLabel = '切换 Server',
  disabled = false,
  size = 'default',
  collapsed = false,
  className,
  manageHref = DEFAULT_MANAGE_HREF,
  manageLabel = '配置服务器',
  emptyLabel = '添加 Server',
  showManageLink = true,
  testId = 'control-plane-profile-select',
  onChange
}: ControlPlaneProfileSelectProps) {
  const [profiles, setProfiles] = useState<ControlPlaneProfile[]>(() => listControlPlaneProfiles());
  const [selectedProfileId, setSelectedProfileId] = useState(() => (
    resolveProfileSelection(listControlPlaneProfiles(), activeProfileId)
  ));

  const selectedProfile = useMemo(() => (
    profiles.find((profile) => profile.id === selectedProfileId) || null
  ), [profiles, selectedProfileId]);
  const serverRows = useMemo(
    () => buildServerRouteRows(profiles, selectedProfileId),
    [profiles, selectedProfileId]
  );
  const selectedRow = useMemo(
    () => serverRows.find((row) => row.profileIds.includes(selectedProfileId)) || null,
    [serverRows, selectedProfileId]
  );

  useEffect(() => {
    setSelectedProfileId((current) => {
      const nextProfileId = resolveProfileSelection(profiles, activeProfileId);
      return current === nextProfileId ? current : nextProfileId;
    });
  }, [activeProfileId, profiles]);

  useEffect(() => {
    const refreshProfiles = (nextActiveProfileId = activeProfileId) => {
      const nextProfiles = listControlPlaneProfiles();
      setProfiles(nextProfiles);
      const nextProfileId = nextActiveProfileId
        ? resolveProfileSelection(nextProfiles, nextActiveProfileId)
        : syncCurrentControlPlaneProfile(nextProfiles).profileId;
      setSelectedProfileId(nextProfileId);
    };
    const unsubscribe = addActiveControlPlaneProfileChangeListener(() => {
      // A default change from another tab must not replace this tab's explicit selection.
      refreshProfiles();
    });
    const unsubscribeProfiles = addControlPlaneProfilesChangeListener(() => {
      refreshProfiles();
    });
    const eventTarget = getWindowEventTarget();
    const handleRefresh = () => refreshProfiles();
    eventTarget?.addEventListener('focus', handleRefresh);
    // 全局同步共享 profile：切换器在任意页面挂载时都从 server 拉齐 profile 列表，
    // 避免"只在 Server Setup 页才同步"导致其它页只有 1 个 profile、切换器禁用。
    syncSharedControlPlaneProfiles().then(() => refreshProfiles()).catch(() => {});
    return () => {
      eventTarget?.removeEventListener('focus', handleRefresh);
      unsubscribe();
      unsubscribeProfiles();
    };
  }, [activeProfileId]);

  const renderGear = () => (
    showManageLink ? (
      <a
        className={styles.gear}
        href={manageHref}
        title={manageLabel}
        aria-label={manageLabel}
      >
        <SettingOutlined />
      </a>
    ) : null
  );

  if (profiles.length === 0) {
    if (collapsed) {
      return (
        <div className={joinClassNames(styles.root, styles.collapsedRoot, className)}>
          <a
            className={styles.collapsedBtn}
            href={manageHref}
            title={emptyLabel}
            aria-label={emptyLabel}
          >
            <DesktopOutlined className={styles.serverIcon} />
            <span className={joinClassNames(styles.collapsedStatusDot, styles.statusAttention)} aria-hidden="true" />
          </a>
        </div>
      );
    }
    return (
      <div className={joinClassNames(styles.root, size === 'compact' && styles.compact, className)}>
        <a className={styles.addLink} href={manageHref} title={emptyLabel} aria-label={emptyLabel}>
          <span className={joinClassNames(styles.statusDot, styles.statusAttention)} aria-hidden="true" />
          <span className={styles.serverName}>{emptyLabel}</span>
        </a>
        {renderGear()}
      </div>
    );
  }

  const isLocal = isLocalProfileEndpoint(selectedRow?.profile.endpoint || selectedProfile?.endpoint);
  const canSwitch = !disabled && serverRows.length >= 2;
  const menuItems: MenuProps['items'] = serverRows.map((row) => ({
    key: row.profile.id,
    icon: isLocalProfileEndpoint(row.profile.endpoint) ? <DesktopOutlined /> : <CloudServerOutlined />,
    label: getProfileLabel(row.profile, row.logicalName)
  }));

  const handleSelect = async (nextId: string) => {
    try {
      const resolution = await selectCurrentControlPlaneProfile(profiles, nextId);
      setSelectedProfileId(resolution.profileId);
      onChange?.(resolution.profile, resolution.profileId);
    } catch (error) {
      const source = error as { code?: unknown; message?: unknown };
      message.error(String(source?.code || source?.message || '切换 Server 失败'));
    }
  };

  if (collapsed) {
    const collapsedMenuItems: MenuProps['items'] = showManageLink
      ? [
        ...menuItems,
        { type: 'divider' },
        {
          key: '__manage_servers__',
          icon: <SettingOutlined />,
          label: manageLabel
        }
      ]
      : menuItems;
    const collapsedTitle = `${getProfileShortName(selectedProfile, selectedRow?.logicalName)}${selectedProfile?.endpoint ? ` · ${selectedProfile.endpoint}` : ''}`;

    return (
      <div className={joinClassNames(styles.root, styles.collapsedRoot, className)}>
        <Dropdown
          trigger={['click']}
          disabled={disabled}
          placement="topRight"
          rootClassName={styles.menu}
          menu={{
            items: collapsedMenuItems,
            selectedKeys: [selectedProfileId],
            onClick: ({ key }) => {
              if (String(key) === '__manage_servers__') {
                if (typeof window !== 'undefined') window.location.assign(manageHref);
                return;
              }
              void handleSelect(String(key));
            }
          }}
        >
          <button
            type="button"
            className={styles.collapsedBtn}
            disabled={disabled}
            title={collapsedTitle}
            aria-label={ariaLabel}
            data-testid={testId}
          >
            {isLocal ? (
              <DesktopOutlined className={styles.serverIcon} />
            ) : (
              <CloudServerOutlined className={styles.serverIcon} />
            )}
            <span
              className={joinClassNames(
                styles.collapsedStatusDot,
                isControlPlaneProfileReady(selectedProfile) ? styles.statusReady : styles.statusAttention
              )}
              aria-hidden="true"
            />
          </button>
        </Dropdown>
      </div>
    );
  }

  return (
    <div className={joinClassNames(styles.root, size === 'compact' && styles.compact, className)}>
      <Dropdown
        trigger={['click']}
        disabled={!canSwitch}
        placement="topLeft"
        rootClassName={styles.menu}
        menu={{
          items: menuItems,
          selectedKeys: [selectedProfileId],
          onClick: ({ key }) => handleSelect(String(key))
        }}
      >
        <button
          type="button"
          className={styles.trigger}
          disabled={!canSwitch}
          title={selectedProfile?.endpoint || undefined}
          aria-label={ariaLabel}
          data-testid={testId}
        >
          <span
            className={joinClassNames(
              styles.statusDot,
              isControlPlaneProfileReady(selectedProfile) ? styles.statusReady : styles.statusAttention
            )}
            aria-hidden="true"
          />
          {isLocal ? (
            <DesktopOutlined className={styles.serverIcon} />
          ) : (
            <CloudServerOutlined className={styles.serverIcon} />
          )}
          <span className={styles.serverName}>{getProfileShortName(selectedProfile, selectedRow?.logicalName)}</span>
          {canSwitch ? <DownOutlined className={styles.caret} /> : null}
        </button>
      </Dropdown>
      {renderGear()}
    </div>
  );
}

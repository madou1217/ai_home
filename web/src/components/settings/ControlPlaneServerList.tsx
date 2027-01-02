import { useState, type ReactNode } from 'react';
import { Card, Dropdown, Modal, Space } from 'antd';
import { DeleteOutlined, EditOutlined, ExportOutlined, InfoCircleOutlined, KeyOutlined, LinkOutlined, MoreOutlined, ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import { isControlPlaneManagementKeyConfigured } from '@/services/control-plane-profiles';
import { buildServerScopedAppHref } from '@/services/app-navigation';
import type { ControlPlaneProfile } from '@/types';
import {
  resolveProfileLifecycle,
  summarizeControlPlaneServerMetrics
} from '@/components/control-plane/server-list-presentation';
import type { ServerRouteRow } from '@/services/server-route-presentation';
import ServerRouteChip from '@/components/control-plane/ServerRouteChip';
import {
  resolveServerOSFamily,
  ServerPlatformIcon,
  ServerTelemetryDrawer,
  ServerTelemetryStrip
} from '@/components/control-plane/ServerPlatformBadge';
import './ControlPlaneServerList.css';

interface ControlPlaneServerListProps {
  rows: ServerRouteRow[];
  activeControlPlaneId: string;
  checkingControlPlaneId: string;
  onSelect: (profileId: string) => void;
  onRefresh: (profile: ControlPlaneProfile) => void;
  onRemove: (profileId: string) => void;
  onAuthorize: (profile: ControlPlaneProfile) => void;
  onRemoveRoute: (profileId: string, routeId: string) => void;
}

function buildMetricsNodes(profile: ControlPlaneProfile): ReactNode[] {
  const { unavailable, cachedSummary, accounts, sessions } = summarizeControlPlaneServerMetrics(profile);

  if (unavailable) {
    return [
      <span key="unavailable" className="cp-footer-pending">
        数据无法获取
        {cachedSummary && <> · 上次缓存：{cachedSummary}</>}
      </span>
    ];
  }

  return [
    accounts && (
      <span key="accounts">
        账号 <b>{accounts.active}/{accounts.total}</b>
        {accounts.schedulable > 0 ? `（${accounts.schedulable} 可调度）` : ''}
      </span>
    ),
    sessions !== null && (
      <span key="sessions">会话 <b>{sessions}</b></span>
    )
  ].filter(Boolean);
}

function confirmRemoveServerRoutes(
  profileId: string,
  routes: ServerRouteRow['routes'],
  onRemoveRoute: (profileId: string, routeId: string) => void
) {
  if (routes.length === 0) return;
  Modal.confirm({
    title: routes.length === 1 ? '移除这条通道？' : `移除这 ${routes.length} 条通道？`,
    content: routes.map((route) => `${route.channelLabel || route.kindLabel} · ${route.endpointLabel}`).join('；'),
    okText: '移除',
    okButtonProps: { danger: true },
    cancelText: '取消',
    onOk: () => {
      routes.forEach((route) => onRemoveRoute(profileId, route.id));
    }
  });
}

function ServerCardActions({
  row,
  active,
  checking,
  onSelect,
  onRefresh,
  onInspect,
  onRemove,
  onAuthorize,
  onRemoveRoute
}: {
  row: ServerRouteRow;
  active: boolean;
  checking: boolean;
  onSelect: (profileId: string) => void;
  onRefresh: (profile: ControlPlaneProfile) => void;
  onInspect: (profile: ControlPlaneProfile) => void;
  onRemove: (profileId: string) => void;
  onAuthorize: (profile: ControlPlaneProfile) => void;
  onRemoveRoute: (profileId: string, routeId: string) => void;
}) {
  const { profile, authorizationPending } = row;
  const offlineRoutes = row.routes.filter((route) => route.healthColor === 'red' || route.healthLabel.includes('离线'));
  return (
    <Space size={6} wrap>
      {authorizationPending ? (
        <Button size="small" type="primary" icon={<KeyOutlined />} onClick={() => onAuthorize(profile)}>
          授权
        </Button>
      ) : (
        <>
          <Button
            size="small"
            icon={<ExportOutlined />}
            href={buildServerScopedAppHref('/dashboard', profile.id)}
            target="_blank"
            rel="noopener noreferrer"
          >
            打开
          </Button>
          <Button
            size="small"
            icon={<InfoCircleOutlined />}
            onClick={() => onInspect(profile)}
          >
            系统与配置
          </Button>
          {active ? (
            <span className="cp-current-badge">当前生效</span>
          ) : (
            <Button size="small" icon={<LinkOutlined />} onClick={() => onSelect(profile.id)}>设为当前</Button>
          )}
          <Button
            size="small"
            icon={<ReloadOutlined />}
            loading={checking}
            onClick={() => onRefresh(profile)}
            aria-label="探测同步"
          />
        </>
      )}
      <Dropdown
        trigger={['click']}
        menu={{
          items: [
            // 编辑入口：复用授权弹窗（它已支持改 endpoint / 名称 / managementKey）。
            // 换 key 是刚需 —— 服务端轮换 managementKey 后，已保存的 server 不该因此作废。
            { key: 'edit', label: '编辑', icon: <EditOutlined /> },
            ...(offlineRoutes.length > 0 ? [{
              key: 'prune-offline',
              danger: true,
              label: `清理离线通道（${offlineRoutes.length}）`,
              icon: <DeleteOutlined />
            }] : []),
            { key: 'remove', danger: true, label: '移除', icon: <DeleteOutlined /> }
          ],
          onClick: ({ key }) => {
            if (key === 'edit') onAuthorize(profile);
            if (key === 'prune-offline') confirmRemoveServerRoutes(profile.id, offlineRoutes, onRemoveRoute);
            if (key === 'remove') onRemove(profile.id);
          }
        }}
      >
        <Button size="small" icon={<MoreOutlined />} aria-label="更多操作" />
      </Dropdown>
    </Space>
  );
}

export default function ControlPlaneServerList({
  rows,
  activeControlPlaneId,
  checkingControlPlaneId,
  onSelect,
  onRefresh,
  onRemove,
  onAuthorize,
  onRemoveRoute
}: ControlPlaneServerListProps) {
  const [inspectingProfile, setInspectingProfile] = useState<ControlPlaneProfile | null>(null);
  return (
    <>
    <div className="cp-server-list aih-stagger">
      {rows.map((row) => {
        const { profile, authorizationPending } = row;
        const active = row.profileIds.includes(activeControlPlaneId);
        const checking = row.profileIds.includes(checkingControlPlaneId);
        const lifecycle = resolveProfileLifecycle(profile, {
          active,
          probing: checking,
          authorizationPending
        });
        const name = row.logicalName || profile.name || profile.endpoint;
        const osFamily = resolveServerOSFamily(profile.serverInfo);
        return (
          <Card
            key={row.stableServerId}
            size="small"
            bordered={false}
            data-server-state={active ? 'active' : authorizationPending ? 'pending' : 'idle'}
            className={`cp-server-card hud-panel hud-panel--sm${active ? ' cp-server-card--active' : ''}`}
          >
            <div className="cp-server-card-head">
              <div className="cp-server-card-title">
                <Space size={6} wrap>
                  <SettingStatusTag
                    status={lifecycle.tagStatus}
                    label={lifecycle.label}
                    detail={profile.lastError || undefined}
                    compact
                  />
                  {osFamily !== 'unknown' && <ServerPlatformIcon family={osFamily} size={15} />}
                  <span className="cp-server-card-name" title={name}>{name}</span>
                  {!authorizationPending && isControlPlaneManagementKeyConfigured(profile) && (
                    <span className="cp-key-configured">Key 已保存</span>
                  )}
                </Space>
                <div className="cp-server-meta">
                  <span>{row.stableServerId}</span>
                  {row.routes.length > 1 ? <span>{row.routes.length} 条通道</span> : null}
                  <span title="显式 Server 参数">server={profile.id}</span>
                  {profile.lastError && <span className="cp-server-error">{profile.lastError}</span>}
                </div>
              </div>
              <div className="cp-server-card-actions">
                <ServerCardActions
                  row={row}
                  active={active}
                  checking={checking}
                  onSelect={onSelect}
                  onRefresh={onRefresh}
                  onInspect={setInspectingProfile}
                  onRemove={onRemove}
                  onAuthorize={onAuthorize}
                  onRemoveRoute={onRemoveRoute}
                />
              </div>
            </div>

            {!authorizationPending && profile.serverInfo && (
              <ServerTelemetryStrip info={profile.serverInfo} />
            )}

            {row.routes.length > 0 && (
              <div className="cp-route-row">
                {row.routes.map((route) => (
                  <ServerRouteChip
                    key={route.id}
                    route={route}
                    onRemove={(target) => confirmRemoveServerRoutes(profile.id, [target], onRemoveRoute)}
                  />
                ))}
              </div>
            )}

            <div className="cp-server-card-footer">
              {authorizationPending ? (
                <span className="cp-footer-pending">输入 Management Key 后即可连接</span>
              ) : (
                buildMetricsNodes(profile)
              )}
            </div>
          </Card>
        );
      })}
    </div>
    <ServerTelemetryDrawer
      profile={inspectingProfile}
      open={Boolean(inspectingProfile)}
      onClose={() => setInspectingProfile(null)}
    />
    </>
  );
}

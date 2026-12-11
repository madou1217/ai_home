import { EditOutlined } from '@ant-design/icons';
import { Space, Tag, Tooltip } from 'antd';
import Button from '@/components/ui/AppButton';
import type { Account, ManagedAppItem } from '@/types';
import AppInstallSourceSelector from './AppInstallSourceSelector';
import InstallLifecycleAction from './InstallLifecycleAction';
import ManagedAppIcon from './ManagedAppIcon';
import ManagedAppAccountActions, { type ManagedAppLaunchTarget } from './ManagedAppAccountActions';
import ManagedResourceCard, { type ManagedResourceStatusBadge } from './ManagedResourceCard';
import {
  getAppAdvancedEntryLabel,
  getAppCurrentVersion,
  getManagedAppWarning,
  hasExistingAppConfig as hasExistingConfig
} from './managed-app-presentation';

export interface ManagedAppCardProps {
  app: ManagedAppItem;
  busyAction?: 'install' | 'update' | 'uninstall';
  checkingUpdate?: boolean;
  accounts: Account[];
  runningAccountPids: Record<string, number[]>;
  runningCliAccountPids: Record<string, number[]>;
  onAction: (app: ManagedAppItem, action: 'install' | 'update' | 'uninstall') => void;
  onCheckUpdate: (app: ManagedAppItem) => void;
  onSourceSaved: () => Promise<void>;
  onOpenApp: (app: ManagedAppLaunchTarget, accountRef?: string, unscoped?: boolean) => void;
  onCloseApp: (app: ManagedAppLaunchTarget, accountRef: string) => void;
  onEditConfig: (app: ManagedAppItem) => void;
}

function resolveAppStatusBadge(
  app: ManagedAppItem,
  busyAction: ManagedAppCardProps['busyAction']
): ManagedResourceStatusBadge {
  if (busyAction === 'install') return { status: 'saving', label: '安装中' };
  if (busyAction === 'update') return { status: 'saving', label: '更新中' };
  if (busyAction === 'uninstall') return { status: 'saving', label: '卸载中' };
  if (app.source === 'plugin' && app.availabilityError) return { status: 'unset', label: '状态待确认' };
  if (app.installed) {
    return { status: 'saved', label: '已安装' };
  }
  return { status: 'unset', label: '未安装' };
}

export default function ManagedAppCard({
  app,
  busyAction,
  checkingUpdate,
  accounts,
  runningAccountPids,
  runningCliAccountPids,
  onAction,
  onCheckUpdate,
  onSourceSaved,
  onOpenApp,
  onCloseApp,
  onEditConfig
}: ManagedAppCardProps) {
  const canInstall = Boolean(app.installAvailable) && !(app.source === 'plugin' && app.availabilityError);
  const existingConfig = hasExistingConfig(app);
  const configFileCount = Math.max(0, Number(app.configFileCount) || 0);
  const canOpenAdvanced = app.permissionSupported === true || configFileCount > 0;
  const warning = getManagedAppWarning(app);
  const currentVersion = getAppCurrentVersion(app);
  const statusBadge = resolveAppStatusBadge(app, busyAction);

  const badges = (
    <>
      {app.installed && app.hookSupported ? (
        <Tag color={app.hookInstalled ? 'success' : 'default'}>
          {app.hookInstalled ? '即时刷新已启用' : '即时刷新未启用'}
        </Tag>
      ) : null}
    </>
  );

  const details = [
    {
      label: '当前版本',
      value: currentVersion,
      muted: !app.installed
    },
    ...(app.installMethod ? [{
      label: '安装方式',
      value: <AppInstallSourceSelector app={app} busy={Boolean(busyAction) || checkingUpdate} onSaved={onSourceSaved} />
    }] : []),
    ...(app.installed ? [{
      label: '程序路径',
      value: app.cliPath || '未探测到',
      tooltip: app.cliPath || '未探测到可执行路径',
      ellipsis: true
    }] : []),
    ...(configFileCount > 0 ? [{
      label: '配置文件',
      value: `${configFileCount} 个可管理`
    }] : existingConfig ? [{
      label: '配置',
      value: `${app.configName} 已存在`
    }] : []),
  ];

  return (
    <ManagedResourceCard
      resourceId={app.id}
      name={app.name}
      installed={app.installed}
      statusBadge={statusBadge}
      badges={badges}
      icon={<ManagedAppIcon app={app} />}
      warning={warning}
      details={details}
      actions={(
        <Space size={6} wrap>
          {app.installed && (app.hostLaunchLabel || app.type === 'cli' || app.type === 'desktop') ? (
            <ManagedAppAccountActions
              app={app}
              accounts={accounts}
              runningAccountPids={runningAccountPids}
              runningCliAccountPids={runningCliAccountPids}
              disabled={Boolean(busyAction)}
              onOpen={onOpenApp}
              onClose={onCloseApp}
            />
          ) : null}
          {!app.installed && canInstall ? (
            <InstallLifecycleAction
              action="install"
              size="small"
              iconOnly
              tooltip={`安装 ${app.name}`}
              aria-label={`安装 ${app.name}`}
              loading={busyAction === 'install'}
              disabled={Boolean(busyAction)}
              onClick={() => onAction(app, 'install')}
            />
          ) : null}
          {app.installed ? (
            <>
              <InstallLifecycleAction
                action="update"
                size="small"
                iconOnly
                tooltip={`更新 ${app.name}`}
                aria-label={`更新 ${app.name}`}
                loading={checkingUpdate || busyAction === 'update'}
                disabled={Boolean(busyAction) || checkingUpdate || app.canUpdate === false}
                onClick={() => onCheckUpdate(app)}
              />
              <InstallLifecycleAction
                action="uninstall"
                size="small"
                iconOnly
                tooltip={`卸载 ${app.name}`}
                aria-label={`卸载 ${app.name}`}
                loading={busyAction === 'uninstall'}
                disabled={Boolean(busyAction) || app.canUninstall === false}
                onClick={() => onAction(app, 'uninstall')}
              />
            </>
          ) : null}
          {canOpenAdvanced ? (
            <Tooltip title={`${app.name} 高级设置：${getAppAdvancedEntryLabel(app, configFileCount)}`}>
              <Button
                size="small"
                shape="circle"
                icon={<EditOutlined />}
                aria-label={`${app.name} 高级设置`}
                onClick={() => onEditConfig(app)}
              />
            </Tooltip>
          ) : null}
        </Space>
      )}
    />
  );
}

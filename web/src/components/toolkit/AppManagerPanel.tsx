import { useMemo, useState } from 'react';
import { useActiveDeviceScope } from '@/hooks/use-device-operation-scope';
import { isPluginTargetCurrent } from '@/services/plugin-control-client';
import { message, Modal } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import HudSkeleton from '@/components/ui/HudSkeleton';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import LiquidSegmented from '@/components/ui/LiquidSegmented';
import { SettingSection } from '@/components/ui/SettingSection';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import { toolkitAPI } from '@/services/api';
import ToolkitEmptyState from './ToolkitEmptyState';
import ToolkitPanelHeader from './ToolkitPanelHeader';
import ToolkitStatusTrack from './ToolkitStatusTrack';
import ManagedAppCard from './ManagedAppCard';
import type { ManagedAppLaunchTarget } from './ManagedAppAccountActions';
import AppAdvancedSettingsModal from '@/features/toolkit/AppAdvancedSettingsModal';
import { KimiDesktopLoginModal } from '@/features/accounts/KimiDesktopLoginModal';
import {
  appInstallRequiredAction,
  desktopLoginRequiredAction
} from '@/features/app-install/launch-required-action';
import { APP_CATEGORIES, useManagedApps } from './use-managed-apps';
import { useAdoptLaunchedTerminal } from '@/features/web-terminal/use-adopt-launched-terminal';
import { resolveOrderedDirection, useSurfaceSwitch } from '@/hooks/use-surface-switch';
import { toolkitRequestError as requestError } from './request-error';

type AppManagerProps = { appIds?: string[]; embedded?: boolean };
export default function AppManagerPanel(props: AppManagerProps) {
  const scope = useActiveDeviceScope();
  return <AppManagerWorkspace key={scope} {...props} />;
}

function AppManagerWorkspace({ appIds, embedded = false }: AppManagerProps) {
  const adoptLaunchedTerminal = useAdoptLaunchedTerminal();
  const {
    target,
    data,
    accounts,
    runningAccountPids,
    runningCliAccountPids,
    loading,
    error,
    installingHooks,
    checkingUpdates,
    hookReadyCount,
    hookSupportedCount,
    fetchApps,
    refreshRunningApps,
    busyActionFor,
    checkAppUpdate,
    runAppAction,
    installHooks,
    uninstallHooks
  } = useManagedApps();
  const [category, setCategory] = useState('ALL');
  const { surfaceRef: appGridRef, switchSurface: switchAppGrid } = useSurfaceSwitch<HTMLDivElement>();
  const [advancedAppId, setAdvancedAppId] = useState('');
  const [kimiDesktopLoginTarget, setKimiDesktopLoginTarget] = useState<{
    app: ManagedAppLaunchTarget;
    accountRef: string;
  } | null>(null);

  const advancedApp = useMemo(
    () => data?.apps.find((app) => app.id === advancedAppId) || null,
    [advancedAppId, data]
  );

  const filteredApps = useMemo(() => {
    if (!data) return [];
    const scoped = appIds ? data.apps.filter(app => appIds.includes(app.id)) : data.apps;
    return category === 'ALL' ? scoped : scoped.filter(app => app.categories.includes(category));
  }, [category, data, appIds]);

  const refreshAll = () => {
    void fetchApps({ refresh: true });
  };

  const openManagedApp = async (app: ManagedAppLaunchTarget, accountRef?: string, unscoped = false) => {
    const kind = app.type === 'desktop' || app.hostLaunchLabel ? 'desktop' : 'cli';
    try {
      const response = await toolkitAPI.openManagedApp(app.id, {
        kind,
        ...(accountRef ? { accountRef } : {}),
        ...(unscoped ? { unscoped: true } : {})
      }, target);
      if (!response.ok) throw new Error(response.message || response.error || '桌面应用启动失败');
      const inWebTerminal = adoptLaunchedTerminal(response, app.name);
      message.success(inWebTerminal
        ? `${app.name} 已在 Web Terminal 中打开`
        : (response.status === 'already_running' ? `${app.name} 的该账号实例已在运行` : `${app.name} 已启动`));
      if (response.egressWarning) {
        message.warning(`ZCode 出口未生效：${response.egressWarning}`);
      }
      await refreshRunningApps();
    } catch (requestFailure: unknown) {
      if (!isPluginTargetCurrent(target)) return;
      const installAction = appInstallRequiredAction(requestFailure, {
        appId: app.id,
        provider: app.provider,
        kind
      });
      if (installAction) {
        void fetchApps({ showLoading: false, refresh: true });
        if (!installAction.installAvailable) {
          Modal.info({
            title: `无法自动安装 ${app.name}`,
            content: installAction.message || '当前平台没有可用的自动安装器，请手动安装后重试。',
            okText: '知道了'
          });
          return;
        }
        const matchedApp = data?.apps.find((item) => item.id === installAction.appId || item.id === app.id);
        if (matchedApp) {
          void runAppAction(matchedApp, 'install');
          return;
        }
        Modal.confirm({
          title: `未检测到 ${app.name}`,
          content: installAction.message || `当前主机尚未安装 ${app.name}，是否立即安装？`,
          okText: '确认安装',
          cancelText: '取消',
          onOk: async () => {
            const started = await toolkitAPI.executeAppAction(installAction.appId || app.id, 'install', kind, undefined, undefined, target);
            if (!started.ok || !started.job) throw new Error(started.error || '安装任务未创建');
            message.info(`${app.name}安装任务已提交`);
          }
        });
        return;
      }
      const loginAction = kind === 'desktop' ? desktopLoginRequiredAction(requestFailure) : null;
      if (loginAction && accountRef) {
        setKimiDesktopLoginTarget({ app, accountRef });
        if (loginAction.warn) message.warning(loginAction.message || `${app.name} 登录态需要重新托管`);
        return;
      }
      message.error(requestError(requestFailure, `${app.name} 启动失败`));
    }
  };

  const closeManagedApp = async (app: ManagedAppLaunchTarget, accountRef: string) => {
    const kind = app.type === 'desktop' || app.hostLaunchLabel ? 'desktop' : 'cli';
    try {
      const response = await toolkitAPI.openManagedApp(app.id, {
        kind,
        accountRef,
        action: 'close'
      }, target);
      if (!response.ok) throw new Error(response.message || response.error || '结束应用失败');
      message.success(kind === 'desktop' ? 'Desktop 实例已结束' : '该账号的 CLI 会话已结束');
      await refreshRunningApps();
    } catch (requestFailure: unknown) {
      if (!isPluginTargetCurrent(target)) return;
      message.error(requestError(requestFailure, kind === 'desktop' ? '结束 Desktop 失败' : '结束 CLI 会话失败'));
    }
  };

  return (
    <section className="toolkit-page toolkit-domain-panel" aria-labelledby="toolkit-apps-title">
      <ToolkitPanelHeader
        titleId="toolkit-apps-title"
        kicker="APPS & CLI"
        title={embedded ? "插件应用安装与管理" : "应用管理"}
        subtitle={embedded ? "管理此插件声明的应用；安装、更新与卸载进度显示在后台任务队列。" : "管理本机 CLI 与桌面应用安装、启停及配置。"}
        extra={(
          <Button
            icon={<ReloadOutlined />}
            loading={loading}
            onClick={refreshAll}
          >
            重新探测
          </Button>
        )}
      />

      {error ? (
        <InlineNote
          tone="error"
          description={error}
          action={<Button size="small" onClick={() => void fetchApps()}>重试</Button>}
        >
          应用清单读取失败
        </InlineNote>
      ) : null}
      {loading && !data ? (
        <HudSkeleton variant="cards" count={6} columns={3} label="正在探测主机应用清单" />
      ) : data ? (
        <div className="toolkit-panel-stack">
          {!embedded ? <ToolkitStatusTrack
            ariaLabel="应用集成状态轨道"
            items={[
              { label: '已发现', value: `${data.total} 个应用`, detail: '本机受管清单', tone: 'info' },
              { label: '安装状态', value: `${data.installedCount} 个已安装`, detail: `${data.total - data.installedCount} 个未安装`, tone: data.installedCount ? 'success' : 'neutral' },
              {
                label: '即时刷新',
                value: hookSupportedCount ? `${hookReadyCount} / ${hookSupportedCount} 已启用` : '未涉及',
                detail: hookSupportedCount ? '本地新回合即时同步到 WebUI' : '当前清单无支持项',
                tone: hookSupportedCount === 0 ? 'neutral' : hookReadyCount === hookSupportedCount ? 'success' : 'warning'
              },
            ]}
          /> : null}

          <SettingSection
            title="应用清单"
            description="按类别筛选并执行安装、更新、卸载或打开高级设置。"
            status={(
              <SettingStatusTag
                status={filteredApps.length ? 'saved' : 'unset'}
                label={`显示 ${filteredApps.length} / ${appIds ? data.apps.filter(app => appIds.includes(app.id)).length : data.total}`}
                compact
              />
            )}
          >
            <div className="toolkit-panel-section-toolbar" style={{ paddingTop: 12 }}>
              <div className="toolkit-filter-scroll">
                <LiquidSegmented
                  size="md"
                  ariaLabel="应用分类"
                  value={category}
                  onChange={(next) => {
                    const order = APP_CATEGORIES.map((item) => item.value);
                    switchAppGrid(() => setCategory(next), {
                      current: category,
                      next,
                      direction: resolveOrderedDirection(order, category, next)
                    });
                  }}
                  options={APP_CATEGORIES}
                />
              </div>
              <span className="toolkit-result-count">共 {filteredApps.length} 项</span>
            </div>

            <div ref={appGridRef} style={{ paddingBottom: 12 }}>
              {filteredApps.length ? (
                <div className="toolkit-grid aih-fade-in">
                  {filteredApps.map((app) => (
                    <ManagedAppCard
                      key={app.id}
                      app={app}
                      busyAction={busyActionFor(app)}
                      checkingUpdate={Boolean(checkingUpdates[app.id])}
                      accounts={accounts}
                      runningAccountPids={runningAccountPids}
                      runningCliAccountPids={runningCliAccountPids}
                      onAction={(target, action) => void runAppAction(target, action)}
                      onCheckUpdate={(target) => void checkAppUpdate(target)}
                      onSourceSaved={() => fetchApps({ showLoading: false, refresh: true })}
                      onOpenApp={(target, accountRef, unscoped) => void openManagedApp(target, accountRef, unscoped)}
                      onCloseApp={(target, accountRef) => void closeManagedApp(target, accountRef)}
                      onEditConfig={(target) => setAdvancedAppId(target.id)}
                    />
                  ))}
                </div>
              ) : (
                <ToolkitEmptyState
                  title={appIds ? "当前插件没有匹配此分类的应用" : "当前分类下没有应用"}
                  description="切换回全部分类可查看所有已探测到的本机应用。"
                  action={category !== 'ALL' ? (
                    <Button type="primary" size="small" onClick={() => setCategory('ALL')}>
                      查看全部应用
                    </Button>
                  ) : (
                    <Button icon={<ReloadOutlined />} size="small" onClick={refreshAll}>
                      重新探测
                    </Button>
                  )}
                />
              )}
            </div>
          </SettingSection>
        </div>
      ) : null}

      <KimiDesktopLoginModal
        open={Boolean(kimiDesktopLoginTarget)}
        accountRef={kimiDesktopLoginTarget?.accountRef || ''}
        accountLabel={accounts.find((account) => account.accountRef === kimiDesktopLoginTarget?.accountRef)?.displayName || ''}
        onClose={() => setKimiDesktopLoginTarget(null)}
        onSuccess={() => {
          const target = kimiDesktopLoginTarget;
          setKimiDesktopLoginTarget(null);
          if (target) void openManagedApp(target.app, target.accountRef);
        }}
      />

      <AppAdvancedSettingsModal
        open={Boolean(advancedApp)}
        app={advancedApp}
        busy={Boolean(advancedApp && busyActionFor(advancedApp))}
        installingHooks={installingHooks}
        onInstallHooks={(provider) => void installHooks([provider])}
        onUninstallHooks={(provider) => void uninstallHooks([provider])}
        onClose={() => setAdvancedAppId('')}
      />
    </section>
  );
}

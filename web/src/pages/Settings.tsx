import '@/components/settings/settings-shared.css';
import '@/components/ui/kpi-strip.css';
import './Settings.css';
import { useEffect, useState, type ReactNode } from 'react';
import { Tabs } from 'antd';
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { isControlPlaneProfileRefreshable } from '@/services/control-plane-profiles';
import type { ControlPlaneProfile } from '@/types';
import { useUrlTab } from '@/hooks/use-url-tab';
import PageScaffold from '@/components/ui/PageScaffold';
import PageHeaderActions from '@/components/ui/PageHeaderActions';
import BasicSettingsSection from '@/features/settings/BasicSettingsSection';
import ServiceSettingsSection from '@/features/settings/ServiceSettingsSection';
import ControlPlaneSettingsSection from '@/features/settings/ControlPlaneSettingsSection';
import DatabaseBackupSection from '@/features/settings/DatabaseBackupSection';
import { useSettingsScope } from '@/features/settings/use-upstream-429-settings-scope';
import { useControlPlaneProfilesState } from '@/features/settings/use-settings-data';
import ModelAliases from './ModelAliases';
import EffortBindingsPanel from '@/features/effort-bindings/EffortBindingsPanel';
import UpstreamErrorMappings from './UpstreamErrorMappings';
import SshHostsPanel from './SshHostsPanel';
import FailureSemantics from './FailureSemantics';
import ClientKeysPanel from './ClientKeys';
import ConcurrencyLimitsPanel from './ConcurrencyLimits';

export type SettingsSectionKey =
  | 'basic'
  | 'service'
  | 'aliases'
  | 'effort-bindings'
  | 'upstream-errors'
  | 'failure-semantics'
  | 'api-keys'
  | 'concurrency'
  | 'control-planes'
  | 'ssh-hosts'
  | 'database-backup';

interface SettingsProps {
  section?: SettingsSectionKey;
}

interface SettingsSectionItem {
  key: SettingsSectionKey;
  label: string;
  forceRender?: boolean;
  children: ReactNode;
  actions?: ReactNode;
}

const SETTINGS_PAGE_META = {
  settings: {
    code: 'CONFIG',
    title: '设置',
    description: '管理当前 Server、外观与运行参数。'
  },
  basic: {
    code: 'CONFIG',
    title: '基础设置',
    description: '管理当前 Server、粘贴阈值与本机外观。'
  },
  service: {
    code: 'SERVICE',
    title: '网关服务',
    description: '管理当前 Server 的监听、凭据、上游代理与 429 重试。'
  },
  aliases: {
    code: 'CONFIG',
    title: '网关模型别名',
    description: '管理模型展示名称与路由别名。'
  },
  'effort-bindings': {
    code: 'ROUTE',
    title: 'Effort 绑定',
    description: '可视化连线配置客户端推理档位到目标账号与目标档位的分层映射。'
  },
  'upstream-errors': {
    code: 'ROUTE',
    title: '上游错误映射',
    description: '将 Provider 错误响应映射为标准运行状态。'
  },
  'failure-semantics': {
    code: 'ROUTE',
    title: '失败与冷却',
    description: '查看状态码到失败语义与冷却策略的映射。'
  },
  'api-keys': {
    code: 'AUTH',
    title: '客户端密钥',
    description: '管理客户端 API Key 与调用统计。'
  },
  concurrency: {
    code: 'LIMITS',
    title: '限流与并发',
    description: '管理全局并发、Provider 默认与账号覆盖。'
  },
  'control-planes': {
    code: 'SERVER',
    title: 'Server 管理',
    description: '管理已保存的 AIH Server 与默认连接目标。'
  },
  'ssh-hosts': {
    code: 'SSH',
    title: 'SSH 开发机',
    description: '管理 SSH 连接与远端开发工作区。'
  },
  'database-backup': {
    code: 'DATA',
    title: '数据库备份',
    description: '统一管理 aih.db 压缩备份、健康检查、保留策略与一键恢复。'
  }
} as const;

const SETTINGS_TAB_KEYS: ReadonlyArray<SettingsSectionKey> = [
  'basic',
  'service',
  'aliases',
  'effort-bindings',
  'upstream-errors',
  'failure-semantics',
  'api-keys',
  'concurrency',
  'database-backup'
];

const Settings = (props: SettingsProps) => {
  const { scope } = useSettingsScope();
  return <DeviceSettings key={scope.generation} {...props} />;
};

const DeviceSettings = ({ section }: SettingsProps) => {
  const [activeTab, selectTab] = useUrlTab(SETTINGS_TAB_KEYS, 'basic');
  const [controlPlaneAddModalOpen, setControlPlaneAddModalOpen] = useState(false);
  const [authorizingControlPlaneId, setAuthorizingControlPlaneId] = useState('');
  const [extraActions, setExtraActions] = useState<ReactNode>(null);

  const controlPlanes = useControlPlaneProfilesState();
  useEffect(() => {
    if (section === 'control-planes') {
      void controlPlanes.loadEndpointHints();
      controlPlanes.syncSavedProfiles();
    }
  }, [section, controlPlanes.loadEndpointHints, controlPlanes.syncSavedProfiles]);

  const openAddControlPlaneModal = () => {
    setAuthorizingControlPlaneId('');
    setControlPlaneAddModalOpen(true);
  };

  const openAuthorizeControlPlaneModal = (profile: ControlPlaneProfile) => {
    setAuthorizingControlPlaneId(profile.id);
    setControlPlaneAddModalOpen(true);
  };

  const closeControlPlaneModal = () => {
    setControlPlaneAddModalOpen(false);
    setAuthorizingControlPlaneId('');
  };

  const refreshableCount = controlPlanes.logicalProfiles.filter(isControlPlaneProfileRefreshable).length;

  const controlPlanesActions = (
    <PageHeaderActions
      actions={[
        {
          key: 'refresh-all',
          label: '同步全部',
          icon: <ReloadOutlined />,
          disabled: refreshableCount === 0,
          loading: controlPlanes.refreshingAll,
          onClick: () => { void controlPlanes.refreshAllProfiles(); }
        },
        {
          key: 'add',
          label: '添加 Server',
          icon: <PlusOutlined />,
          primary: true,
          onClick: openAddControlPlaneModal
        }
      ]}
    />
  );

  const sectionItems: SettingsSectionItem[] = [
    {
      key: 'basic',
      label: '基础设置',
      children: <BasicSettingsSection />
    },
    {
      key: 'service',
      label: '网关服务',
      children: <ServiceSettingsSection />
    },
    {
      key: 'api-keys',
      label: '客户端密钥',
      children: <ClientKeysPanel />
    },
    {
      key: 'concurrency',
      label: '限流与并发',
      children: <ConcurrencyLimitsPanel />
    },
    {
      key: 'aliases',
      label: '网关模型别名',
      children: <ModelAliases />
    },
    {
      key: 'effort-bindings',
      label: 'Effort 绑定',
      children: <EffortBindingsPanel />
    },
    {
      key: 'upstream-errors',
      label: '上游错误映射',
      children: <UpstreamErrorMappings />
    },
    {
      key: 'failure-semantics',
      label: '失败与冷却',
      children: <FailureSemantics />
    },
    {
      key: 'control-planes',
      label: 'Server',
      forceRender: true,
      children: (
        <>
        <ControlPlaneSettingsSection
          profiles={controlPlanes.profiles}
          logicalProfiles={controlPlanes.logicalProfiles}
          serverRouteRows={controlPlanes.serverRouteRows}
          activeControlPlaneId={controlPlanes.activeId}
          activeControlPlaneProfile={controlPlanes.activeProfile}
          endpointHints={controlPlanes.endpointHints}
          endpointWarnings={controlPlanes.endpointWarnings}
          saving={controlPlanes.saving}
          checkingId={controlPlanes.checkingId}
          addModalOpen={controlPlaneAddModalOpen}
          authorizingId={authorizingControlPlaneId}
          onOpenAddModal={openAddControlPlaneModal}
          onOpenAuthorizeModal={openAuthorizeControlPlaneModal}
          onCloseModal={closeControlPlaneModal}
          onSaveProfile={(values) => controlPlanes.saveProfile(values, authorizingControlPlaneId)}
          onRefreshProfile={controlPlanes.refreshProfile}
          onRemoveProfile={controlPlanes.removeProfile}
          onRemoveRoute={controlPlanes.removeRoute}
          onSelectProfile={controlPlanes.selectProfile}
        />
      
        </>
        ),
      actions: controlPlanesActions
    },
    {
      key: 'ssh-hosts',
      label: 'SSH 开发机',
      children: <SshHostsPanel setActions={setExtraActions} />,
      actions: extraActions
    },
    {
      key: 'database-backup',
      label: '数据库备份',
      children: <DatabaseBackupSection />
    }
  ];

  const standaloneSection = section ? sectionItems.find((item) => item.key === section) : null;

  if (standaloneSection) {
    const meta = SETTINGS_PAGE_META[standaloneSection.key];
    return (
      <PageScaffold
        code={meta.code}
        title={meta.title}
        subTitle={meta.description}
        extra={standaloneSection.actions}
        ghost
      >
        <div className="settings-section-content">
          {standaloneSection.children}
        </div>
      </PageScaffold>
    );
  }

  return (
    <PageScaffold
      code={SETTINGS_PAGE_META.settings.code}
      title={SETTINGS_PAGE_META.settings.title}
      subTitle={SETTINGS_PAGE_META.settings.description}
      ghost
    >
      {/* 移动端（< 768px）由 web/src/mobile/pages/MobileSettings 独立渲染，桌面页不挂载。 */}
      <Tabs
        className="settings-tabs"
        activeKey={activeTab}
        destroyOnHidden
        onChange={(key) => selectTab(key as SettingsSectionKey)}
        animated={{ inkBar: true, tabPane: true }}
        items={sectionItems.filter((item) => item.key !== 'control-planes' && item.key !== 'ssh-hosts')}
      />
    </PageScaffold>
  );
};

export default Settings;

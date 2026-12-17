import { lazy, Suspense, type ReactNode } from 'react';
import { Spin } from 'antd';
import type { AihPluginDoctorContribution } from '@/types';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import PluginView from './PluginView';

const NetworkConnectorPanel = lazy(() => import('@/components/toolkit/NetworkConnectorPanel'));
const PluginRuntimePanel = lazy(() => import('@/components/toolkit/PluginRuntimePanel'));
const PluginAppManager = lazy(() => import('@/components/toolkit/PluginAppManager'));
const CertManagerPanel = lazy(() => import('@/features/cert-manager/CertManagerPanel'));
const RemoteDesktopPanel = lazy(() => import('@/features/remote-desktop/RemoteDesktopPanel'));
const PluginTranslationPanel = lazy(() => import('./PluginTranslationPanel'));

interface Props {
  pluginId: string;
  pluginName: string;
  target: WebUiTransportTarget;
  targetName: string;
  instanceId?: string;
  digest?: string;
  generation: unknown;
  viewActive: boolean;
  contributions: AihPluginDoctorContribution[];
  activity: ReactNode;
  onDiagnostics: () => void;
}

// Business adapters reuse the same authenticated operations as the domain
// pages. A network plugin is scoped by its declared contribution, never by a
// name prefix, so choosing one plugin cannot display another plugin's controls.
export default function PluginBusinessFeatures(props: Props) {
  const { pluginId, pluginName, target, targetName, instanceId, digest, contributions, activity, onDiagnostics } = props;
  const active = contributions.filter(item => item.active);
  const network = active.filter(item => item.capability === 'network.connector');
  const installers = active.filter(item => item.capability === 'app.install');
  const instances = active.some(item => item.capability === 'app.instances');
  const accountActivity = active.some(item => item.capability === 'account.activity');
  const certificates = pluginId === 'aih.cert-manager' && active.some(item => item.capability === 'command');
  const desktop = pluginId === 'remote-desktop.apps' && installers.length > 0;
  const translation = active.some(item => item.capability === 'translation.provider');
  const hasView = active.some(item => item.capability === 'ui' || item.capability === 'ui@1');
  const supported = hasView || network.length || installers.length || instances || accountActivity || certificates || translation;

  return <Suspense fallback={<div role="status"><Spin size="small" /> 正在读取插件功能…</div>}>
    <div className="apw-business-panels">
      {hasView && props.viewActive && instanceId ? <PluginView
        key={JSON.stringify([target.scopeKey, instanceId, digest, props.generation])}
        target={target} targetName={targetName} pluginId={pluginId} pluginName={pluginName}
        instanceId={instanceId} digest={digest} onDiagnostics={onDiagnostics}
      /> : null}
      {network.length > 0 ? <NetworkConnectorPanel embedded contributionIds={network.map(item => item.contributionId)} /> : null}
      {accountActivity ? activity : null}
      {instances ? <PluginRuntimePanel pluginId={pluginId} embedded /> : null}
      {certificates ? <CertManagerPanel /> : null}
      {translation ? <PluginTranslationPanel pluginId={pluginId} /> : null}
      {desktop ? <RemoteDesktopPanel /> : null}
      {installers.length > 0 ? <PluginAppManager contributionIds={installers.map(item => item.contributionId)} /> : null}
      {!supported ? <div className="apw-feature-entry" role="status">
        <h4>{active.length ? '业务界面尚未接入' : '等待插件能力加载'}</h4>
        <p>{active.length ? '此插件当前声明的能力尚无业务适配器，不能据此认定功能已可用。' : '插件已启用，但宿主还未加载可用能力。请查看加载结果后重试。'}</p>
        <button type="button" className="apw-text-action" onClick={onDiagnostics}>查看具体加载结果</button>
      </div> : null}
    </div>
  </Suspense>;
}

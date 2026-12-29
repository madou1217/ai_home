import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { history, useLocation } from '@umijs/max';
import { legacyPluginLocation } from '@/features/plugins/plugin-navigation';
import type { MobilePageProps } from '../mobile-routes';
import { HudChips, MobilePage } from '@/mobile/ui';
import { subscribeToolkitPanel, writeToolkitPanel } from '@/pages/toolkit-url-state';
import AppDeskPanel from '@/features/app-desk/AppDeskPanel';
import NativeResourcesPanel from '@/components/toolkit/NativeResourcesPanel';
import NetworkConnectorPanel from '@/components/toolkit/NetworkConnectorPanel';
import CertManagerPanel from '@/features/cert-manager/CertManagerPanel';
import EgressPoolPanel from '@/features/egress-pool/EgressPoolPanel';
import EgressUpstreamPanel from '@/features/egress-upstream/EgressUpstreamPanel';
import NetworkTrafficPanel from '@/features/network-traffic/NetworkTrafficPanel';
import GeoResourcePanel from '@/features/geo-resource/GeoResourcePanel';
import ProxyServePanel from '@/features/proxy-serve/ProxyServePanel';
import {
  DEFAULT_TOOLKIT_SECONDARY as DEFAULT_SECONDARY,
  TOOLKIT_SECTIONS as SECTIONS,
  TOOLKIT_SECTION_ITEMS as SECTION_ITEMS,
  resolveToolkitDeepLink,
  type ToolkitSection
} from '@/features/toolkit/toolkit-navigation-config';
import AppsPanel from './toolkit/AppsPanel';
import DiagnosticsPanel from './toolkit/DiagnosticsPanel';
import EnvironmentPanel from './toolkit/EnvironmentPanel';
import MirrorsPanel from './toolkit/MirrorsPanel';
import SubscriptionAggregatorPanel from './toolkit/SubscriptionAggregatorPanel';
import EdgeForwardingPanel from './toolkit/EdgeForwardingPanel';
import TerminalsPanel from './toolkit/TerminalsPanel';
import ToolsPanel from './toolkit/ToolsPanel';
import styles from './MobileToolkit.module.css';

/** Narrow windows preserve the same plugin and legacy panel links as desktop. */
function resolveInitialPanel(): { section: ToolkitSection; panel: string } {
  return resolveToolkitDeepLink(window.location.search)
    || { section: 'integration', panel: DEFAULT_SECONDARY.integration };
}

function renderPanel(panelId: string) {
  switch (panelId) {
    case 'apps':
      return <AppsPanel />;
    case 'app-desk':
      return <AppDeskPanel />;
    case 'terminals':
      return <TerminalsPanel />;
    case 'edge-forwarding':
      return <EdgeForwardingPanel />;
    case 'session-runtimes':
      return <ToolsPanel category="session-runtimes" />;
    case 'native-resources':
      return <NativeResourcesPanel />;
    case 'environment':
      return <EnvironmentPanel />;
    case 'mirrors':
      return <MirrorsPanel />;
    case 'network-access':
      return <><ToolsPanel category="network-access" /><NetworkConnectorPanel /></>;
    case 'cert-manager':
      return <CertManagerPanel />;
    case 'subscription-aggregator':
      return <SubscriptionAggregatorPanel />;
    case 'proxy-diagnostics':
      return <DiagnosticsPanel />;
    case 'proxy-serve':
      return <ProxyServePanel />;
    case 'egress-pool':
      return <EgressPoolPanel />;
    case 'egress-upstreams':
      return <EgressUpstreamPanel />;
    case 'network-traffic':
      return <NetworkTrafficPanel />;
    case 'geo-resources':
      return <GeoResourcePanel />;
    default:
      return null;
  }
}

/**
 * 开发工具（/toolkit）移动端：一级分区芯片 + 二级面板芯片，一次只挂载一个面板
 * （与桌面 destroyInactiveTabPane 一致，只请求当前面板的数据）。
 */
export default function MobileToolkit(_props: MobilePageProps) {
  const location = useLocation();
  const pluginLocation = legacyPluginLocation(location.search);
  useEffect(() => { if (pluginLocation) history.replace(pluginLocation + location.hash); }, [pluginLocation, location.hash]);
  const initial = resolveInitialPanel();
  const [section, setSection] = useState<ToolkitSection>(initial.section);
  const [selection, setSelection] = useState<Record<ToolkitSection, string>>({
    ...DEFAULT_SECONDARY,
    [initial.section]: initial.panel
  });
  const panelId = selection[section];
  const navigation = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const chips = navigation.current?.lastElementChild;
    const tab = chips?.querySelector('[aria-selected="true"]');
    if (!chips || !tab) return;
    const rail = chips.getBoundingClientRect();
    const active = tab.getBoundingClientRect();
    if (active.right > rail.right) chips.scrollLeft += active.right - rail.right;
    else if (active.left < rail.left) chips.scrollLeft -= rail.left - active.left;
  }, [panelId]);
  useEffect(() => {
    const sync = () => {
      const next = resolveInitialPanel();
      setSection(next.section);
      setSelection((current) => ({ ...current, [next.section]: next.panel }));
    };
    sync();
    return subscribeToolkitPanel(sync);
  }, [location.search]);

  if (pluginLocation) return null;
  return (
    <MobilePage lead="管理应用集成、运行环境与网络诊断工具。">
      <div className={styles.nav} ref={navigation}>
        <HudChips
          ariaLabel="开发工具分区"
          value={section}
          onChange={(key) => {
            const next = key as ToolkitSection;
            writeToolkitPanel(selection[next]);
            setSection(next);
          }}
          items={SECTIONS.map((item) => ({ key: item.key, label: item.label, icon: item.icon }))}
        />
        <HudChips
          ariaLabel={`${SECTIONS.find((item) => item.key === section)?.label || ''}二级导航`}
          value={panelId}
          onChange={(key) => {
            writeToolkitPanel(key);
            setSelection((current) => ({ ...current, [section]: key }));
          }}
          items={SECTION_ITEMS[section].map((item) => ({
            key: item.id,
            label: item.label,
            icon: item.icon
          }))}
        />
      </div>
      <div className={`${styles.panel} aih-fade-in`} key={panelId}>
        {renderPanel(panelId)}
      </div>
    </MobilePage>
  );
}

import '@/components/settings/settings-shared.css';
import '@/pages/Settings.css';
import { useSettingsScope } from '@/features/settings/use-upstream-429-settings-scope';
import ServiceSettingsSection from '@/features/settings/ServiceSettingsSection';
import DatabaseBackupSection from '@/features/settings/DatabaseBackupSection';
import ClientKeys from '@/pages/ClientKeys';
import FailureSemantics from '@/pages/FailureSemantics';
import ConcurrencyLimits from '@/pages/ConcurrencyLimits';
import { useRef } from 'react';
import type { MobilePageProps } from '@/mobile/mobile-routes';
import { HudChips, MobilePage } from '@/mobile/ui';
import { useSwitchFade } from '@/hooks/use-switch-fade';
import { useUrlTab } from '@/hooks/use-url-tab';
import AliasesPanel from './settings/AliasesPanel';
import BasicSettingsPanel from './settings/BasicSettingsPanel';
import UpstreamErrorMappingsPanel from './settings/UpstreamErrorMappingsPanel';
import styles from './settings/MobileSettings.module.css';

const SETTINGS_TAB_KEYS = ['basic', 'service', 'api-keys', 'concurrency', 'aliases', 'upstream-errors', 'failure-semantics', 'database-backup'] as const;
type SettingsTab = typeof SETTINGS_TAB_KEYS[number];

const TABS = [
  { key: 'basic', label: '基础设置' },
  { key: 'service', label: '网关服务' },
  { key: 'api-keys', label: '客户端密钥' },
  { key: 'concurrency', label: '限流与并发' },
  { key: 'aliases', label: '网关模型别名' },
  { key: 'upstream-errors', label: '上游错误映射' },
  { key: 'failure-semantics', label: '失败与冷却' },
  { key: 'database-backup', label: '数据库备份' }
];

/**
 * 移动端设置（/settings）：与桌面同样的配置分区（?tab=aliases/upstream-errors 直达）。
 * Server 管理与 SSH 开发机有独立路由（/servers、/ssh-hosts），经「更多」面板进入。
 */
export default function MobileSettings(_props: MobilePageProps) {
  const [tab, setTab] = useUrlTab(SETTINGS_TAB_KEYS, 'basic');
  const { scope } = useSettingsScope();
  const panelBodyRef = useRef<HTMLDivElement | null>(null);
  useSwitchFade(panelBodyRef, tab, { scope: 'mobile-settings-tab' });
  const panels = {
    basic: BasicSettingsPanel, service: ServiceSettingsSection, aliases: AliasesPanel,
    'api-keys': ClientKeys, concurrency: ConcurrencyLimits, 'upstream-errors': UpstreamErrorMappingsPanel,
    'failure-semantics': FailureSemantics, 'database-backup': DatabaseBackupSection
  };
  const Panel = panels[tab];
  return (
    <MobilePage lead="管理当前 Server 的网关策略与本机偏好。">
      <HudChips ariaLabel="设置分区" items={TABS} value={tab} onChange={(key) => setTab(key as SettingsTab)} />
      <div ref={panelBodyRef} className={styles.panel} role="tabpanel" aria-label={TABS.find(item => item.key === tab)?.label}>
        <Panel key={scope.generation} />
      </div>
    </MobilePage>
  );
}

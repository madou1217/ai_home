import {
  CloudServerOutlined,
  DesktopOutlined,
  PlusOutlined,
  RightOutlined
} from '@ant-design/icons';
import { history } from '@umijs/max';
import { Switch } from 'antd';
import { useState } from 'react';
import { useAppearanceSettings } from '@/features/settings/use-appearance-settings';
import LargePasteSettingCard from '@/features/chat-runtime/LargePasteSettingCard';
import AttachmentStorageCard from '@/features/settings/AttachmentStorageCard';
import SwapSettingsCard from '@/features/settings/SwapSettingsCard';
import { HudCard, HudIconButton, HudSection } from '@/mobile/ui';
import SettingRow from './SettingRow';
import ServerPickerSheet from './ServerPickerSheet';
import styles from './MobileSettings.module.css';
import {
  SERVER_SWITCH_AVAILABLE,
  getProfileShortName,
  getProfileStateLabel,
  isControlPlaneProfileReady,
  isLocalProfileEndpoint,
  useSettingsServers
} from './use-settings-servers';

export default function BasicSettingsPanel() {
  const [pickerOpen, setPickerOpen] = useState(false);
  const servers = useSettingsServers();
  const appearance = useAppearanceSettings();
  const current = servers.currentProfile;
  const currentReady = isControlPlaneProfileReady(current);

  return (
    <>
      {SERVER_SWITCH_AVAILABLE ? (
        <HudSection title="AIH Server" code="SERVER">
          <p className={styles.groupDesc}>选择或切换当前连接的 AIH Server。</p>
          {servers.profiles.length === 0 ? (
            <HudCard tone="warn" code="NO SERVER" title="尚未添加 Server">
              <HudIconButton
                icon={<PlusOutlined />}
                label="添加 Server"
                tone="primary"
                showLabel
                onClick={() => history.push('/servers')}
              />
            </HudCard>
          ) : (
            <HudCard
              code="CURRENT"
              title={getProfileShortName(current, servers.currentRow?.logicalName)}
              tone={currentReady ? 'ok' : 'warn'}
              onClick={servers.canSwitch ? () => setPickerOpen(true) : () => history.push('/servers')}
              ariaLabel={servers.canSwitch ? '切换 Server' : '配置服务器'}
              extra={current ? (
                <span className={`mhud-status ${currentReady ? 'mhud-tone--ok' : 'mhud-tone--warn'}`}>
                  <span className={`hud-led ${currentReady ? 'hud-led--ok' : 'hud-led--warn'}`} aria-hidden="true" />
                  {getProfileStateLabel(current)}
                </span>
              ) : null}
            >
              <div className={styles.serverLine}>
                {isLocalProfileEndpoint(current?.endpoint)
                  ? <DesktopOutlined className={styles.serverIcon} />
                  : <CloudServerOutlined className={styles.serverIcon} />}
                <span className={styles.serverEndpoint}>{current?.endpoint || '未连接'}</span>
                <RightOutlined className={styles.chevron} aria-hidden="true" />
              </div>
            </HudCard>
          )}
        </HudSection>
      ) : null}

      <div className={styles.desktopSettingCards}>
        <LargePasteSettingCard />
        <AttachmentStorageCard />
        <SwapSettingsCard />
      </div>

      <HudSection title="外观个性化" code="DISPLAY">
        <p className={styles.groupDesc}>HUD 显示效果与主题。</p>
        <div className={styles.group}>
          <div className={styles.groupLabel} role="presentation">HUD 显示</div>
          <SettingRow
            title="CRT 扫描线"
            subtitle="在界面上叠加 CRT 扫描线纹理"
            control={(
              <Switch
                checked={appearance.hudPrefs.crt}
                checkedChildren="ON"
                unCheckedChildren="OFF"
                aria-label="CRT 扫描线"
                onChange={(checked) => appearance.setHudPrefs({ crt: checked })}
              />
            )}
          />
          <SettingRow
            title="交互音效 SFX"
            subtitle="点击与切换时播放 Web Audio 提示音"
            control={(
              <Switch
                checked={appearance.hudPrefs.sfx}
                checkedChildren="ON"
                unCheckedChildren="MUTE"
                aria-label="交互音效 SFX"
                onChange={(checked) => appearance.setHudPrefs({ sfx: checked })}
              />
            )}
          />
          <SettingRow
            title="主题"
            subtitle={appearance.themeMode === 'dark' ? '深色 HUD（夜间）' : '日光 HUD（白天）'}
            control={(
              <Switch
                checked={appearance.themeMode === 'dark'}
                checkedChildren="深色"
                unCheckedChildren="日光"
                aria-label="主题 深色/日光"
                onChange={appearance.handleThemeModeChange}
              />
            )}
          />
        </div>
      </HudSection>

      {SERVER_SWITCH_AVAILABLE ? (
        <ServerPickerSheet
          open={pickerOpen}
          onClose={() => setPickerOpen(false)}
          rows={servers.serverRows}
          currentProfileId={servers.currentProfileId}
          switchingId={servers.switchingId}
          onSelect={servers.selectCurrent}
        />
      ) : null}
    </>
  );
}

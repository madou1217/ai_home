import { isSameServerOrigin } from '@/services/webui-auth-transport';
import { message } from 'antd';
import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  addControlPlaneProfilesChangeListener,
  isControlPlaneProfileReady,
  listControlPlaneProfiles,
  syncSharedControlPlaneProfiles
} from '@/services/control-plane-profiles';
import {
  addActiveControlPlaneProfileChangeListener,
  resolveCurrentControlPlaneProfile,
  selectCurrentControlPlaneProfile,
  syncCurrentControlPlaneProfile
} from '@/services/control-plane-selection';
import type { ControlPlaneProfile } from '@/types';
import { buildServerRouteRows } from '@/services/server-route-presentation';

// Go 账号 Preview 不初始化正式 Node Server profile 同步器（与 ControlPlaneProfileSelect 一致）。
export const SERVER_SWITCH_AVAILABLE = process.env.AIH_GO_ACCOUNTS_PREVIEW !== '1';

/** 端点与当前页面同源（localhost / ::1 归一为 127.0.0.1）即视为本机。 */
export function isLocalProfileEndpoint(endpoint?: string) {
  if (typeof window === 'undefined') return false;
  return isSameServerOrigin(String(endpoint || ''), window.location.origin);
}

/** 远端使用已配置的设备名，与桌面切换器及 CurrentServerBadge 一致。 */
export function getProfileShortName(profile: ControlPlaneProfile | null, logicalName?: string) {
  if (!profile) return '未连接';
  if (isLocalProfileEndpoint(profile.endpoint)) return '本机';
  return `远端 · ${String(logicalName || profile.name || profile.endpoint || profile.id)}`;
}

/** Server 状态短文案：ready 之外只区分异常 / 离线（与桌面切换器菜单一致）。 */
export function getProfileStateLabel(profile: ControlPlaneProfile) {
  if (profile.state === 'ready') return 'READY';
  return profile.state === 'degraded' ? '异常' : '离线';
}

export { isControlPlaneProfileReady };

/**
 * 设置页的 Server 数据：
 * - current：本标签页当前连接的 Server（ControlPlaneProfileSelect 同一套 resolve / select 逻辑）；
 */
export function useSettingsServers() {
  const [profiles, setProfiles] = useState<ControlPlaneProfile[]>(() => listControlPlaneProfiles());
  const [currentProfileId, setCurrentProfileId] = useState(() => (
    resolveCurrentControlPlaneProfile(listControlPlaneProfiles()).profileId
  ));
  const [switchingId, setSwitchingId] = useState('');

  const refresh = useCallback(() => {
    const next = listControlPlaneProfiles();
    setProfiles(next);
    setCurrentProfileId(syncCurrentControlPlaneProfile(next).profileId);
  }, []);

  useEffect(() => {
    if (!SERVER_SWITCH_AVAILABLE) return undefined;
    const unsubscribeActive = addActiveControlPlaneProfileChangeListener(() => refresh());
    const unsubscribeProfiles = addControlPlaneProfilesChangeListener(() => refresh());
    window.addEventListener('focus', refresh);
    // 与切换器一致：挂载时从 server 拉齐共享 profile 列表
    syncSharedControlPlaneProfiles().then(() => refresh()).catch(() => {});
    return () => {
      window.removeEventListener('focus', refresh);
      unsubscribeActive();
      unsubscribeProfiles();
    };
  }, [refresh]);

  const selectCurrent = useCallback(async (profileId: string) => {
    setSwitchingId(profileId);
    try {
      const resolution = await selectCurrentControlPlaneProfile(profiles, profileId);
      setCurrentProfileId(resolution.profileId);
      return true;
    } catch (error) {
      const source = error as { code?: unknown; message?: unknown };
      message.error(String(source?.code || source?.message || '切换 Server 失败'));
      return false;
    } finally {
      setSwitchingId('');
    }
  }, [profiles]);

  const serverRows = useMemo(
    () => buildServerRouteRows(profiles, currentProfileId),
    [profiles, currentProfileId]
  );
  const currentProfile = useMemo(
    () => profiles.find((profile) => profile.id === currentProfileId) || null,
    [currentProfileId, profiles]
  );
  const currentRow = useMemo(
    () => serverRows.find((row) => row.profileIds.includes(currentProfileId)) || null,
    [serverRows, currentProfileId]
  );
  return {
    profiles,
    serverRows,
    currentProfile,
    currentRow,
    currentProfileId,
    canSwitch: serverRows.length >= 2,
    switchingId,
    selectCurrent,
    refresh
  };
}

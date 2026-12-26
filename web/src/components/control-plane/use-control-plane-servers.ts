import { writeClipboardText } from '@/utils/clipboard';
import { useEffect, useState } from 'react';
import { message } from 'antd';
import { serverProfilesAPI } from '@/services/api';
import {
  addControlPlaneProfilesChangeListener,
  isControlPlaneProfileRefreshable,
  listControlPlaneProfiles,
  refreshControlPlaneDeviceState,
  refreshControlPlaneProfileStates,
  refreshControlPlaneServerProfiles,
  removeControlPlaneProfile,
  removeControlPlaneRoute,
  saveControlPlaneProfile,
  summarizeControlPlaneProfiles,
  syncSharedControlPlaneProfiles
} from '@/services/control-plane-profiles';
import {
  normalizeEndpointHintWarnings,
  resolveDefaultControlEndpoint
} from '@/services/control-plane-endpoints';
import {
  connectControlPlaneProfile,
  probeControlPlaneProfile
} from '@/services/control-plane-profile-connection';
import {
  getActiveControlPlaneProfileId,
  resolveStoredActiveControlPlaneProfile,
  selectActiveControlPlaneProfile,
  syncStoredActiveControlPlaneProfile
} from '@/services/control-plane-selection';
import { buildServerRouteRows } from '@/services/server-route-presentation';
import type { ControlPlaneEndpointHint, ControlPlaneProfile } from '@/types';

export type ControlPlaneServerFormValues = { endpoint?: string; name?: string; managementKey?: string };

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : '');

/**
 * Server 管理（/servers）的数据与操作，语义与桌面 Settings「Server 管理」分区一致：
 * 本地已保存 Server（按 stableServerId 聚合为逻辑 Server 行）、默认 Server、端点提示，
 * 以及 探测并保存 / 授权、同步、同步全部、移除、设为默认。
 */
export function useControlPlaneServers() {
  const [profiles, setProfiles] = useState<ControlPlaneProfile[]>(() => listControlPlaneProfiles());
  const [activeControlPlaneId, setActiveControlPlaneId] = useState(() => (
    resolveStoredActiveControlPlaneProfile(listControlPlaneProfiles(), getActiveControlPlaneProfileId()).profileId
  ));
  const [checkingControlPlaneId, setCheckingControlPlaneId] = useState('');
  const [refreshingAll, setRefreshingAll] = useState(false);
  const [saving, setSaving] = useState(false);
  const [probing, setProbing] = useState(false);
  const [endpointHints, setEndpointHints] = useState<ControlPlaneEndpointHint[]>([]);
  const [endpointWarnings, setEndpointWarnings] = useState<string[]>([]);

  const syncControlPlaneProfiles = (nextProfiles: ControlPlaneProfile[], preferredProfileId = '') => {
    const resolution = preferredProfileId
      ? selectActiveControlPlaneProfile(nextProfiles, preferredProfileId)
      : syncStoredActiveControlPlaneProfile(nextProfiles);
    setProfiles(nextProfiles);
    setActiveControlPlaneId(resolution.profileId);
    return resolution;
  };

  const syncSavedControlPlaneProfiles = (preferredProfileId = '') => (
    syncControlPlaneProfiles(listControlPlaneProfiles(), preferredProfileId)
  );

  useEffect(() => {
    let cancelled = false;
    serverProfilesAPI.listEndpointHints()
      .catch(() => ({ ok: false, endpoints: [], warnings: [] }))
      .then((payload) => {
        if (cancelled) return;
        const hints = payload.endpoints || [];
        setEndpointHints(hints);
        setEndpointWarnings(normalizeEndpointHintWarnings(hints, payload.warnings));
      });
    syncSavedControlPlaneProfiles();
    // Server 页必须拉取共享 profiles：否则 localStorage 会一直用旧 Key，
    // 别的 Server 即使在线也会显示 Failed to fetch / offline。
    syncSharedControlPlaneProfiles()
      .then(() => {
        if (!cancelled) syncSavedControlPlaneProfiles();
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => addControlPlaneProfilesChangeListener(() => {
    syncSavedControlPlaneProfiles(activeControlPlaneId);
  }), [activeControlPlaneId]);

  // 掉线恢复：网络回来或窗口重新可见时静默重探一次，再按 90s 周期刷新，
  // 避免页面一直停在“离线”而必须手动点“同步全部”。
  useEffect(() => {
    let cancelled = false;
    let inFlight = false;
    let lastAt = 0;
    const refreshQuietly = async () => {
      if (cancelled || inFlight) return;
      if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return;
      const now = Date.now();
      if (now - lastAt < 30000) return;
      lastAt = now;
      inFlight = true;
      try {
        const result = await refreshControlPlaneProfileStates(listControlPlaneProfiles());
        if (!cancelled) syncControlPlaneProfiles(result.profiles, getActiveControlPlaneProfileId());
      } catch (_error) {
        // 刷新失败保持上次状态，下个周期再试。
      } finally {
        inFlight = false;
      }
    };
    const onVisible = () => { if (document.visibilityState === 'visible') void refreshQuietly(); };
    window.addEventListener('online', onVisible);
    document.addEventListener('visibilitychange', onVisible);
    const timer = window.setInterval(() => { void refreshQuietly(); }, 90000);
    void refreshQuietly();
    return () => {
      cancelled = true;
      window.removeEventListener('online', onVisible);
      document.removeEventListener('visibilitychange', onVisible);
      window.clearInterval(timer);
    };
  }, []);

  /** 仅探测 Server 连通性与 Key 有效性，不写入本地配置。 */
  const probeControlPlane = async (authorizingProfileId: string, values: ControlPlaneServerFormValues) => {
    setProbing(true);
    try {
      const result = await probeControlPlaneProfile({
        profiles,
        profileId: authorizingProfileId,
        endpoint: values.endpoint,
        name: values.name,
        managementKey: values.managementKey
      });
      message.success(`探测通过：${result.endpoint}`);
      return result;
    } catch (error) {
      message.error(errorMessage(error) || 'Server 探测失败');
      return null;
    } finally {
      setProbing(false);
    }
  };

  /** 探测并保存（authorizingProfileId 为空）或授权已发现的 Server；成功返回 true。 */
  const saveControlPlane = async (authorizingProfileId: string, values: ControlPlaneServerFormValues) => {
    setSaving(true);
    try {
      const profile = await connectControlPlaneProfile({
        profiles,
        profileId: authorizingProfileId,
        endpoint: values.endpoint,
        name: values.name,
        managementKey: values.managementKey
      });
      try {
        await refreshControlPlaneDeviceState(profile);
      } catch (error) {
        await saveControlPlaneProfile({
          name: profile.name,
          stableServerId: profile.stableServerId,
          endpoint: profile.endpoint,
          routes: profile.routes,
          activeRouteId: profile.activeRouteId,
          descriptor: profile.descriptor,
          state: 'degraded',
          managementKey: profile.managementKey,
          managementKeyConfigured: profile.managementKeyConfigured,
          lastError: error instanceof Error ? error.message : 'server_refresh_failed'
        });
        await selectActiveControlPlaneProfile(listControlPlaneProfiles(), profile.id);
        syncSavedControlPlaneProfiles();
        throw error;
      }
      await selectActiveControlPlaneProfile(listControlPlaneProfiles(), profile.id);
      syncSavedControlPlaneProfiles();
      message.success('Server 已保存');
      return true;
    } catch (error) {
      message.error(errorMessage(error) || 'Server 探测失败');
      return false;
    } finally {
      setSaving(false);
    }
  };

  const refreshControlPlane = async (profile: ControlPlaneProfile) => {
    setCheckingControlPlaneId(profile.id);
    try {
      const result = await refreshControlPlaneServerProfiles(profile, { profiles });
      syncSavedControlPlaneProfiles();
      if (result.refreshed > 0) {
        message.success('Server 已同步');
      } else if (result.skipped > 0 && result.failed === 0) {
        message.error('missing_management_key');
      } else {
        message.error(errorMessage(result.lastError) || result.lastError || 'Server 探测失败');
      }
    } catch (error) {
      syncSavedControlPlaneProfiles();
      message.error(errorMessage(error) || 'Server 探测失败');
    } finally {
      setCheckingControlPlaneId('');
    }
  };

  const refreshAllControlPlanes = async () => {
    setRefreshingAll(true);
    try {
      const result = await refreshControlPlaneProfileStates(profiles);
      syncControlPlaneProfiles(result.profiles, activeControlPlaneId);
      if (result.refreshed === 0 && result.failed === 0) {
        message.info('没有可同步的 Server');
      } else if (result.failed > 0) {
        message.warning(`已同步 ${result.refreshed} 个 Server，${result.failed} 个失败`);
      } else {
        message.success(`已同步 ${result.refreshed} 个 Server`);
      }
    } catch (error) {
      message.error(errorMessage(error) || '同步 Server 失败');
    } finally {
      setRefreshingAll(false);
    }
  };

  const removeControlPlane = async (profileId: string) => {
    try {
      removeControlPlaneProfile(profileId);
      syncSavedControlPlaneProfiles();
      message.success('已移除 Server');
    } catch (error) {
      message.error(errorMessage(error) || '移除 Server 失败');
    }
  };

  // 删除单条通道（备用路径）。保存 profile 时通道只合并不删除，离线兜底地址
  // 必须用这个入口显式清掉，否则会一直挂在 Server 卡片上。
  const removeRoute = async (profileId: string, routeId: string) => {
    try {
      await removeControlPlaneRoute(profileId, routeId);
      syncSavedControlPlaneProfiles(activeControlPlaneId);
      message.success('已移除通道');
    } catch (error) {
      message.error(errorMessage(error) || '移除通道失败');
    }
  };

  const selectControlPlane = async (profileId: string) => {
    try {
      const resolution = await selectActiveControlPlaneProfile(profiles, profileId);
      setActiveControlPlaneId(resolution.profileId);
      message.success('已设置默认 Server');
    } catch (error) {
      message.error(errorMessage(error) || '切换 Server 失败');
    }
  };

  // 复制页面上已展示的 Server URL（与桌面一致）
  const copyEndpoint = async (endpoint: string) => {
    try {
      await writeClipboardText(endpoint);
      message.success('Server URL 已复制');
    } catch (error) {
      message.error(`复制失败：${errorMessage(error) || '无法写入剪贴板'}`);
    }
  };

  const serverRouteRows = buildServerRouteRows(profiles, activeControlPlaneId);
  const logicalProfiles = serverRouteRows.map((row) => row.profile);
  const overview = summarizeControlPlaneProfiles(logicalProfiles);
  const refreshableCount = logicalProfiles.filter(isControlPlaneProfileRefreshable).length;
  const activeProfile = logicalProfiles.find((profile) => profile.id === activeControlPlaneId) || null;

  return {
    profiles,
    serverRouteRows,
    logicalProfiles,
    overview,
    refreshableCount,
    activeControlPlaneId,
    activeProfile,
    checkingControlPlaneId,
    refreshingAll,
    saving,
    probing,
    endpointHints,
    endpointWarnings,
    defaultEndpoint: resolveDefaultControlEndpoint(endpointHints, ''),
    probeControlPlane,
    saveControlPlane,
    refreshControlPlane,
    refreshAllControlPlanes,
    removeControlPlane,
    removeRoute,
    selectControlPlane,
    copyEndpoint
  };
}

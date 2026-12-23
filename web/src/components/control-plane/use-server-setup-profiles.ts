import { useEffect, useState } from 'react';
import { message } from 'antd';
import {
  addControlPlaneBootstrapIssueListener,
  clearControlPlaneBootstrapIssue,
  getLastControlPlaneBootstrapIssue,
  isControlPlaneProfileReady,
  listControlPlaneProfiles,
  refreshControlPlaneDeviceState,
  refreshControlPlaneServerProfiles,
  removeControlPlaneServer,
  saveControlPlaneProfile,
  syncSharedControlPlaneProfiles,
  type ControlPlaneBootstrapIssue
} from '@/services/control-plane-profiles';
import {
  getActiveControlPlaneProfileId,
  resolveStoredActiveControlPlaneProfile,
  selectActiveControlPlaneProfile,
  syncStoredActiveControlPlaneProfile
} from '@/services/control-plane-selection';
import {
  connectControlPlaneProfile,
  probeControlPlaneProfile,
  type ProbeControlPlaneProfileResult
} from '@/services/control-plane-profile-connection';
import type { ControlPlaneProfile } from '@/types';

export type ServerSetupFormValues = {
  endpoint?: string;
  name?: string;
  managementKey?: string;
};

const MANAGEMENT_KEY_REJECTED = 'Management Key 无效或缺失，请重新授权';

export function normalizeServerSetupError(error: unknown) {
  const text = error instanceof Error && error.message ? error.message : String(error || '操作失败');
  // 管理面鉴权失败在客户端会以 control_plane_*_401 返回；直接翻译成可操作的中文提示，
  // 避免把裸错误码显示给用户。
  if (/_401$/.test(text) || text === 'unauthorized' || text === 'management_key_not_configured') {
    return MANAGEMENT_KEY_REJECTED;
  }
  return text;
}

/** 已保存 Server 的状态灯 / 文案（与首启页一致：ready / degraded / offline）。 */
export function getServerSetupProfileStatus(profile: ControlPlaneProfile) {
  if (isControlPlaneProfileReady(profile)) return { color: 'green', tone: 'ok' as const, label: '已连接' };
  if (profile.state === 'degraded') return { color: 'orange', tone: 'warn' as const, label: '失败' };
  return { color: 'default', tone: 'muted' as const, label: '未连接' };
}

export function formatServerSetupProfileDetail(profile: ControlPlaneProfile) {
  const chunks = [
    `${profile.schedulableAccountCount} 可调度账号`,
    `${profile.sessionCount} 会话`
  ];
  return chunks.join(' · ');
}

function getInitialProfiles() {
  const profiles = listControlPlaneProfiles();
  const active = resolveStoredActiveControlPlaneProfile(profiles, getActiveControlPlaneProfileId());
  return { profiles, activeProfileId: active.profileId };
}

/**
 * 首启 / 切换 Server 页（/server-setup）的数据与操作：本地已保存 Server 列表、当前 Server，
 * 以及连接（探测 + 同步 + 设为当前）、同步、移除、设为当前。桌面 ServerSetup 与移动端
 * MobileServerSetup 共用；弹窗 / 表单等视图状态由页面持有。
 */
export function useServerSetupProfiles() {
  const [initialState] = useState(getInitialProfiles);
  const [profiles, setProfiles] = useState<ControlPlaneProfile[]>(initialState.profiles);
  const [activeProfileId, setActiveProfileId] = useState(initialState.activeProfileId);
  const [checkingId, setCheckingId] = useState('');
  const [saving, setSaving] = useState(false);
  const [probing, setProbing] = useState(false);
  const [lastProbe, setLastProbe] = useState<ProbeControlPlaneProfileResult | null>(null);
  const [lastFeedback, setLastFeedback] = useState<{ tone: 'muted' | 'success' | 'error'; text: string } | null>(null);
  const [bootstrapIssue, setBootstrapIssue] = useState<ControlPlaneBootstrapIssue | null>(
    getLastControlPlaneBootstrapIssue
  );

  useEffect(() => addControlPlaneBootstrapIssueListener(setBootstrapIssue), []);

  const activeProfile = profiles.find((profile) => profile.id === activeProfileId) || null;
  const readyProfiles = profiles.filter(isControlPlaneProfileReady);
  const hasReadyServer = readyProfiles.length > 0;

  const syncProfiles = (preferredProfileId = '') => {
    const nextProfiles = listControlPlaneProfiles();
    const resolution = preferredProfileId
      ? selectActiveControlPlaneProfile(nextProfiles, preferredProfileId)
      : syncStoredActiveControlPlaneProfile(nextProfiles);
    setProfiles(nextProfiles);
    setActiveProfileId(resolution.profileId);
    return resolution;
  };

  useEffect(() => {
    let cancelled = false;
    syncSharedControlPlaneProfiles()
      .then((result) => {
        if (cancelled) return;
        const nextProfiles = result.profiles.length > 0 ? result.profiles : listControlPlaneProfiles();
        const preferredProfileId = result.activeProfileId || activeProfileId;
        const resolution = preferredProfileId
          ? selectActiveControlPlaneProfile(nextProfiles, preferredProfileId)
          : syncStoredActiveControlPlaneProfile(nextProfiles);
        setProfiles(nextProfiles);
        setActiveProfileId(resolution.profileId);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
    // 只在挂载时与共享 Server 列表对齐一次（与桌面首启页一致）
  }, []);

  const clearProbeState = () => {
    setLastProbe(null);
    setLastFeedback(null);
  };

  /**
   * 仅探测连接与 Management Key，不写入持久化配置。
   */
  const probeServer = async (
    profileId: string,
    values: ServerSetupFormValues
  ): Promise<ProbeControlPlaneProfileResult | null> => {
    setProbing(true);
    setLastFeedback(null);
    try {
      const result = await probeControlPlaneProfile({
        profiles,
        profileId,
        endpoint: values.endpoint,
        name: values.name,
        managementKey: values.managementKey
      });
      setLastProbe(result);
      const summary = [
        result.serverVersion ? `版本 ${result.serverVersion}` : '',
        `账号 ${result.activeAccountCount}/${result.accountCount}`
      ].filter(Boolean).join(' · ');
      setLastFeedback({
        tone: 'success',
        text: `探测通过（${summary}），点击保存后写入并切换为当前生效。`
      });
      return result;
    } catch (error) {
      const msg = normalizeServerSetupError(error);
      setLastProbe(null);
      setLastFeedback({ tone: 'error', text: msg });
      return null;
    } finally {
      setProbing(false);
    }
  };

  /**
   * 连接 Server：探测 + 刷新设备状态 + 设为当前。
   * 刷新失败时把 Server 记为 degraded 并仍设为当前，然后提示错误。成功返回 true。
   */
  const saveServer = async (profileId: string, values: ServerSetupFormValues): Promise<boolean> => {
    setSaving(true);
    setLastFeedback(null);
    try {
      const profile = await connectControlPlaneProfile({
        profiles,
        profileId,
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
          lastError: normalizeServerSetupError(error)
        });
        await selectActiveControlPlaneProfile(listControlPlaneProfiles(), profile.id);
        syncProfiles();
        throw error;
      }
      await selectActiveControlPlaneProfile(listControlPlaneProfiles(), profile.id);
      syncProfiles();
      clearControlPlaneBootstrapIssue();
      setLastProbe(null);
      setLastFeedback({ tone: 'success', text: `已保存并生效：${profile.endpoint}` });
      message.success('Server 已保存并设为当前生效');
      return true;
    } catch (error) {
      const msg = normalizeServerSetupError(error);
      setLastFeedback({ tone: 'error', text: msg });
      message.error(msg);
      return false;
    } finally {
      setSaving(false);
    }
  };

  const refreshProfile = async (profile: ControlPlaneProfile) => {
    setCheckingId(profile.id);
    try {
      const result = await refreshControlPlaneServerProfiles(profile, { profiles });
      const activeInGroup = activeProfileId
        ? profiles.find((item) => item.id === activeProfileId
          && item.stableServerId === profile.stableServerId)
        : null;
      const switchTargetId = activeInGroup && !result.succeededProfileIds.includes(activeProfileId)
        ? result.succeededProfileIds[0] || ''
        : '';
      if (switchTargetId) {
        const nextProfiles = result.profiles.length > 0 ? result.profiles : listControlPlaneProfiles();
        const resolution = selectActiveControlPlaneProfile(nextProfiles, switchTargetId);
        setProfiles(nextProfiles);
        setActiveProfileId(resolution.profileId);
      } else {
        syncProfiles();
      }
      if (result.refreshed > 0) {
        if (result.failed > 0) {
          message.warning(`Server 已同步 ${result.refreshed} 条通道，${result.failed} 条失败`);
        } else {
          message.success('Server 已同步');
        }
      } else if (result.skipped > 0 && result.failed === 0) {
        message.error(normalizeServerSetupError('missing_management_key'));
      } else {
        message.error(normalizeServerSetupError(result.lastError || 'Server 探测失败'));
      }
    } catch (error) {
      syncProfiles();
      message.error(normalizeServerSetupError(error));
    } finally {
      setCheckingId('');
    }
  };

  const removeProfile = async (profileId: string) => {
    try {
      removeControlPlaneServer(profileId);
      syncProfiles();
    } catch (error) {
      message.error(normalizeServerSetupError(error));
    }
  };

  const selectProfile = async (profileId: string) => {
    try {
      const resolution = await selectActiveControlPlaneProfile(profiles, profileId);
      setActiveProfileId(resolution.profileId);
    } catch (error) {
      message.error(normalizeServerSetupError(error));
    }
  };

  return {
    profiles,
    activeProfileId,
    activeProfile,
    readyProfiles,
    hasReadyServer,
    checkingId,
    saving,
    probing,
    lastProbe,
    lastFeedback,
    bootstrapIssue,
    clearProbeState,
    probeServer,
    saveServer,
    refreshProfile,
    removeProfile,
    selectProfile
  };
}

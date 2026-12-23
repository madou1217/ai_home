import { useCallback, useEffect, useState } from 'react';
import { message } from 'antd';
import { configAPI, serverProfilesAPI } from '@/services/api';
import type { ControlPlaneEndpointHint, ControlPlaneProfile, ServerConfig } from '@/types';
import {
  addControlPlaneProfilesChangeListener,
  listControlPlaneProfiles,
  refreshControlPlaneDeviceState,
  refreshControlPlaneProfileStates,
  refreshControlPlaneServerProfiles,
  removeControlPlaneServer,
  saveControlPlaneProfile
} from '@/services/control-plane-profiles';
import { normalizeEndpointHintWarnings } from '@/services/control-plane-endpoints';
import { connectControlPlaneProfile } from '@/services/control-plane-profile-connection';
import {
  getActiveControlPlaneProfileId,
  resolveStoredActiveControlPlaneProfile,
  selectActiveControlPlaneProfile,
  syncStoredActiveControlPlaneProfile
} from '@/services/control-plane-selection';
import { buildServerRouteRows } from '@/services/server-route-presentation';
import { SERVER_FORM_DEFAULTS } from './settings-config';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { saveServerConfig } from './save-server-config';
import { rotateManagementKey } from '@/services/management-key-rotation';

export interface FormSaveFeedback {
  tone: 'success' | 'error';
  text: string;
}

const getInitialControlPlaneProfiles = () => listControlPlaneProfiles();

const getInitialActiveControlPlaneId = () => (
  resolveStoredActiveControlPlaneProfile(
    listControlPlaneProfiles(),
    getActiveControlPlaneProfileId()
  ).profileId
);

/**
 * 统一规范 ServerConfig 快照，用于与表单草稿精确对比。
 */
export function normalizeServerSnapshot(config: Partial<ServerConfig> | null | undefined): ServerConfig {
  const openNetwork = Boolean(config?.openNetwork);
  return {
    host: openNetwork ? '0.0.0.0' : String(config?.host || SERVER_FORM_DEFAULTS.host).trim(),
    port: Number(config?.port ?? SERVER_FORM_DEFAULTS.port),
    openNetwork,
    apiKey: '',
    managementKey: '',
    apiKeyConfigured: Boolean(config?.apiKeyConfigured),
    managementKeyConfigured: Boolean(config?.managementKeyConfigured),
    proxyUrl: String(config?.proxyUrl || '').trim()
  };
}

export function isServerFormDirty(
  draft: Partial<ServerConfig> | null | undefined,
  saved: ServerConfig | null,
  secretBaseline?: { apiKey?: string; managementKey?: string } | null
): boolean {
  if (!saved || !draft) return false;
  const openNetwork = Boolean(draft.openNetwork);
  const host = openNetwork ? '0.0.0.0' : String(draft.host || '').trim();
  const port = Number(draft.port);
  const proxyUrl = String(draft.proxyUrl || '').trim();
  // 密钥输入框预填当前值：只有与已保存明文不同且非空才算改动，留空表示保持原值。
  const apiKey = String(draft.apiKey || '').trim();
  const managementKey = String(draft.managementKey || '').trim();
  const hasNewApiKey = apiKey !== '' && apiKey !== String(secretBaseline?.apiKey || '').trim();
  const hasNewManagementKey = managementKey !== '' && managementKey !== String(secretBaseline?.managementKey || '').trim();
  return (
    openNetwork !== saved.openNetwork
    || host !== saved.host
    || port !== saved.port
    || proxyUrl !== String(saved.proxyUrl || '').trim()
    || hasNewApiKey
    || hasNewManagementKey
  );
}

export function hasListenerChanges(
  values: Partial<ServerConfig>,
  previous: ServerConfig | null
): boolean {
  if (!previous) return false;
  const openNetwork = Boolean(values.openNetwork);
  const host = openNetwork ? '0.0.0.0' : String(values.host || '127.0.0.1').trim();
  const port = Number(values.port || SERVER_FORM_DEFAULTS.port);
  return (
    openNetwork !== previous.openNetwork
    || host !== previous.host
    || port !== previous.port
  );
}

export function useControlPlaneProfilesState() {
  const [profiles, setProfiles] = useState<ControlPlaneProfile[]>(getInitialControlPlaneProfiles);
  const [activeId, setActiveId] = useState(getInitialActiveControlPlaneId);
  const [endpointHints, setEndpointHints] = useState<ControlPlaneEndpointHint[]>([]);
  const [endpointWarnings, setEndpointWarnings] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [checkingId, setCheckingId] = useState('');
  const [refreshingAll, setRefreshingAll] = useState(false);

  const syncProfiles = useCallback((nextProfiles: ControlPlaneProfile[], preferredProfileId = '') => {
    const resolution = preferredProfileId
      ? selectActiveControlPlaneProfile(nextProfiles, preferredProfileId)
      : syncStoredActiveControlPlaneProfile(nextProfiles);
    setProfiles(nextProfiles);
    setActiveId(resolution.profileId);
    return resolution;
  }, []);

  const syncSavedProfiles = useCallback((preferredProfileId = '') => (
    syncProfiles(listControlPlaneProfiles(), preferredProfileId)
  ), [syncProfiles]);

  const loadEndpointHints = useCallback(async () => {
    const payload = await serverProfilesAPI.listEndpointHints()
      .catch(() => ({ ok: false, endpoints: [], warnings: [] }));
    const hints = payload.endpoints || [];
    setEndpointHints(hints);
    setEndpointWarnings(normalizeEndpointHintWarnings(hints, payload.warnings));
    return hints;
  }, []);

  useEffect(() => addControlPlaneProfilesChangeListener(() => {
    syncSavedProfiles();
  }), [syncSavedProfiles]);

  const saveProfile = useCallback(async (
    values: { endpoint?: string; name?: string; managementKey?: string },
    authorizingId: string
  ) => {
    setSaving(true);
    try {
      const profile = await connectControlPlaneProfile({
        profiles,
        profileId: authorizingId,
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
        syncSavedProfiles();
        throw error;
      }
      await selectActiveControlPlaneProfile(listControlPlaneProfiles(), profile.id);
      syncSavedProfiles();
      message.success('Server 已保存');
      return profile;
    } catch (error: unknown) {
      const msg = error instanceof Error ? error.message : 'Server 探测失败';
      message.error(msg);
      throw error;
    } finally {
      setSaving(false);
    }
  }, [profiles, syncSavedProfiles]);

  const refreshProfile = useCallback(async (profile: ControlPlaneProfile) => {
    setCheckingId(profile.id);
    try {
      const result = await refreshControlPlaneServerProfiles(profile, { profiles });
      const activeInGroup = activeId
        ? profiles.find((item) => item.id === activeId
          && item.stableServerId === profile.stableServerId)
        : null;
      const switchTargetId = activeInGroup && !result.succeededProfileIds.includes(activeId)
        ? result.succeededProfileIds[0] || ''
        : '';
      if (switchTargetId) {
        const nextProfiles = result.profiles.length > 0 ? result.profiles : listControlPlaneProfiles();
        syncProfiles(nextProfiles, switchTargetId);
      } else {
        syncSavedProfiles();
      }
      if (result.refreshed > 0) {
        if (result.failed > 0) {
          message.warning(`Server 已同步 ${result.refreshed} 条通道，${result.failed} 条失败`);
        } else {
          message.success('Server 已同步');
        }
      } else if (result.skipped > 0 && result.failed === 0) {
        message.error('missing_management_key');
      } else {
        message.error(result.lastError || 'Server 探测失败');
      }
    } catch (error: unknown) {
      syncSavedProfiles();
      message.error((error instanceof Error ? error.message : '') || 'Server 探测失败');
    } finally {
      setCheckingId('');
    }
  }, [profiles, activeId, syncSavedProfiles, syncProfiles]);

  const refreshAllProfiles = useCallback(async () => {
    setRefreshingAll(true);
    try {
      const result = await refreshControlPlaneProfileStates(profiles);
      syncProfiles(result.profiles, activeId);
      const refreshedServers = new Set(
        result.results
          .filter((item) => item.status === 'refreshed')
          .map((item) => item.profile.stableServerId)
      ).size;
      const failedServers = new Set(
        result.results
          .filter((item) => item.status === 'failed')
          .map((item) => item.profile.stableServerId)
      ).size;
      if (refreshedServers === 0 && failedServers === 0) {
        message.info('没有可同步的 Server');
      } else if (failedServers > 0) {
        message.warning(`已同步 ${refreshedServers} 个 Server，${failedServers} 个失败`);
      } else {
        message.success(`已同步 ${refreshedServers} 个 Server`);
      }
    } catch (error: unknown) {
      message.error(error instanceof Error ? error.message : '同步 Server 失败');
    } finally {
      setRefreshingAll(false);
    }
  }, [profiles, activeId, syncProfiles]);

  const removeProfile = useCallback(async (profileId: string) => {
    try {
      removeControlPlaneServer(profileId);
      syncSavedProfiles();
      message.success('已移除 Server');
    } catch (error: unknown) {
      message.error(error instanceof Error ? error.message : '移除 Server 失败');
    }
  }, [syncSavedProfiles]);

  const selectProfile = useCallback(async (profileId: string) => {
    try {
      const resolution = await selectActiveControlPlaneProfile(profiles, profileId);
      setActiveId(resolution.profileId);
      message.success('已切换默认 Server');
    } catch (error: unknown) {
      message.error(error instanceof Error ? error.message : '切换 Server 失败');
    }
  }, [profiles]);

  const serverRouteRows = buildServerRouteRows(profiles, activeId);
  const logicalProfiles = serverRouteRows.map((row) => row.profile);
  const activeProfile = logicalProfiles.find((profile) => profile.id === activeId) || null;

  return {
    profiles,
    logicalProfiles,
    serverRouteRows,
    activeId,
    activeProfile,
    endpointHints,
    endpointWarnings,
    saving,
    checkingId,
    refreshingAll,
    syncSavedProfiles,
    loadEndpointHints,
    saveProfile,
    refreshProfile,
    refreshAllProfiles,
    removeProfile,
    selectProfile
  };
}

export function useServiceConfigState() {
  const { target, isCurrent } = useDeviceOperationScope();
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [savedServer, setSavedServer] = useState<ServerConfig>(SERVER_FORM_DEFAULTS);
  const [serverSaving, setServerSaving] = useState(false);
  const [serverFeedback, setServerFeedback] = useState<FormSaveFeedback | null>(null);
  const [restartRequired, setRestartRequired] = useState(false);

  const loadConfig = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const config = await configAPI.getServer({ boundTarget: target });
      if (!config.host || !Number.isInteger(config.port)) throw new Error('invalid_server_config');
      if (isCurrent()) setSavedServer(normalizeServerSnapshot(config));
    } catch {
      if (isCurrent()) setLoadError('未能读取当前 Server 配置，已暂停修改。');
    } finally {
      if (isCurrent()) setLoading(false);
    }
  }, [target, isCurrent]);

  const ensureWritable = () => {
    if (loading || loadError || serverSaving || !isCurrent()) throw new Error('请重新读取当前 Server 配置');
  };

  const saveServer = async (values: ServerConfig) => {
    ensureWritable();
    setServerSaving(true);
    setServerFeedback(null);
    const needsRestart = hasListenerChanges(values, savedServer) || Boolean(values.apiKey);
    try {
      const saved = await saveServerConfig(values, savedServer, target);
      const nextSnapshot = normalizeServerSnapshot(saved);
      if (isCurrent()) {
        setSavedServer(nextSnapshot);
        if (needsRestart) setRestartRequired(true);
        setServerFeedback({ tone: 'success', text: needsRestart ? '已保存，需重启服务后生效' : '服务配置已保存' });
      }
      return nextSnapshot;
    } catch (error) {
      setServerFeedback({ tone: 'error', text: error instanceof Error ? error.message : '保存服务配置失败' });
      throw error;
    } finally {
      setServerSaving(false);
    }
  };

  const applyServerSecret = async (field: 'apiKey' | 'managementKey', value: string) => {
    ensureWritable();
    setServerSaving(true);
    setServerFeedback(null);
    try {
      if (field === 'apiKey') {
        await configAPI.updateServer({ apiKey: value }, { boundTarget: target });
        setRestartRequired(true);
        setServerFeedback({ tone: 'success', text: 'API Key 已轮换；重启服务后对外生效' });
      } else {
        await rotateManagementKey(target, value);
      }
    } catch (error) {
      setServerFeedback({ tone: 'error', text: error instanceof Error ? error.message : '轮换密钥失败' });
      throw error;
    } finally {
      setServerSaving(false);
    }
  };

  const markRestarted = useCallback(() => setRestartRequired(false), []);
  return {
    target, isCurrent, loading, loadError, savedServer, serverSaving, serverFeedback,
    restartRequired, setServerFeedback, loadConfig, saveServer, applyServerSecret, markRestarted
  };
}

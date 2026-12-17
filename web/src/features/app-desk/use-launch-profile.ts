import { useEffect, useRef, useState } from 'react';
import { message } from 'antd';
import { appDeskAPI, describeAppDeskError, extractAppDeskError, type AppDeskCapabilities, type AppDeskLaunchProfile, type LocalApp } from './app-desk-api';

export type LaunchProxyMode = 'direct' | 'default' | 'selector' | 'custom';

function settings(profile: AppDeskLaunchProfile | null, system: boolean) {
  const spec = profile?.policy?.proxy;
  const mode: LaunchProxyMode = system || spec?.kind === 'direct' ? 'direct'
    : spec?.kind === 'url' ? 'custom' : spec?.kind === 'selector' ? 'selector' : 'default';
  return {
    mode,
    url: spec?.url || '',
    selector: spec?.selector || '',
    strict: profile?.policy?.mode === 'strict_proxy',
    dnsStrict: profile?.policy?.dns === 'doh_bridge'
  };
}

function incompatible(profile: AppDeskLaunchProfile | null, system: boolean) {
  if (!profile) return '';
  const mode = profile.policy?.mode;
  const spec = profile.policy?.proxy;
  if (system && (mode !== 'direct' || spec?.kind !== 'direct')) return '此 Windows 应用无法使用原代理设置，请先重置。';
  if (!spec || !['direct', 'cooperative', 'strict_proxy'].includes(mode)
      || !['direct', 'local', 'selector', 'url'].includes(spec.kind)
      || (mode === 'direct') !== (spec.kind === 'direct')
      || (mode === 'strict_proxy' && !['proxy', 'doh_bridge'].includes(profile.policy.dns || ''))) {
    return '原网络设置不完整，请先重置。';
  }
  return '';
}

function validEndpoint(raw: string, strict: boolean, os?: string) {
  // Check the literal origin before URL normalizes empty ports, paths and
  // backslashes. The server rejects those even if the browser rewrites them.
  if (!/^(?:https?|socks5h?|socks):\/\/[^/\s@?#%\\]+\/?$/i.test(raw) || /:\/?$/.test(raw)) return false;
  try {
    const url = new URL(raw);
    if (!url.hostname || url.port === '0') return false;
    if (!strict) return true;
    return /^http:\/\/(?:localhost|127\.0\.0\.1|\[::1\]):\d+\/?$/i.test(raw)
      && (os !== 'windows' || url.hostname !== '[::1]');
  } catch {
    return false;
  }
}

// Bind each read, edit and reset to the app that initiated it. Only an
// explicit "no profile" response may load defaults; an error must not turn
// a remembered strict launch into an unguarded one.
export function useLaunchProfile(app?: LocalApp, capabilities?: AppDeskCapabilities | null) {
  const id = app?.id;
  const system = app?.proxyMode === 'system';
  const [loadedId, setLoadedId] = useState<string>();
  const [saved, setSaved] = useState<AppDeskLaunchProfile | null>(null);
  const [invalidVersion, setInvalidVersion] = useState<number>();
  const [problem, setProblem] = useState('');
  const [draft, setDraft] = useState(() => settings(null, false));
  const [remember, setRemember] = useState(true);
  const [saving, setSaving] = useState(false);
  const [reload, setReload] = useState(0);
  const generation = useRef(0);

  useEffect(() => {
    const token = ++generation.current;
    setLoadedId(undefined);
    setInvalidVersion(undefined);
    setProblem('');
    setSaved(null);
    setDraft(settings(null, system));
    setRemember(true);
    setSaving(false);
    if (id) {
      void appDeskAPI.getProfile(id).then(profile => {
        if (generation.current !== token) return;
        setSaved(profile);
        setDraft(settings(profile, system));
        setProblem(incompatible(profile, system));
        setLoadedId(id);
      }).catch((error: unknown) => {
        if (generation.current !== token) return;
        const info = extractAppDeskError(error);
        setProblem(`读取启动配置失败：${info.message}`);
        if (info.resetVersion !== undefined) {
          setInvalidVersion(info.resetVersion);
          setLoadedId(id);
        }
      });
    }
    return () => { generation.current++; };
  }, [id, system, reload]);

  const loaded = Boolean(id && id === loadedId);
  const direct = draft.mode === 'direct';
  const selector = draft.selector.trim();
  const endpoint = draft.url.trim();
  const selectorValid = Boolean(selector && !/[\r\n@?#]|:\/\//.test(selector));
  const strict = !direct && draft.strict;
  const canBridge = capabilities?.os === 'linux';
  const strictReason = app?.strictUnavailable || (capabilities?.backend === 'unavailable' ? '本机隔离后端不可用' : '');
  const customValid = validEndpoint(endpoint, strict, capabilities?.os);
  const canReset = loaded && (Boolean(saved) || invalidVersion !== undefined);
  const ready = loaded && !problem && !saving && (!system || direct)
    && (!strict || (!strictReason && (!draft.dnsStrict || canBridge)))
    && (draft.mode !== 'custom' || customValid) && (draft.mode !== 'selector' || selectorValid);
  const policy = {
    profileVersion: saved?.updatedAt ?? invalidVersion ?? 0,
    proxySelector: draft.mode === 'selector' ? selector : undefined,
    proxyUrl: draft.mode === 'custom' ? endpoint : undefined,
    networkMode: direct ? 'direct' : draft.strict ? 'strict_proxy' : 'cooperative',
    dns: !direct && draft.strict && draft.dnsStrict ? 'doh_bridge' : 'proxy'
  };

  const persist = async (reset: boolean) => {
    if (!id || !loaded || saving || (reset ? !canReset : !ready)) return;
    const token = ++generation.current;
    setSaving(true);
    try {
      let profile: AppDeskLaunchProfile | null = null;
      if (reset) await appDeskAPI.resetProfile(id, policy.profileVersion);
      else profile = await appDeskAPI.updateProfile(id, policy);
      if (generation.current !== token) return;
      setInvalidVersion(undefined);
      setSaved(profile);
      setDraft(settings(profile, system));
      setLoadedId(id);
      setProblem(incompatible(profile, system));
      message.success(reset ? '已重置启动配置' : '已保存启动配置');
    } catch (error: unknown) {
      if (generation.current !== token) return;
      if (extractAppDeskError(error).code === 'profile_changed') setReload(value => value + 1);
      message.error(describeAppDeskError(error));
    } finally {
      if (generation.current === token) setSaving(false);
    }
  };

  return {
    loaded, ready, saving, problem, canReset, canBridge, strictReason, saved: loaded ? saved : null, system, remember, setRemember,
    draft, edit: (patch: Partial<typeof draft>) => setDraft(current => ({ ...current, ...patch })),
    selectorValid, customValid, persist, retry: () => setReload(value => value + 1),
    launch: { ...policy, proxy: !direct, remember }
  };
}

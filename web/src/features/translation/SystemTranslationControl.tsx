import { useEffect, useMemo, useState } from 'react';
import { Switch, Tooltip, message } from 'antd';
import { DesktopOutlined } from '@ant-design/icons';
import AppButton from '@/components/ui/AppButton';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import type { SystemTranslationStatus, TranslationExecutionTarget } from '@/types';
import { translationAPI, resolveActiveServer } from '@/services/api';
import { ACTIVE_CONTROL_PLANE_CHANGED_EVENT } from '@/services/control-plane-selection';
import styles from './translation.module.css';
import {
  addControlPlaneProfilesChangeListener,
  isControlPlaneProfileReady,
  listControlPlaneProfiles,
} from '@/services/control-plane-profiles';
import { getTranslationTargetStatus } from './translation-targets';

interface Props {
  persistedExecutionTarget?: 'aih-server' | 'direct-provider';
}

type SystemServerTargetOption = {
  kind: 'aih-server';
  label: string;
  origin: string;
  serverId?: string;
  available: boolean;
};

function targetKey(target: Pick<SystemServerTargetOption, 'origin' | 'serverId'>) {
  return target.serverId || target.origin;
}

function executionTargetHint(target: TranslationExecutionTarget) {
  const operations = target.capabilities.operations || [];
  const operationLabel: Record<string, string> = {
    selection: '选区',
    batch: '批量',
    page: '页面',
    replace: '替换',
  };
  const operationText = operations.map((operation) => operationLabel[operation] || operation).join('、');
  const providerCount = target.providers?.filter((provider) => provider.configured).length;
  const providerText = providerCount === undefined ? '' : ` · 已配置 ${providerCount}/${target.providers?.length || 0} 个 Provider`;
  return `${target.capabilities.streaming ? '支持流式输出' : '完整结果'}${operationText ? ` · ${operationText}` : ''}${providerText}`;
}

function platformCopy(status: SystemTranslationStatus | null) {
  const platform = String(status?.platform || '').toLowerCase();
  if (platform === 'win32') return {
    title: '桌面取词',
    description: '使用全局快捷键复制选区后翻译，不需要辅助功能授权。',
    permission: '请允许 AIH Translation 使用快捷键和剪贴板。',
  };
  if (platform === 'linux') return {
    title: '桌面取词',
    description: 'Linux 独立 Lingua 客户端与 Server 托管系统取词是不同组件；网页翻译请使用扩展。',
    permission: '',
  };
  return {
    title: '系统取词',
    description: '在系统应用中选词翻译；浏览器自动划词由 Lingua 扩展处理。',
    permission: '请在系统设置 → 隐私与安全性 → 辅助功能（macOS 27 英文界面：System Settings → Privacy & Security → Device Control and Data Access），把 AIH Translation 拖进列表并打开开关。',
  };
}

function permissionErrorCopy(status: SystemTranslationStatus | null) {
  const platform = String(status?.platform || '').toLowerCase();
  if (platform === 'win32') return '无法请求 Windows 快捷键和剪贴板状态';
  if (platform === 'linux') return '当前 Server 未提供该授权操作；可使用独立 Lingua 客户端';
  return '无法打开辅助功能设置';
}

export default function SystemTranslationControl({ persistedExecutionTarget }: Props) {
  const [status, setStatus] = useState<SystemTranslationStatus | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [profileRevision, setProfileRevision] = useState(0);
  const [selectedExecutionTargetOverride, setSelectedExecutionTargetOverride] = useState<'aih-server' | 'direct-provider' | undefined>();
  const executionTargets = status?.executionTargets || [];
  const selectedExecutionTarget = selectedExecutionTargetOverride || persistedExecutionTarget || status?.executionTarget || executionTargets.find((target) => target.configured)?.id || executionTargets[0]?.id || '';
  const selectedExecutionTargetDetails = executionTargets.find((target) => target.id === selectedExecutionTarget);
  useEffect(() => {
    setSelectedExecutionTargetOverride(undefined);
  }, [persistedExecutionTarget]);
  const serverTargets = useMemo<SystemServerTargetOption[]>(() => {
    // A profile without a management key or a successful health state cannot
    // service native translation through the local proxy. Keep the list honest
    // so switching does not lead to an avoidable authorization error.
    const local: SystemServerTargetOption = {
      kind: 'aih-server',
      label: '本机 AIH Server',
      origin: window.location.origin,
      serverId: '',
      available: true,
    };
    const candidates: SystemServerTargetOption[] = [local, ...listControlPlaneProfiles()
      .filter((profile) => profile.endpoint && profile.endpoint !== window.location.origin && isControlPlaneProfileReady(profile))
      .map((profile) => ({
        kind: 'aih-server' as const,
        label: profile.name || profile.endpoint,
        // The native helper talks to its local server; the profile id selects
        // the remote server through the authenticated server proxy.
        origin: window.location.origin,
        serverId: profile.id,
        available: true,
      }))];
    const current = status?.serverTarget;
    if (current && !candidates.some((item) => targetKey(item) === targetKey(current))) {
      // Preserve a persisted selection so the control reflects reality. It is
      // disabled until the corresponding profile is configured and ready.
      candidates.push({ ...current, available: false });
    }
    const seen = new Set<string>();
    return candidates.filter((item) => {
      const key = targetKey(item);
      if (!key || seen.has(key)) return false;
      seen.add(key);
      return true;
    });
  }, [profileRevision, status?.serverTarget]);
  useEffect(() => {
    return addControlPlaneProfilesChangeListener(() => setProfileRevision((value) => value + 1));
  }, []);
  useEffect(() => {
    let disposed = false;
    const refresh = () => {
      void translationAPI.getSystemStatus().then((next) => {
        if (!disposed) {
          setStatus(next);
          setError('');
        }
      }).catch(() => { if (!disposed) setError('系统取词服务不可用'); });
    };
    refresh();
    const timer=window.setInterval(refresh,3000);
    const changed=()=>{setStatus(null);refresh();};
    window.addEventListener(ACTIVE_CONTROL_PLANE_CHANGED_EVENT,changed);
    return () => { disposed = true;window.clearInterval(timer);window.removeEventListener(ACTIVE_CONTROL_PLANE_CHANGED_EVENT,changed); };
  }, []);
  useEffect(() => {
    if (!status || resolveActiveServer().isRemote) return;
    const targets = serverTargets.map(({ available: _available, ...item }) => item);
    const current = status.serverTarget || targets[0];
    const stored = status.serverTargets || [];
    const signature = (items: typeof targets) => JSON.stringify(items.map((item) => [targetKey(item), item.label, item.origin]));
    if (!current || signature(stored) === signature(targets)) return;
    let disposed = false;
    void translationAPI.setSystemServerTarget(current, targets).then((next) => {
      if (!disposed) setStatus(next);
    }).catch(() => { if (!disposed) setError('服务目标列表同步失败，请稍后重试'); });
    return () => { disposed = true; };
  }, [serverTargets, status]);
  const alternateTargetCount = serverTargets.filter((item) => item.available && item.serverId).length;
  const copy = platformCopy(status);
  const unsupported = !status?.supported || status?.status === 'unsupported';
  const shortcut = status?.shortcut || (status?.platform === 'win32' ? 'Ctrl+Alt+T' : '⌥⌘T');
  const statusTag = error
    ? { status: 'error' as const, label: '服务异常' }
    : !status
      ? { status: 'saving' as const, label: '读取中' }
      : status.status === 'running'
        ? { status: 'applied' as const, label: '已就绪' }
        : status.status === 'permission-required'
          ? { status: 'unset' as const, label: '待授权' }
          : status.status === 'disabled'
            ? { status: 'unset' as const, label: '已关闭' }
            : { status: 'unset' as const, label: '未就绪' };
  const detailText = error
    || (!status
      ? '正在读取系统取词状态…'
      : status.status === 'running'
        ? '已应用，可使用快捷键取词翻译'
        : status.status === 'disabled'
          ? '开启后可在本机其他应用选词翻译'
          : status.detail || copy.permission);

  return (
    <div className={styles.systemControl}>
      <div className={styles.systemControlRow}>
        <Tooltip title={copy.description}>
          <span className={styles.floatingToggleLabel}><DesktopOutlined /> {copy.title}</span>
        </Tooltip>
        <Switch
          size="small"
          aria-label="系统取词"
          checked={status?.enabled || false}
          disabled={!status?.supported || unsupported}
          loading={saving}
          onChange={async (enabled) => {
            setSaving(true);
            try {
              setStatus(await translationAPI.setSystemEnabled(enabled));
              window.dispatchEvent(new Event('aih-system-translation-changed'));
            } catch (_error) { message.error('保存系统取词设置失败'); }
            finally { setSaving(false); }
          }}
        />
        <SettingStatusTag status={statusTag.status} label={statusTag.label} compact />
        {status?.supported ? <kbd className={styles.kbd}>{shortcut}</kbd> : null}
        {status?.status === 'permission-required' ? (
          <AppButton
            appVariant="quiet"
            size="small"
            onClick={() => {
              void translationAPI.requestSystemPermission().catch(() => message.error(permissionErrorCopy(status)));
            }}
          >
            去授权
          </AppButton>
        ) : null}
      </div>

      <div className={styles.systemControlTargets}>
        {executionTargets.length ? (
          <div className={styles.executionTargetControl}>
            <label className={styles.fieldLabel} htmlFor="system-translation-execution-target">执行目标</label>
            <select
              id="system-translation-execution-target"
              className={styles.executionTargetSelect}
              aria-label="系统取词执行目标"
              value={selectedExecutionTarget}
              disabled={saving}
              onChange={async (event) => {
                const target = executionTargets.find((item) => item.id === event.target.value);
                if (!target || !target.available || !target.configured) return;
                setSaving(true);
                try {
                  setStatus(await translationAPI.setSystemExecutionTarget(target.id as 'aih-server' | 'direct-provider'));
                  setSelectedExecutionTargetOverride(target.id as 'aih-server' | 'direct-provider');
                  setError('');
                } catch (_error) {
                  setError('切换执行目标失败，请检查目标配置');
                } finally {
                  setSaving(false);
                }
              }}
            >
              {executionTargets.map((target) => {
                const targetStatus = getTranslationTargetStatus(target);
                const stateLabel = targetStatus.state === 'configured'
                  ? '已设定'
                  : targetStatus.state === 'pending'
                    ? '未设定'
                    : '不可用';
                return (
                  <option key={target.id} value={target.id} disabled={!targetStatus.selectable}>
                    {target.label} · {stateLabel}
                  </option>
                );
              })}
            </select>
            {selectedExecutionTargetDetails ? (
              <span className={styles.executionTargetHint} role="status">
                {executionTargetHint(selectedExecutionTargetDetails)}
              </span>
            ) : null}
          </div>
        ) : null}

        <div className={styles.executionTargetControl}>
          <label className={styles.fieldLabel} htmlFor="system-translation-server-target">服务地址</label>
          <select
            id="system-translation-server-target"
            className={styles.systemTargetSelect}
            aria-label="系统取词服务目标"
            value={status?.serverTarget?.serverId || status?.serverTarget?.origin || window.location.origin}
            disabled={saving}
            onChange={async (event) => {
              const found = serverTargets.find((item) => (item.serverId || item.origin) === event.target.value);
              if (!found) return;
              setSaving(true);
              try { setStatus(await translationAPI.setSystemServerTarget({ ...found }, serverTargets.map((item) => ({ ...item })))); }
              catch (_error) { message.error('切换翻译服务失败'); }
              finally { setSaving(false); }
            }}
          >
            {serverTargets.map((item) => (
              <option key={targetKey(item)} value={targetKey(item)} disabled={!item.available}>
                {item.label}{item.available ? '' : '（未设定）'}
              </option>
            ))}
          </select>
        </div>
      </div>

      <span className={styles.systemStatus} role={error ? 'alert' : 'status'}>
        {detailText}
      </span>
      {alternateTargetCount === 0 ? (
        <span className={styles.systemStatus}>
          系统取词服务运行于当前选择的 Server 所在桌面，不代表浏览器所在设备。
        </span>
      ) : null}
    </div>
  );
}

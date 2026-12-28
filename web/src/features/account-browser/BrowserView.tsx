import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { Input, Modal, Select } from 'antd';
import {
  AppstoreOutlined,
  ArrowLeftOutlined,
  ArrowRightOutlined,
  CloseCircleOutlined,
  CompressOutlined,
  DesktopOutlined,
  ExportOutlined,
  FormOutlined,
  GlobalOutlined,
  ImportOutlined,
  LoadingOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  StopOutlined,
  ThunderboltOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import AppButton from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import SettingStatusTag, { type SettingStatusState } from '@/components/ui/SettingStatusTag';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { useProxyCandidates } from '@/features/proxy-serve/use-proxy-candidates';
import { connectBrowserSurface, importBrowserTab, probeBrowserProxy, warmBrowserProxy, readBrowserCapabilities, readBrowserFingerprint, readBrowserResume, readBrowserSources, readBrowserTabs, resetBrowserFingerprint, updateBrowserFingerprint, type BrowserCapabilities, type BrowserFingerprint, type BrowserProxyProbe, type BrowserResume, type BrowserSources, type BrowserSurfaceEvent, type BrowserSurfaceScope, type BrowserTab } from './browser-view-client';
import BrowserTextComposer from './BrowserTextComposer';
import { useBrowserViewInput } from './browser-view-input';
import { browserViewErrorMessage } from './browser-view-errors';
import styles from './browser-view.module.css';

const defaultUrl = 'https://www.google.com';
const fingerprintMachines = [
  { key: 'm1-air', label: 'MacBook Air M1 · 8 核 / 8 GB', cores: 8, memory: 8, renderer: 'ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)' },
  { key: 'm1-pro', label: 'MacBook Pro 13 M1 · 10 核 / 16 GB', cores: 10, memory: 16, renderer: 'ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)' },
  { key: 'm2-pro', label: 'MacBook Pro 14 M2 · 10 核 / 16 GB', cores: 10, memory: 16, renderer: 'ANGLE (Apple, ANGLE Metal Renderer: Apple M2, Unspecified Version)' },
  { key: 'm3', label: 'MacBook Pro 14 M3 · 12 核 / 16 GB', cores: 12, memory: 16, renderer: 'ANGLE (Apple, ANGLE Metal Renderer: Apple M3, Unspecified Version)' },
  { key: 'm3-pro', label: 'MacBook Pro 16 M3 Pro · 12 核 / 16 GB', cores: 12, memory: 16, renderer: 'ANGLE (Apple, ANGLE Metal Renderer: Apple M3 Pro, Unspecified Version)' },
];

const fingerprintRegions = [
  { key: 'us', label: '美国 · en-US · America/New_York', locale: 'en-US', timezone: 'America/New_York' },
  { key: 'uk', label: '英国 · en-GB · Europe/London', locale: 'en-GB', timezone: 'Europe/London' },
  { key: 'cn', label: '中国 · zh-CN · Asia/Shanghai', locale: 'zh-CN', timezone: 'Asia/Shanghai' },
  { key: 'jp', label: '日本 · ja-JP · Asia/Tokyo', locale: 'ja-JP', timezone: 'Asia/Tokyo' },
  { key: 'de', label: '德国 · de-DE · Europe/Berlin', locale: 'de-DE', timezone: 'Europe/Berlin' },
  { key: 'fr', label: '法国 · fr-FR · Europe/Paris', locale: 'fr-FR', timezone: 'Europe/Paris' },
];

// Google and similar sites compare the reported timezone with the exit's
// GeoIP. Keep the fingerprint timezone tied to the selected node's city.
const proxyCityTimezones: Array<[RegExp, string]> = [
  [/los angeles|san francisco|san jose|seattle|las vegas|phoenix|san diego|sacramento/i, 'America/Los_Angeles'],
  [/new york|newark|boston|washington|miami|atlanta|philadelphia/i, 'America/New_York'],
  [/chicago|dallas|houston|austin|denver|salt lake/i, 'America/Chicago'],
  [/london|manchester/i, 'Europe/London'],
  [/tokyo|osaka/i, 'Asia/Tokyo'],
  [/singapore/i, 'Asia/Singapore'],
  [/hong kong/i, 'Asia/Hong_Kong'],
  [/seoul/i, 'Asia/Seoul'],
  [/taipei/i, 'Asia/Taipei'],
  [/sydney|melbourne/i, 'Australia/Sydney'],
  [/frankfurt|berlin/i, 'Europe/Berlin'],
  [/paris/i, 'Europe/Paris'],
  [/amsterdam/i, 'Europe/Amsterdam'],
];

function timezoneForProxyCity(city?: string): string {
  const value = String(city || '').trim();
  if (!value) return '';
  for (const [pattern, timezone] of proxyCityTimezones) {
    if (pattern.test(value)) return timezone;
  }
  return '';
}

const launchSizePresets: Array<{ value: string; label: string; width?: number; height?: number }> = [
  { value: 'auto', label: '随窗口' },
  { value: '1280x800', label: '1280 × 800', width: 1280, height: 800 },
  { value: '1440x900', label: '1440 × 900', width: 1440, height: 900 },
  { value: '1024x768', label: '1024 × 768', width: 1024, height: 768 },
  { value: '390x844', label: '手机 390 × 844', width: 390, height: 844 },
];
const frameExpiry = 2500;
const staleFrameMessage = browserViewErrorMessage('browser_frame_stale');
type Connection = ReturnType<typeof connectBrowserSurface>;
type Target = ReturnType<typeof resolveActiveTransportTarget>;
type Phase = 'disconnected' | 'connecting' | 'starting' | 'ready' | 'failed';
type CapabilitySnapshot = { target: Target; value: BrowserCapabilities };
type PendingFrame = { event: BrowserSurfaceEvent; receivedAt: number };

const PHASE_LABELS: Record<Phase, string> = {
  disconnected: '未连接',
  connecting: '连接中',
  starting: '启动中',
  ready: '已连接',
  failed: '连接失败',
};

const PHASE_TAG_STATUS: Record<Phase, SettingStatusState> = {
  disconnected: 'unset',
  connecting: 'saving',
  starting: 'saving',
  ready: 'applied',
  failed: 'error',
};

export interface BrowserViewProps {
  /** Bind the viewer to its owner; an empty or different Server fails closed. */
  requiredServerId?: string;
  embedded?: boolean;
  /** Hidden desktop windows retain their connection, but cannot send input. */
  active?: boolean;
  /** Optional server-validated account scope; absent keeps the studio task scope. */
  scope?: BrowserSurfaceScope;
  initialUrl?: string;
  /** Detached windows start without the confirmation dialog; opening them was the consent. */
  autoStart?: boolean;
  /** Present only on the full page; the float and detached window omit them. */
  onOpenFloat?: () => void;
  onDetachWindow?: () => void;
  onOpenSessions?: () => void;
}

function targetMatches(target: Target, requiredServerId?: string) {
  const current = resolveActiveTransportTarget();
  const serverMatches = requiredServerId === undefined
    || (requiredServerId.length > 0 && requiredServerId === (current.serverId || 'local'));
  return serverMatches && current.scopeKey === target.scopeKey && current.serverId === target.serverId
    && current.isRemote === target.isRemote && current.targetOrigin === target.targetOrigin;
}

function hostLabel(capabilities: BrowserCapabilities | null) {
  if (!capabilities) return '系统待检测';
  const names: Record<string, string> = { darwin: 'macOS', windows: 'Windows', linux: 'Linux' };
  const os = capabilities.hostOS ? names[capabilities.hostOS] || capabilities.hostOS : '未知系统';
  return [os, capabilities.hostArch].filter(Boolean).join(' / ');
}

function scopeSummary(scope?: BrowserSurfaceScope): { label: string; note: string } {
  if (scope?.scope === 'account') {
    const detail = [scope.provider, scope.accountRef].filter(Boolean).join(' · ');
    return {
      label: detail ? `账号资料 · ${detail}` : '账号资料',
      note: '账号资料由执行 Server 持久保存，关闭窗口不会清除登录态。',
    };
  }
  if (scope?.scope === 'job') {
    return {
      label: '授权资料',
      note: '授权资料按本次登录任务隔离，完成后归属新建账号。',
    };
  }
  return {
    label: '浏览器资料',
    note: '使用独立浏览器资料，不读取日常浏览器数据，也不会回退到本机。',
  };
}

interface BrowserToolbarProps {
  url: string;
  interactive: boolean;
  textEnabled: boolean;
  idle: boolean;
  canStart: boolean;
  composerOpen: boolean;
  onUrlChange: (next: string) => void;
  onNavigate: () => void;
  onKeyCommand: (key: 'back' | 'forward' | 'reload') => void;
  onToggleComposer: () => void;
  onStart: () => void;
  onStop: () => void;
}

function BrowserToolbar({
  url,
  interactive,
  textEnabled,
  idle,
  canStart,
  composerOpen,
  onUrlChange,
  onNavigate,
  onKeyCommand,
  onToggleComposer,
  onStart,
  onStop,
}: BrowserToolbarProps) {
  return (
    <div className={styles.toolbar}>
      <div className={styles.navigation} role="group" aria-label="页面导航">
        <AppButton
          size="small"
          aria-label="后退"
          title="后退"
          icon={<ArrowLeftOutlined />}
          disabled={!textEnabled}
          disableDebounce
          onClick={() => onKeyCommand('back')}
        />
        <AppButton
          size="small"
          aria-label="前进"
          title="前进"
          icon={<ArrowRightOutlined />}
          disabled={!textEnabled}
          disableDebounce
          onClick={() => onKeyCommand('forward')}
        />
        <AppButton
          size="small"
          aria-label="刷新"
          title="刷新"
          icon={<ReloadOutlined />}
          disabled={!textEnabled}
          disableDebounce
          onClick={() => onKeyCommand('reload')}
        />
      </div>

      <div className={styles.addressGroup}>
        <Input
          size="small"
          prefix={<GlobalOutlined aria-hidden="true" />}
          className={styles.address}
          aria-label="浏览器网址"
          value={url}
          onChange={(event) => onUrlChange(event.target.value)}
          onPressEnter={onNavigate}
          placeholder="输入 HTTP / HTTPS 网址"
          disabled={!interactive}
        />
        <AppButton size="small" disabled={!interactive} disableDebounce onClick={onNavigate}>
          前往
        </AppButton>
      </div>

      <div className={styles.toolbarActions}>
        <AppButton
          size="small"
          type={composerOpen ? 'primary' : 'default'}
          icon={<FormOutlined />}
          disabled={!textEnabled}
          aria-expanded={composerOpen}
          disableDebounce
          onClick={onToggleComposer}
        >
          文字输入
        </AppButton>
        {idle ? (
          <AppButton
            size="small"
            type="primary"
            icon={<PlayCircleOutlined />}
            disabled={!canStart}
            onClick={onStart}
          >
            启动
          </AppButton>
        ) : (
          <AppButton
            size="small"
            danger
            icon={<StopOutlined />}
            title="关闭浏览器进程并保留登录资料，下次可随时唤醒"
            onClick={onStop}
          >
            休眠
          </AppButton>
        )}
      </div>
    </div>
  );
}

interface BrowserStatusBarProps {
  state: Phase;
  serverName: string;
  capabilities: BrowserCapabilities | null;
  browserLabel: string;
  capabilityLoading: boolean;
  scopeLabel: string;
  idle: boolean;
  active: boolean;
  frameFresh: boolean;
  importEnabled: boolean;
  importBusy: boolean;
  onImport: () => void;
  onOpenFloat?: () => void;
  onDetachWindow?: () => void;
  onOpenSessions?: () => void;
  onRetryCapabilities: () => void;
}

function BrowserStatusBar({
  state,
  serverName,
  capabilities,
  browserLabel,
  capabilityLoading,
  scopeLabel,
  idle,
  active,
  frameFresh,
  importEnabled,
  importBusy,
  onImport,
  onOpenFloat,
  onDetachWindow,
  onOpenSessions,
  onRetryCapabilities,
}: BrowserStatusBarProps) {
  const statusTagState: SettingStatusState = capabilityLoading && idle && !capabilities
    ? 'saving'
    : active && !frameFresh
      ? 'dirty'
      : PHASE_TAG_STATUS[state];
  const statusTagLabel = capabilityLoading && idle && !capabilities
    ? '检测能力中'
    : active && !frameFresh
      ? '画面待更新'
      : PHASE_LABELS[state];

  return (
    <div className={styles.statusBar} aria-live="polite">
      <div className={styles.statusMetadata}>
        <SettingStatusTag status={statusTagState} label={statusTagLabel} compact />
        <span className={styles.metaChip}>
          {serverName} · {hostLabel(capabilities)}
        </span>
        {browserLabel ? (
          <span className={`${styles.metaChip} ${styles.metaChipMuted}`}>{browserLabel}</span>
        ) : null}
        <span className={`${styles.metaChip} ${styles.metaChipMuted}`}>{scopeLabel}</span>
      </div>

      <div className={styles.statusActions}>
        {onOpenSessions ? (
          <AppButton size="small" type="text" icon={<AppstoreOutlined />} title="浏览器会话列表" onClick={onOpenSessions}>
            会话
          </AppButton>
        ) : null}
        {onOpenFloat ? (
          <AppButton size="small" type="text" icon={<CompressOutlined />} title="在 WebUI 浮窗中打开" onClick={onOpenFloat}>
            浮窗
          </AppButton>
        ) : null}
        {onDetachWindow ? (
          <AppButton size="small" type="text" icon={<ExportOutlined />} title="分离为独立窗口" onClick={onDetachWindow}>
            分离
          </AppButton>
        ) : null}
        <AppButton
          size="small"
          type="text"
          icon={<ImportOutlined />}
          loading={importBusy}
          disabled={!importEnabled || importBusy}
          title="从其他浏览器导入 Cookie，或打开它的一个标签页"
          onClick={onImport}
        >
          导入资料
        </AppButton>
        <AppButton
          size="small"
          type="text"
          icon={<ReloadOutlined />}
          loading={capabilityLoading}
          disabled={!idle || capabilityLoading}
          title="重新检测当前执行 Server 的浏览器能力，不重启运行中的浏览器"
          onClick={onRetryCapabilities}
        >
          检测能力
        </AppButton>
      </div>
    </div>
  );
}

interface BrowserSurfacePlaceholderProps {
  state: Phase;
  capabilityLoading: boolean;
  hasCapabilities: boolean;
  unavailable: string;
  canStart: boolean;
  resume: BrowserResume | null;
  launchOptions: ReactNode;
  onStart: () => void;
  onRetryCapabilities: () => void;
  onStop: () => void;
}

function BrowserSurfacePlaceholder({
  state,
  capabilityLoading,
  hasCapabilities,
  unavailable,
  canStart,
  resume,
  launchOptions,
  onStart,
  onRetryCapabilities,
  onStop,
}: BrowserSurfacePlaceholderProps) {
  const idle = state === 'disconnected' || state === 'failed';

  if (!idle) {
    return (
      <div className={styles.stateCard} role="status" aria-live="polite">
        <span className={styles.stateIcon} aria-hidden="true">
          <LoadingOutlined spin />
        </span>
        <h3 className={styles.stateTitle}>{PHASE_LABELS[state]}</h3>
        <p className={styles.stateDesc}>正在等待执行 Server 返回实时浏览器画面…</p>
        <div className={styles.stateActions}>
          <AppButton size="small" icon={<StopOutlined />} onClick={onStop}>
            取消连接
          </AppButton>
        </div>
      </div>
    );
  }

  if (capabilityLoading && !hasCapabilities) {
    return (
      <div className={styles.stateCard} role="status" aria-live="polite">
        <span className={styles.stateIcon} aria-hidden="true">
          <LoadingOutlined spin />
        </span>
        <h3 className={styles.stateTitle}>正在检测执行 Server 能力</h3>
        <p className={styles.stateDesc}>检测完成后即可在当前执行 Server 启动远程浏览器。</p>
      </div>
    );
  }

  if (unavailable) {
    return (
      <div className={styles.stateCard} role="alert">
        <span className={`${styles.stateIcon} ${styles.stateIconError}`} aria-hidden="true">
          <CloseCircleOutlined />
        </span>
        <h3 className={styles.stateTitle}>当前 Server 暂不可用</h3>
        <p className={styles.stateDesc}>{unavailable}</p>
        <div className={styles.stateActions}>
          <AppButton size="small" icon={<ReloadOutlined />} onClick={onRetryCapabilities}>
            重新检测能力
          </AppButton>
        </div>
      </div>
    );
  }

  return (
    <div className={styles.stateCard}>
      <span className={styles.stateIcon} aria-hidden="true">
        <DesktopOutlined />
      </span>
      <h3 className={styles.stateTitle}>
        {resume?.url ? '上次浏览器已休眠' : '浏览器未启动'}
      </h3>
      {resume?.url ? (
        <p className={styles.stateDesc}>
          上次页面：<span className={styles.resumeUrl}>{resume.url}</span>
        </p>
      ) : null}
      {launchOptions}
      <div className={styles.stateActions}>
        <AppButton
          type="primary"
          icon={<PlayCircleOutlined />}
          disabled={!canStart}
          onClick={onStart}
        >
          {resume?.url ? '唤醒' : '启动浏览器'}
        </AppButton>
      </div>
    </div>
  );
}

export default function BrowserView({ requiredServerId, embedded = false, active: visible = true, scope, initialUrl, autoStart = false, onOpenFloat, onDetachWindow, onOpenSessions }: BrowserViewProps) {
  const proxyCandidates = useProxyCandidates();
  const boundServerId = requiredServerId?.trim();
  const requestedScopeKey = scope?.scope === 'account'
    ? `account:${scope.provider || ''}:${scope.accountRef || ''}`
    : scope?.scope === 'job'
      ? `job:${scope.authJob || ''}`
      : 'task';
  const ownerRef = useRef({ serverId: boundServerId, active: visible });
  ownerRef.current = { serverId: boundServerId, active: visible };
  const scopeRef = useRef(scope);
  scopeRef.current = scope;
  const targetIsCurrent = useCallback((selected: Target) => targetMatches(selected, ownerRef.current.serverId), []);
  const [state, setState] = useState<Phase>('disconnected');
  const [error, setError] = useState('');
  const [url, setUrl] = useState(initialUrl || defaultUrl);
  const [target, setTarget] = useState(resolveActiveTransportTarget);
  const [capabilities, setCapabilities] = useState<BrowserCapabilities | null>(null);
  const [capabilityLoading, setCapabilityLoading] = useState(true);
  const [capabilityError, setCapabilityError] = useState('');
  const [frameFresh, setFrameFresh] = useState(false);
  const [composerOpen, setComposerOpen] = useState(false);
  const [sources, setSources] = useState<BrowserSources | null>(null);
  const [, setSourcesError] = useState('');
  const [browserChoice, setBrowserChoice] = useState('');
  const [importChoice, setImportChoice] = useState('');
  const [importDomain, setImportDomain] = useState('');
  const [resume, setResume] = useState<BrowserResume | null>(null);
  const [importNotice, setImportNotice] = useState('');
  const [sizePreset, setSizePreset] = useState('auto');
  const [importOpen, setImportOpen] = useState(false);
  const [importTabs, setImportTabs] = useState<BrowserTab[]>([]);
  const [tabSourceBrowser, setTabSourceBrowser] = useState('');
  const [importTabsLoading, setImportTabsLoading] = useState(false);
  const [importTabsError, setImportTabsError] = useState('');
  const [importTabUrl, setImportTabUrl] = useState('');
  const [importBusy, setImportBusy] = useState(false);
  const [fingerprint, setFingerprint] = useState<BrowserFingerprint | null>(null);
  const [fingerprintBusy, setFingerprintBusy] = useState(false);
  const [fingerprintError, setFingerprintError] = useState('');
  const browserTouchedRef = useRef(false);
  const [fingerprintEditorOpen, setFingerprintEditorOpen] = useState(false);
  const [proxyProbe, setProxyProbe] = useState<BrowserProxyProbe | null>(null);
  const [proxyProbeBusy, setProxyProbeBusy] = useState(false);
  const [proxyProbeError, setProxyProbeError] = useState('');
  const proxyProbeGeneration = useRef(0);
  const [fingerprintMachine, setFingerprintMachine] = useState(fingerprintMachines[0].key);
  const [fingerprintRegion, setFingerprintRegion] = useState(fingerprintRegions[0].key);
  const [fingerprintBrowser, setFingerprintBrowser] = useState('');
  const [fingerprintProxy, setFingerprintProxy] = useState('direct');
  const surfaceRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const connectionRef = useRef<Connection | null>(null);
  const phaseRef = useRef<Phase>('disconnected');
  const capabilityRef = useRef<CapabilitySnapshot | null>(null);
  const generationRef = useRef(0);
  const lastFrameRef = useRef(0);
  const lastAliveRef = useRef(0);
  const lastRenderedFrameRef = useRef(0);
  const imageBusyRef = useRef(false);
  const imageRef = useRef<HTMLImageElement | null>(null);
  const pendingFrameRef = useRef<PendingFrame | null>(null);
  const confirmationRef = useRef<ReturnType<typeof Modal.confirm> | null>(null);
  const retryCapabilitiesRef = useRef<(() => void) | null>(null);
  const lastResizeRef = useRef('');
  const warmedProxyRef = useRef<{ selector: string; at: number }>({ selector: '', at: 0 });

  const send = useCallback((command: Record<string, unknown>) => {
    const snapshot = capabilityRef.current;
    // Obsolete handlers must not put an error into a newly selected Server's UI.
    if (!ownerRef.current.active || !snapshot || !targetIsCurrent(snapshot.target)) return false;
    const alive = Date.now() - lastAliveRef.current <= frameExpiry * 3;
    if (phaseRef.current !== 'ready' || !lastFrameRef.current
      || (!alive && Date.now() - lastFrameRef.current > frameExpiry) || !lastRenderedFrameRef.current) {
      setError('画面尚未就绪或已过期，操作未发送。');
      return false;
    }
    if ((command.type === 'pointer' && snapshot.value.pointer === false)
      || (command.type === 'scroll' && snapshot.value.scroll === false)
      || ((command.type === 'text' || command.type === 'key') && snapshot.value.text === false)
      || ((command.type === 'mouse' || command.type === 'touch')
        && (snapshot.value.pointer === false || (snapshot.value.inputProtocol || 0) < 2))
      || (command.type === 'mouse' && command.action === 'wheel' && snapshot.value.scroll === false)) {
      setError('执行 Server 未提供此输入能力，操作未发送。');
      return false;
    }
    const generation = generationRef.current;
    const accepted = connectionRef.current?.send({ ...command, frame: lastRenderedFrameRef.current }) ?? false;
    // A synchronous fail-closed callback already shows its more specific error.
    if (!accepted && generation === generationRef.current) setError('操作未发送（连接未就绪或队列已满），请稍后手动重试。');
    return accepted;
  }, [targetIsCurrent]);

  const input = useBrowserViewInput(canvasRef, send, {
    pointer: visible && capabilities?.pointer !== false,
    scroll: visible && capabilities?.scroll !== false,
    text: visible && capabilities?.text !== false,
    v2: visible && capabilities?.pointer !== false && (capabilities?.inputProtocol || 0) >= 2,
  });
  const resetInput = input.reset;
  const resumeUrlRef = useRef('');
  resumeUrlRef.current = resume?.url || '';

  const resetSession = useCallback((next: Phase = 'disconnected', updateView = true) => {
    // Invalidate callbacks BEFORE closing transport or releasing pointer capture.
    generationRef.current += 1;
    phaseRef.current = next;
    const connection = connectionRef.current;
    connectionRef.current = null;
    connection?.close();
    confirmationRef.current?.destroy();
    confirmationRef.current = null;
    if (imageRef.current) {
      imageRef.current.onload = null;
      imageRef.current.onerror = null;
    }
    imageRef.current = null;
    imageBusyRef.current = false;
    pendingFrameRef.current = null;
    lastFrameRef.current = 0;
    lastRenderedFrameRef.current = 0;
    resetInput();
    const canvas = canvasRef.current;
    if (canvas) { canvas.width = 0; canvas.height = 0; }
    if (updateView) {
      setState(next);
      setFrameFresh(false);
      setComposerOpen(false); // Unmounting also discards the draft and active composition.
      setError('');
      setImportNotice('');
      setUrl(initialUrl || resumeUrlRef.current || defaultUrl);
    }
  }, [initialUrl, resetInput]);

  useLayoutEffect(() => {
    let requestGeneration = 0;
    let controller: AbortController | null = null;
    let pending = false;
    const refresh = (selected: Target, invalidateSession: boolean) => {
      const request = ++requestGeneration;
      controller?.abort();
      controller = new AbortController();
      const signal = controller.signal;
      if (invalidateSession) resetSession();
      pending = false;
      const shouldResetCapabilities = invalidateSession || !targetIsCurrent(selected);
      if (shouldResetCapabilities) {
        capabilityRef.current = null;
        setCapabilities(null);
      }
      setTarget(selected);
      setCapabilityError('');
      if (!targetIsCurrent(selected)) {
        retryCapabilitiesRef.current = null;
        setCapabilityLoading(false);
        setCapabilityError('浏览器所属 Server 与当前连接不一致，未连接或启动其他 Server。');
        return;
      }
      pending = true;
      setCapabilityLoading(true);
      const current = () => request === requestGeneration && !signal.aborted && targetIsCurrent(selected);
      retryCapabilitiesRef.current = () => {
        // A retry reads this same target only. Never stop/start a live browser to refresh metadata.
        if (pending || !current() || connectionRef.current || confirmationRef.current
          || (phaseRef.current !== 'disconnected' && phaseRef.current !== 'failed')) return;
        refresh(selected, false);
      };
      void readBrowserCapabilities(signal).then((value) => {
        if (!current()) return;
        capabilityRef.current = { target: selected, value };
        setCapabilities(value);
      }).catch((failure: unknown) => {
        if (!current()) return;
        capabilityRef.current = null;
        setCapabilities(null);
        setCapabilityError(browserViewErrorMessage(failure, 'capability'));
      }).finally(() => {
        if (!current()) return;
        pending = false;
        setCapabilityLoading(false);
      });
    };
    // Profile edits (including a same-ID endpoint/credential change) also invalidate the session.
    const refreshTarget = () => refresh(resolveActiveTransportTarget(), true);
    const unsubscribe = subscribeTransportTargetChange(refreshTarget);
    refreshTarget();
    return () => {
      unsubscribe();
      requestGeneration += 1;
      controller?.abort();
      retryCapabilitiesRef.current = null;
      capabilityRef.current = null;
      resetSession('disconnected', false);
    };
  }, [boundServerId, initialUrl, requestedScopeKey, resetSession, targetIsCurrent]);

  useLayoutEffect(() => {
    const controller = new AbortController();
    let alive = true;
    void readBrowserSources(controller.signal).then((value) => {
      if (!alive) return;
      setSources(value);
      setSourcesError('');
      setBrowserChoice((previous) => previous
        || value.runtimes.find((runtime) => runtime.default)?.id
        || value.runtimes[0]?.id
        || '');
    }).catch((failure: unknown) => {
      if (!alive) return;
      setSources(null);
      setSourcesError(browserViewErrorMessage(failure, 'capability'));
    });
    return () => { alive = false; controller.abort(); };
  }, [target.scopeKey]);

  useLayoutEffect(() => {
    const controller = new AbortController();
    let alive = true;
    void readBrowserFingerprint(scopeRef.current || {}, controller.signal).then((value) => {
      if (!alive) return;
      setFingerprint(value);
      setFingerprintError('');
      if (!browserTouchedRef.current && value.browserId) setBrowserChoice(value.browserId);
    }).catch((failure: unknown) => {
      if (!alive) return;
      setFingerprint(null);
      setFingerprintError(browserViewErrorMessage(failure));
    });
    return () => { alive = false; controller.abort(); };
  }, [requestedScopeKey, target.scopeKey]);

  // Start the stored exit entry while the page is open, so opening the
  // fingerprint editor or running the precheck does not pay the cold startup.
  // The request is intentionally not aborted on unmount: the server should
  // finish warming even if the user navigates within the app.
  useEffect(() => {
    if (!visible) return;
    const selector = String(fingerprint?.proxySelector || '').trim();
    if (!selector || fingerprint?.proxyMode === 'direct') return;
    const now = Date.now();
    if (warmedProxyRef.current.selector === selector && now - warmedProxyRef.current.at < 60_000) return;
    warmedProxyRef.current = { selector, at: now };
    void warmBrowserProxy(selector).catch(() => {});
  }, [fingerprint?.proxySelector, fingerprint?.proxyMode, visible]);

  const openFingerprintEditor = useCallback(() => {
    // The editor stays reachable even when the read failed: defaults are a
    // valid explicit choice and saving repairs the profile.
    const machine = fingerprintMachines.find((item) => item.renderer === fingerprint?.webglRenderer) || fingerprintMachines[0];
    const region = fingerprintRegions.find((item) => item.locale === fingerprint?.locale) || fingerprintRegions[0];
    setFingerprintMachine(machine.key);
    setFingerprintRegion(region.key);
    setFingerprintBrowser(fingerprint?.browserId || browserChoice || sources?.runtimes[0]?.id || 'edge');
    setFingerprintProxy(fingerprint?.proxySelector || (fingerprint?.proxyMode === 'direct' ? '__direct' : ''));
    proxyProbeGeneration.current += 1;
    setProxyProbe(null);
    setProxyProbeError('');
    setFingerprintEditorOpen(true);
  }, [fingerprint, browserChoice, sources]);

  const startProxyProbe = useCallback((selector: string) => {
    const value = selector.trim();
    if (!value || value === '__direct') return;
    const generation = ++proxyProbeGeneration.current;
    setProxyProbeBusy(true);
    setProxyProbe(null);
    setProxyProbeError('');
    void probeBrowserProxy(value).then((result) => {
      if (generation !== proxyProbeGeneration.current) return;
      setProxyProbe(result);
    }).catch((failure: unknown) => {
      if (generation !== proxyProbeGeneration.current) return;
      setProxyProbeError(browserViewErrorMessage(failure));
    }).finally(() => {
      if (generation === proxyProbeGeneration.current) setProxyProbeBusy(false);
    });
  }, []);

  // Probe automatically when the editor opens and whenever the node changes;
  // the manual button only re-runs the same check.
  useEffect(() => {
    if (!fingerprintEditorOpen) return undefined;
    if (!fingerprintProxy || fingerprintProxy === '__direct') {
      proxyProbeGeneration.current += 1;
      setProxyProbeBusy(false);
      return undefined;
    }
    const timer = window.setTimeout(() => startProxyProbe(fingerprintProxy), 400);
    return () => window.clearTimeout(timer);
  }, [fingerprintEditorOpen, fingerprintProxy, startProxyProbe]);

  const saveFingerprint = useCallback(() => {
    const machine = fingerprintMachines.find((item) => item.key === fingerprintMachine);
    const region = fingerprintRegions.find((item) => item.key === fingerprintRegion);
    if (!machine || !region) return;
    setFingerprintBusy(true);
    setFingerprintError('');
    const selector = fingerprintProxy && fingerprintProxy !== '__direct' ? fingerprintProxy : '';
    const proxyLabel = selector ? (proxyCandidates.label(selector) || selector) : '';
    // A California node with an America/New_York timezone is a GeoIP mismatch;
    // align the timezone with the exit city when we know it.
    const proxyTimezone = selector ? timezoneForProxyCity(proxyCandidates.bySelector.get(selector)?.city) : '';
    void updateBrowserFingerprint(scopeRef.current || {}, {
      locale: region.locale,
      timezone: proxyTimezone || region.timezone,
      hardwareConcurrency: machine.cores,
      deviceMemory: machine.memory,
      webglRenderer: machine.renderer,
      browserId: fingerprintBrowser,
      proxyMode: fingerprintProxy === '__direct' ? 'direct' : selector ? 'selector' : 'default',
      proxySelector: selector,
      proxyLabel,
    }).then((value) => {
      setFingerprint(value);
      setBrowserChoice(fingerprintBrowser);
      setFingerprintEditorOpen(false);
      setImportNotice('指纹预设已保存，下次启动生效。');
    }).catch((failure: unknown) => {
      setFingerprintError(browserViewErrorMessage(failure));
    }).finally(() => {
      setFingerprintBusy(false);
    });
  }, [fingerprintMachine, fingerprintRegion, fingerprintBrowser, fingerprintProxy, proxyCandidates]);

  const resetFingerprint = useCallback(() => {
    if (fingerprintBusy) return;
    setFingerprintBusy(true);
    setFingerprintError('');
    void resetBrowserFingerprint(scopeRef.current || {}).then(() => (
      readBrowserFingerprint(scopeRef.current || {})
    )).then((value) => {
      setFingerprint(value);
    }).catch((failure: unknown) => {
      setFingerprintError(browserViewErrorMessage(failure));
    }).finally(() => {
      setFingerprintBusy(false);
    });
  }, [fingerprintBusy]);

  // The tombstone only matters before a session exists; refetch after sleep so
  // the wake card can show the page the server remembered.
  useLayoutEffect(() => {
    if (state !== 'disconnected' && state !== 'failed') return;
    const controller = new AbortController();
    let alive = true;
    void readBrowserResume(scopeRef.current || {}, controller.signal).then((value) => {
      if (!alive) return;
      const available = Boolean(value.available && value.url);
      setResume(available ? value : null);
      // Wake the same runtime that was hibernated unless the user picked one.
      if (available && value.browser && !browserTouchedRef.current) {
        setBrowserChoice(value.browser);
      }
    }).catch(() => { if (alive) setResume(null); });
    return () => { alive = false; controller.abort(); };
  }, [requestedScopeKey, target.scopeKey, state]);

  useEffect(() => {
    if (!importOpen) return;
    const browser = tabSourceBrowser;
    if (!browser) {
      setImportTabs([]);
      setImportTabsError('');
      return;
    }
    const controller = new AbortController();
    setImportTabs([]);
    setImportTabsError('');
    setImportTabsLoading(true);
    void readBrowserTabs(browser, controller.signal).then((tabs) => {
      if (controller.signal.aborted) return;
      setImportTabs(tabs);
    }).catch((failure: unknown) => {
      if (controller.signal.aborted) return;
      setImportTabsError(browserViewErrorMessage(failure));
    }).finally(() => {
      if (!controller.signal.aborted) setImportTabsLoading(false);
    });
    return () => controller.abort();
  }, [importOpen, tabSourceBrowser]);

  const openImportModal = useCallback(() => {
    const runtimes = sources?.runtimes || [];
    const current = runtimes.some((runtime) => runtime.id === tabSourceBrowser) ? tabSourceBrowser : '';
    const fallback = runtimes[0]?.id || browserChoice;
    setTabSourceBrowser(current || fallback || 'edge');
    setImportTabUrl('');
    setImportOpen(true);
  }, [tabSourceBrowser, sources, browserChoice]);

  const submitImport = (url?: string) => {
    const browser = tabSourceBrowser || browserChoice;
    if (!browser) {
      setError('请选择来源浏览器。');
      return;
    }
    let domain = importDomain.trim();
    if (!domain && url) {
      try { domain = new URL(url).hostname; } catch (_) { /* keep empty */ }
    }
    setImportOpen(false);
    setImportBusy(true);
    void importBrowserTab(scopeRef.current || {}, {
      browser,
      ...(domain ? { domain } : {}),
      ...(url ? { url } : {}),
    }).then((result) => {
      setImportNotice(`已自动导入 ${result.imported} 条登录信息${result.skipped > 0 ? `，跳过 ${result.skipped} 条` : ''}。`);
      if (url) setUrl(url);
    }).catch((failure: unknown) => {
      setError(browserViewErrorMessage(failure));
    }).finally(() => {
      setImportBusy(false);
    });
  };

  useLayoutEffect(() => {
    if (visible) return;
    confirmationRef.current?.destroy();
    confirmationRef.current = null;
    resetInput();
    lastFrameRef.current = 0;
    setFrameFresh(false);
    setComposerOpen(false);
    canvasRef.current?.blur();
  }, [visible, resetInput]);

  useEffect(() => {
    if (state !== 'ready') return;
    const timer = setInterval(() => {
      // A static CDP page produces no new frames; a recent heartbeat keeps the
      // existing picture usable.
      const alive = Date.now() - lastAliveRef.current <= frameExpiry * 3;
      const fresh = lastFrameRef.current > 0
        && (Date.now() - lastFrameRef.current <= frameExpiry || alive);
      setFrameFresh(fresh);
      if (!fresh) resetInput();
    }, 250);
    return () => clearInterval(timer);
  }, [state, resetInput]);

  // "随窗口" keeps the native browser window in step with the WebUI surface
  // (float or detached window). A preset deliberately pins the aspect ratio.
  useEffect(() => {
    if (state !== 'ready' || sizePreset !== 'auto' || !visible) return undefined;
    const node = surfaceRef.current;
    if (!node || typeof ResizeObserver === 'undefined') return undefined;
    let timer: number | null = null;
    let desired: { width: number; height: number } | null = null;
    let attempts = 0;
    const attempt = () => {
      timer = null;
      if (!desired) return;
      const { width, height } = desired;
      // Hidden float tabs report zero-sized surfaces; never shrink the
      // native window just because another tab is active.
      if (width < 100 || height < 100) { desired = null; return; }
      const key = `${width}x${height}`;
      if (lastResizeRef.current === key) { desired = null; return; }
      // A capture restart makes the last frame briefly stale. Retry instead of
      // marking the size as applied, otherwise the native window stays at the
      // old geometry and the surface shows black bars forever.
      if (!lastFrameRef.current || Date.now() - lastFrameRef.current > frameExpiry) {
        if (attempts++ < 20) timer = window.setTimeout(attempt, 400);
        return;
      }
      if (send({ type: 'resize', width, height })) {
        lastResizeRef.current = key;
        desired = null;
        attempts = 0;
      } else if (attempts++ < 20) {
        timer = window.setTimeout(attempt, 400);
      }
    };
    const observer = new ResizeObserver(() => {
      desired = {
        width: Math.min(2560, Math.max(320, Math.round(node.clientWidth))),
        height: Math.min(1600, Math.max(240, Math.round(node.clientHeight))),
      };
      attempts = 0;
      if (timer !== null) window.clearTimeout(timer);
      timer = window.setTimeout(attempt, 250);
    });
    observer.observe(node);
    return () => {
      observer.disconnect();
      if (timer !== null) window.clearTimeout(timer);
    };
  }, [state, sizePreset, send, visible]);

  const startSize = useCallback(() => {
    const preset = launchSizePresets.find((item) => item.value === sizePreset);
    if (preset?.width && preset.height) return { width: preset.width, height: preset.height };
    const element = surfaceRef.current;
    const width = Math.round(element?.clientWidth || 0);
    const height = Math.round(element?.clientHeight || 0);
    return {
      width: Math.min(2560, Math.max(320, width || 1280)),
      height: Math.min(1600, Math.max(240, height || 800)),
    };
  }, [sizePreset]);

  const startConnection = (snapshot: CapabilitySnapshot) => {
    if (!ownerRef.current.active || capabilityRef.current !== snapshot || !targetIsCurrent(snapshot.target)) return;
    resetSession();
    const generation = generationRef.current;
    let initialNavigationSent = false;
    const current = () => generation === generationRef.current && capabilityRef.current === snapshot && targetIsCurrent(snapshot.target);
    const fail = (message: string) => {
      if (!current()) return;
      resetSession('failed');
      setError(message);
    };
    const changePhase = (next: Phase) => { phaseRef.current = next; setState(next); };
    changePhase('connecting');

    const renderFrame = (frame: PendingFrame) => {
      if (!current() || Date.now() - frame.receivedAt > frameExpiry || (frame.event.frame || 0) <= lastRenderedFrameRef.current) return;
      imageBusyRef.current = true;
      const image = new Image();
      imageRef.current = image;
      const finished = () => {
        // An old decoder must never clear the busy flag or pending slot of a new session.
        if (!current() || imageRef.current !== image) return;
        image.onload = null;
        image.onerror = null;
        imageRef.current = null;
        imageBusyRef.current = false;
        const pending = pendingFrameRef.current;
        pendingFrameRef.current = null;
        if (pending) renderFrame(pending);
      };
      image.onload = () => {
        if (!current() || imageRef.current !== image) return;
        try {
          const canvas = canvasRef.current;
          if (!canvas || !image.naturalWidth || !image.naturalHeight || Date.now() - frame.receivedAt > frameExpiry) return;
          const context = canvas.getContext('2d');
          if (!context) return;
          canvas.width = image.naturalWidth;
          canvas.height = image.naturalHeight;
          context.drawImage(image, 0, 0);
          lastFrameRef.current = frame.receivedAt;
          lastRenderedFrameRef.current = frame.event.frame || 0;
          setFrameFresh(true);
          setError((previous) => (previous === staleFrameMessage ? '' : previous));
          const restoreUrl = initialUrl || resumeUrlRef.current;
          if (!initialNavigationSent && restoreUrl) {
            try {
              const parsed = new URL(restoreUrl);
              if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
                initialNavigationSent = send({ type: 'navigate', url: parsed.href });
              } else {
                initialNavigationSent = true;
              }
            } catch (_) {
              initialNavigationSent = true;
            }
          }
        } catch (_) {
          setError('浏览器画面无法绘制，正在等待下一帧。');
        } finally { finished(); }
      };
      image.onerror = finished;
      image.src = `data:image/jpeg;base64,${frame.event.data}`;
    };

    let waitingForStart = false;
    let startSent = false;
    const sendStart = () => {
      if (!current() || startSent || !connectionRef.current) return;
      startSent = true;
      if (!connectionRef.current.send({ type: 'start' })) fail('启动命令未发送，请手动重试。');
    };
    const receive = (event: BrowserSurfaceEvent) => {
      if (!current()) return;
      lastAliveRef.current = Date.now();
      if (event.type === 'heartbeat') return;
      if (event.type === 'waiting-for-start') { waitingForStart = true; sendStart(); }
      if (event.type === 'imported') {
        const imported = Number(event.imported) || 0;
        const skipped = Number(event.skipped) || 0;
        setImportBusy(false);
        setImportNotice(`已导入 ${imported} 条登录信息${skipped > 0 ? `，跳过 ${skipped} 条` : ''}。`);
        return;
      }
      if (event.type === 'import_error') {
        setImportBusy(false);
        setImportNotice(browserViewErrorMessage(event.error));
        return;
      }
      if (event.type === 'resize_error') {
        setError(browserViewErrorMessage(event.error));
        return;
      }
      if (event.type === 'fingerprint_error') {
        setError(browserViewErrorMessage(event.error));
        return;
      }
      if (event.type === 'starting') changePhase('starting');
      if (event.type === 'ready') changePhase('ready');
      if (event.type === 'error') {
        if (event.error !== 'browser_frame_stale') { fail(browserViewErrorMessage(event.error)); return; }
        lastFrameRef.current = 0;
        setFrameFresh(false);
        resetInput();
        setError(staleFrameMessage);
      }
      if (!ownerRef.current.active || event.type !== 'frame' || !event.data || !Number.isSafeInteger(event.frame) || (event.frame || 0) <= lastRenderedFrameRef.current) return;
      const frame = { event, receivedAt: Date.now() };
      if (imageBusyRef.current) {
        if (!pendingFrameRef.current || (event.frame || 0) > (pendingFrameRef.current.event.frame || 0)) pendingFrameRef.current = frame;
      } else renderFrame(frame);
    };
    try {
      const [importBrowser, importProfile] = importChoice ? importChoice.split('|') : ['', ''];
      const size = startSize();
      lastResizeRef.current = `${size.width}x${size.height}`;
      const connection = connectBrowserSurface(receive, () => {
        if (!current()) return;
        resetSession();
        setError('与执行 Server 的连接已断开，请手动重新启动。');
      }, {
        ...(scope || {}),
        takeover: true,
        width: size.width,
        height: size.height,
        ...(browserChoice ? { browser: browserChoice } : {}),
        ...(importBrowser && importProfile ? {
          importBrowser,
          importProfile,
          ...(importDomain.trim() ? { importDomain: importDomain.trim() } : {}),
        } : {}),
      });
      if (!current()) { connection.close(); return; }
      connectionRef.current = connection;
      if (waitingForStart) sendStart();
    } catch (failure) { fail(browserViewErrorMessage(failure)); }
  };

  const autoStartedRef = useRef(false);
  useEffect(() => {
    if (!autoStart || autoStartedRef.current) return;
    if (state !== 'disconnected' || capabilityLoading || !capabilities?.supported) return;
    const snapshot = capabilityRef.current;
    if (!snapshot || !targetIsCurrent(snapshot.target)
      || !snapshot.value.transports?.includes('http-stream-v1')) return;
    // Opening the detached window is the explicit user action; do not ask again.
    autoStartedRef.current = true;
    // Give the page we were detached from a moment to release the single
    // server-side control lease before claiming it. This timer is intentionally
    // not tied to effect cleanup: dependency changes would otherwise cancel it
    // before it fires, and the ref already prevents a second run.
    window.setTimeout(() => { startConnection(snapshot); }, 800);
  }, [autoStart, state, capabilityLoading, capabilities, targetIsCurrent, startConnection]);

  const start = () => {
    const snapshot = capabilityRef.current;
    if (!ownerRef.current.active || !snapshot?.value.supported || !snapshot.value.transports?.includes('http-stream-v1') || !targetIsCurrent(snapshot.target) || confirmationRef.current) return;
    confirmationRef.current = Modal.confirm({
      zIndex: 1400,
      title: '启动浏览器？',
      content: `${snapshot.target.serverId || '当前 Server'} · ${hostLabel(snapshot.value)}。使用独立浏览器资料，不读取日常浏览器数据。`,
      okText: '启动',
      cancelText: '取消',
      onOk: () => startConnection(snapshot),
      onCancel: () => { confirmationRef.current = null; },
    });
  };

  const stop = () => {
    connectionRef.current?.send({ type: 'close' });
    resetSession();
  };

  const navigate = () => {
    try {
      const parsed = new URL(url.includes('://') ? url : `https://${url}`);
      if (!['http:', 'https:'].includes(parsed.protocol)) { setError('仅支持 HTTP / HTTPS 地址。'); return; }
      if (!send({ type: 'navigate', url: parsed.href })) return;
      setUrl(parsed.href);
      setError('');
    } catch (_) {
      setError('网址无效，请输入 HTTP / HTTPS 地址。');
    }
  };

  const active = state === 'ready';
  const interactive = visible && active && frameFresh && targetIsCurrent(target);
  const idle = state === 'disconnected' || state === 'failed';
  const textEnabled = interactive && capabilities?.text !== false;
  const requestedScopeSupported = (scope?.scope !== 'account' && scope?.scope !== 'job')
    || capabilities?.scopes?.includes(scope.scope) === true;
  const canStart = visible && targetIsCurrent(target) && !capabilityLoading
    && capabilities?.supported === true
    && capabilities.transports?.includes('http-stream-v1') === true
    && requestedScopeSupported;
  const unavailable = capabilityError || (capabilities && !capabilities.supported
    ? browserViewErrorMessage(capabilities.reason, 'capability')
    : capabilities && scope?.scope === 'account' && !requestedScopeSupported
      ? '当前 Server 未提供账号级持久浏览器资料，未回退到浏览器资料。'
      : capabilities && !capabilities.transports?.includes('http-stream-v1')
        ? '执行 Server 未提供 http-stream-v1，无法从此 WebUI 连接。'
        : '');

  const serverName = boundServerId || target.serverId || '当前 Server';
  const scopeInfo = scopeSummary(scope);
  // Avoid duplicating unavailable error when idle surface already displays it prominently.
  const headerFeedback = error || (!idle && unavailable ? unavailable : '');
  const runtimeOptions = (sources?.runtimes || []).map((runtime) => ({
    value: runtime.id,
    label: runtime.version ? `${runtime.label} ${runtime.version}` : runtime.label,
  }));
  const selectedRuntime = (sources?.runtimes || []).find((runtime) => runtime.id === browserChoice);
  const browserLabel = selectedRuntime
    ? `${selectedRuntime.label}${selectedRuntime.version ? ` / ${selectedRuntime.version}` : ''}`
    : capabilities?.browser
      ? `${capabilities.browser.vendor} / ${capabilities.browser.channel}`
      : '';
  const importOptions = [
    { value: '', label: '不导入' },
    ...(sources?.cookieSources || []).flatMap((source) => source.profiles
      .filter((profile) => profile.hasCookies)
      .map((profile) => ({ value: `${source.id}|${profile.id}`, label: `${source.label} · ${profile.name}` }))),
  ];
  const selectedImport = importChoice
    ? (sources?.cookieSources || [])
        .flatMap((source) => source.profiles.map((profile) => ({ source, profile })))
        .find((entry) => `${entry.source.id}|${entry.profile.id}` === importChoice)
    : null;
  const importSourceOptions = (sources?.runtimes || []).map((runtime) => ({
    value: runtime.id,
    label: runtime.label,
  }));
  const importNoticeText = selectedImport
    ? `会从 ${selectedImport.source.label} · ${selectedImport.profile.name} 读取 Cookie 写入本次独立资料；不复制密码、不上传，macOS 可能请求钥匙串权限。`
    : '';
  const fingerprintSummary = fingerprint
    ? [
        `${fingerprint.browserName} ${String(fingerprint.browserVersion).split('.')[0]}`,
        fingerprint.locale,
        fingerprint.timezone,
        `${fingerprint.hardwareConcurrency} 核`,
        `${fingerprint.deviceMemory} GB`,
      ].filter(Boolean).join(' · ')
    : '';
  const launchOptions = idle ? (
    <div className={styles.launchOptions}>
      <div className={styles.launchOptionGrid}>
        <label className={styles.optionField}>
          <span className={styles.optionLabel}>执行浏览器</span>
          <Select
            size="small"
            value={browserChoice || undefined}
            placeholder="默认"
            options={runtimeOptions}
            disabled={runtimeOptions.length === 0}
            onChange={(value) => { browserTouchedRef.current = true; setBrowserChoice(String(value)); }}
          />
        </label>
        <label className={styles.optionField}>
          <span className={styles.optionLabel}>启动时导入</span>
          <Select
            size="small"
            value={importChoice}
            options={importOptions}
            disabled={!sources?.cookieImportSupported || importOptions.length <= 1}
            onChange={(value) => setImportChoice(String(value))}
          />
        </label>
        <label className={styles.optionField}>
          <span className={styles.optionLabel}>画面尺寸</span>
          <Select
            size="small"
            value={sizePreset}
            options={launchSizePresets.map((preset) => ({ value: preset.value, label: preset.label }))}
            onChange={(value) => setSizePreset(String(value))}
          />
        </label>
        {importChoice ? (
          <label className={styles.optionField}>
            <span className={styles.optionLabel}>仅导入站点</span>
            <Input
              size="small"
              value={importDomain}
              placeholder="留空表示全部 Cookie"
              onChange={(event) => setImportDomain(event.target.value)}
            />
          </label>
        ) : null}
      </div>
      {importNoticeText ? <p className={styles.optionNote}>{importNoticeText}</p> : null}
      <p className={styles.optionNote}>
        {fingerprintSummary ? `指纹：${fingerprintSummary}` : '指纹：读取中'}
        {fingerprint?.proxyLabel || fingerprint?.proxySelector
          ? ` · 代理 ${fingerprint.proxyLabel || fingerprint.proxySelector}`
          : fingerprint?.proxyMode === 'direct' ? ' · 代理直连' : ''}
        {' '}
        <AppButton
          size="small"
          type="link"
          loading={fingerprintBusy}
          disabled={!idle || fingerprintBusy}
          title={fingerprintError || '选择机型、地区与代理出口'}
          onClick={openFingerprintEditor}
        >
          编辑指纹
        </AppButton>
      </p>
    </div>
  ) : null;

  return (
    <section
      className={`${styles.root}${embedded ? ` ${styles.embedded}` : ''}`}
      aria-label={embedded ? '虚拟电脑内部浏览器' : '所选 Server 的浏览器'}
    >
      <div className={styles.header}>
        <BrowserToolbar
          url={url}
          interactive={interactive}
          textEnabled={textEnabled}
          idle={idle}
          canStart={canStart}
          composerOpen={composerOpen}
          onUrlChange={setUrl}
          onNavigate={navigate}
          onKeyCommand={(key) => { send({ type: 'key', key }); }}
          onToggleComposer={() => setComposerOpen((open) => !open)}
          onStart={start}
          onStop={stop}
        />

        <BrowserStatusBar
          state={state}
          serverName={serverName}
          capabilities={capabilities}
          browserLabel={browserLabel}
          capabilityLoading={capabilityLoading}
          scopeLabel={scopeInfo.label}
          idle={idle}
          active={active}
          frameFresh={frameFresh}
          importEnabled={active}
          importBusy={importBusy}
          onImport={openImportModal}
          onOpenFloat={onOpenFloat}
          onDetachWindow={onDetachWindow}
          onOpenSessions={onOpenSessions}
          onRetryCapabilities={() => retryCapabilitiesRef.current?.()}
        />

        {headerFeedback ? (
          <div className={styles.feedbackRow}>
            <InlineNote
              tone="error"
              action={
                idle && canStart ? (
                  <AppButton size="small" type="link" onClick={start}>
                    重新启动
                  </AppButton>
                ) : null
              }
            >
              {headerFeedback}
            </InlineNote>
          </div>
        ) : null}
        {importNotice ? (
          <div className={styles.feedbackRow}>
            <InlineNote tone="info">{importNotice}</InlineNote>
          </div>
        ) : null}
      </div>

      <div ref={surfaceRef} className={styles.surface} aria-busy={state === 'connecting' || state === 'starting' || (idle && capabilityLoading)}>
        {!active ? (
          <BrowserSurfacePlaceholder
            state={state}
            capabilityLoading={capabilityLoading}
            hasCapabilities={Boolean(capabilities)}
            unavailable={unavailable}
            canStart={canStart}
            resume={resume}
            launchOptions={launchOptions}
            onStart={start}
            onRetryCapabilities={() => retryCapabilitiesRef.current?.()}
            onStop={stop}
          />
        ) : null}

        <canvas
          ref={canvasRef}
          className={styles.canvas}
          tabIndex={interactive ? 0 : -1}
          aria-label="实时浏览器画面；单指轻点或滑动滚动，中文和软键盘请使用文字输入"
          style={{ display: active ? 'block' : 'none' }}
          {...input.canvasProps}
        />

        {active && !frameFresh ? (
          <div className={styles.staleBanner} role="status" aria-live="polite">
            <span className={styles.staleBadge}>
              <WarningOutlined aria-hidden="true" />
              <span>等待新画面，输入已暂停</span>
            </span>
          </div>
        ) : null}
      </div>

      {composerOpen ? <BrowserTextComposer disabled={!textEnabled} send={send} /> : null}

      <Modal
        title="从其他浏览器导入"
        zIndex={1400}
        open={importOpen}
        onCancel={() => setImportOpen(false)}
        footer={[
          <AppButton key="cancel" size="small" onClick={() => setImportOpen(false)}>取消</AppButton>,
          <AppButton key="cookies" size="small" disabled={!importChoice || importBusy} onClick={() => submitImport()}>仅导入 Cookie</AppButton>,
          <AppButton key="open" size="small" type="primary" disabled={!importTabUrl || importBusy} onClick={() => submitImport(importTabUrl)}>
            导入并打开此页
          </AppButton>,
        ]}
      >
        <div className={styles.importForm}>
          <label className={styles.optionField}>
            <span className={styles.optionLabel}>来源浏览器</span>
            <Select
              style={{ minWidth: 240 }}
              value={tabSourceBrowser || undefined}
              placeholder="选择来源浏览器"
              options={importSourceOptions}
              onChange={(value) => { setTabSourceBrowser(String(value)); setImportTabUrl(''); }}
            />
          </label>
          <label className={styles.optionField}>
            <span className={styles.optionLabel}>打开标签页</span>
            <Select
              style={{ minWidth: 320 }}
              value={importTabUrl || undefined}
              loading={importTabsLoading}
              placeholder={importTabs.length ? '选择一个正在打开的页面' : '未发现运行中的标签页'}
              options={importTabs.map((tab) => {
                let host = '';
                try { host = new URL(tab.url).hostname; } catch (_) { /* keep the title */ }
                return { value: tab.url, label: host ? `${tab.title || tab.url} · ${host}` : (tab.title || tab.url) };
              })}
              onChange={(value) => {
                const next = String(value);
                setImportTabUrl(next);
                try { setImportDomain(new URL(next).hostname); } catch (_) { /* keep the domain */ }
              }}
            />
          </label>
          <label className={styles.optionField}>
            <span className={styles.optionLabel}>仅导入站点</span>
            <Input
              size="small"
              value={importDomain}
              placeholder="留空表示全部 Cookie；选择标签页会自动填入"
              onChange={(event) => setImportDomain(event.target.value)}
            />
          </label>
          {importTabsError ? <p className={styles.optionNote}>{importTabsError}</p> : null}
          {sources?.reason ? (
            <p className={styles.optionNote}>
              {browserViewErrorMessage(sources.reason, 'capability')}
              {sources.permissionHint ? `（${sources.permissionHint}）` : ''}
            </p>
          ) : null}
          <p className={styles.optionNote}>
            选择标签页后会自动备份该浏览器的资料 Cookie 并注入当前浏览器；首次可能短暂打开 Terminal 完成读取，窗口会自动关闭。
            Cookie 不会上传到其他设备。
          </p>
        </div>
      </Modal>

      <Modal
        title="编辑指纹"
        zIndex={1400}
        open={fingerprintEditorOpen}
        onCancel={() => setFingerprintEditorOpen(false)}
        footer={[
          <AppButton key="cancel" size="small" onClick={() => setFingerprintEditorOpen(false)}>取消</AppButton>,
          <AppButton key="random" size="small" loading={fingerprintBusy} onClick={() => { setFingerprintEditorOpen(false); resetFingerprint(); }}>
            随机生成
          </AppButton>,
          <AppButton key="save" size="small" type="primary" loading={fingerprintBusy} onClick={saveFingerprint}>
            保存
          </AppButton>,
        ]}
      >
        <div className={styles.importForm}>
          <label className={styles.optionField}>
            <span className={styles.optionLabel}>机型</span>
            <Select
              style={{ minWidth: 280 }}
              value={fingerprintMachine}
              options={fingerprintMachines.map((machine) => ({ value: machine.key, label: machine.label }))}
              onChange={(value) => setFingerprintMachine(String(value))}
            />
          </label>
          <label className={styles.optionField}>
            <span className={styles.optionLabel}>地区</span>
            <Select
              style={{ minWidth: 280 }}
              value={fingerprintRegion}
              options={fingerprintRegions.map((region) => ({ value: region.key, label: region.label }))}
              onChange={(value) => setFingerprintRegion(String(value))}
            />
          </label>
          <label className={styles.optionField}>
            <span className={styles.optionLabel}>执行浏览器</span>
            <Select
              style={{ minWidth: 220 }}
              value={fingerprintBrowser || undefined}
              options={(sources?.runtimes || []).map((runtime) => ({ value: runtime.id, label: runtime.label }))}
              onChange={(value) => setFingerprintBrowser(String(value))}
            />
          </label>
          <label className={styles.optionField}>
            <span className={styles.optionLabel}>代理</span>
            <Select
              style={{ minWidth: 260 }}
              value={fingerprintProxy}
              options={[
                { value: '', label: '跟随 Server 默认' },
                { value: '__direct', label: '直连' },
                ...proxyCandidates.options.map((option) => ({
                  value: option.value,
                  label: option.label,
                  disabled: option.disabled,
                })),
              ]}
              onChange={(value) => {
                proxyProbeGeneration.current += 1;
                setFingerprintProxy(String(value));
                setProxyProbe(null);
                setProxyProbeError('');
                setProxyProbeBusy(false);
              }}
            />
          </label>
          {fingerprintProxy && fingerprintProxy !== '__direct'
            ? (() => {
                const issue = proxyCandidates.issue(fingerprintProxy);
                if (issue) return <p className={styles.optionNote}>{issue}</p>;
                const city = proxyCandidates.bySelector.get(fingerprintProxy)?.city;
                const timezone = timezoneForProxyCity(city);
                const regionTimezone = fingerprintRegions.find((item) => item.key === fingerprintRegion)?.timezone;
                if (!timezone || timezone === regionTimezone) return null;
                return <p className={styles.optionNote}>出口 {city}，保存后时区将使用 {timezone}。</p>;
              })()
            : null}
          {proxyCandidates.problem ? <p className={styles.optionNote}>{proxyCandidates.problem}</p> : null}
          <div className={styles.probeRow}>
            <AppButton
              size="small"
              icon={<ThunderboltOutlined />}
              loading={proxyProbeBusy}
              disabled={!fingerprintProxy || fingerprintProxy === '__direct'}
              onClick={() => startProxyProbe(fingerprintProxy)}
            >
              {proxyProbe || proxyProbeError ? '重新检测' : '出口预检'}
            </AppButton>
            {proxyProbe ? (
              <span className={styles.probeResult}>
                <SettingStatusTag
                  compact
                  status={!proxyProbe.available || proxyProbe.challenged ? 'error' : 'applied'}
                  label={!proxyProbe.available
                    ? proxyProbe.error === 'proxy_unavailable' ? '出口不可用' : '检测失败'
                    : proxyProbe.challenged ? 'Google 高风险' : '出口正常'}
                />
                {proxyProbe.ip ? <span className={styles.probeMeta}>{proxyProbe.ip}</span> : null}
                {typeof proxyProbe.elapsedMs === 'number' ? <span className={styles.probeMeta}>{proxyProbe.elapsedMs} ms</span> : null}
              </span>
            ) : null}
            {!proxyProbe && !proxyProbeError && (!fingerprintProxy || fingerprintProxy === '__direct') ? (
              <span className={styles.probeMeta}>{fingerprintProxy === '__direct' ? '直连出口，无需检测' : '跟随 Server 默认出口'}</span>
            ) : null}
            {proxyProbeError ? <span className={styles.probeError}>{proxyProbeError}</span> : null}
          </div>
          {proxyProbe?.challenged ? (
            <p className={styles.optionNote}>该出口当前被 Google 标记，建议换一个节点。</p>
          ) : proxyProbe && !proxyProbe.available ? (
            <p className={styles.optionNote}>
              {proxyProbe.error === 'proxy_unavailable'
                ? '出口没有启动成功，可重试或换一个节点。'
                : 'Google 检测没有完成，可重试。'}
            </p>
          ) : null}
          {fingerprintError ? <p className={styles.optionNote}>{fingerprintError}</p> : null}
          <p className={styles.optionNote}>
            保存后下次启动生效；运行中的会话不能修改。执行浏览器版本跟随 Server 已安装版本。
          </p>
        </div>
      </Modal>
    </section>
  );
}

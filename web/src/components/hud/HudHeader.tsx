import { useActiveDeviceScope } from '@/hooks/use-device-operation-scope';
import { useCallback, useEffect, useState, type MouseEvent } from 'react';
import { useNavigate } from 'react-router-dom';
import { useThemeMode } from '@/hooks/use-theme-mode';
import { applyThemeModeAnimated } from '@/services/theme-transition';
import { crossTabSync } from '@/services/cross-tab-session-sync';
import type { HudGatewayState } from './use-hud-telemetry';
import { useHudTelemetry } from './use-hud-telemetry';
import { useMobileMode } from '@/mobile/use-mobile-mode';
import { useHudPreferences } from './use-hud-preferences';
import AnimatedValue from '@/components/ui/AnimatedValue';
import { formatHudCount, formatHudPercent, formatHudUptime } from './hud-format';
import HudCube from './HudCube';
import styles from './hud-header.module.css';

const GATEWAY_LABEL: Record<HudGatewayState, { text: string; tone: 'ok' | 'warn' | 'err' | 'info' }> = {
  connecting: { text: 'SYNCING', tone: 'info' },
  online: { text: 'ONLINE', tone: 'ok' },
  degraded: { text: 'DEGRADED', tone: 'warn' },
  empty: { text: 'NO ACCOUNTS', tone: 'warn' },
  offline: { text: 'OFFLINE', tone: 'err' },
};

const ORBITAL_RADIUS = 7;
const ORBITAL_CIRCUMFERENCE = 2 * Math.PI * ORBITAL_RADIUS;

function HudOrbitalRing({ percent, tone }: { percent: number; tone: 'info' | 'ok' | 'warn' | 'err' }) {
  const clamped = Math.max(0, Math.min(100, percent));
  const dashOffset = ORBITAL_CIRCUMFERENCE * (1 - clamped / 100);
  return (
    <svg
      className={`${styles.orbitalRing} ${styles[`orbital_${tone}`]}`}
      viewBox="0 0 18 18"
      width="18"
      height="18"
      aria-hidden="true"
    >
      <circle cx="9" cy="9" r={ORBITAL_RADIUS} className={styles.orbitalTrack} />
      <circle
        cx="9"
        cy="9"
        r={ORBITAL_RADIUS}
        className={styles.orbitalFill}
        strokeDasharray={ORBITAL_CIRCUMFERENCE}
        strokeDashoffset={dashOffset}
        transform="rotate(-90 9 9)"
      />
    </svg>
  );
}

/** HUD 品牌区：3D 切面果冻弹跳全息棱镜魔方 + 品牌标识（全 span 短语级 DOM，点击或按回车/空格同时触发弹跳与返回首页）。 */
export function HudBrand({ onActivate }: { logo?: string; onActivate?: () => void }) {
  const navigate = useNavigate();
  const handleBrandActivate = useCallback(() => {
    if (onActivate) {
      onActivate();
      return;
    }
    navigate('/');
  }, [navigate, onActivate]);

  return (
    <span className={styles.brand}>
      <span className={styles.brandCubeSlot}>
        <HudCube
          size={20}
          mode="brand"
          tone="cyan"
          interactive
          label="AI_HOME 全息魔方（点击或按回车返回首页并触发果冻弹跳）"
          onActivate={handleBrandActivate}
        />
      </span>
      <span className={styles.brandText}>
        <span className={styles.brandTitle}>AI_HOME</span>
        <span className={styles.brandTag}>ACCOUNTS · GATEWAY</span>
      </span>
    </span>
  );
}

/**
 * 顶栏遥测条：全部来自 /webui/management/status 的真实字段
 * （网关状态、可调度 / 总账号、冷却账号、成功率、请求总数、调度策略、运行时长）。
 */
export function HudTelemetryBar({ enabled: requested }: { enabled: boolean }) {
  // 手机视口由移动端 HUD 顶栏自己轮询；桌面顶栏被隐藏时不再重复请求
  const mobile = useMobileMode();
  return <DeviceTelemetry key={useActiveDeviceScope()} enabled={requested && !mobile} />;
}

function DeviceTelemetry({ enabled }: { enabled: boolean }) {
  const { state, status, receivedAt, reconnecting } = useHudTelemetry(enabled);
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    if (!enabled) return undefined;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [enabled]);

  if (!enabled) return null;

  const gateway = GATEWAY_LABEL[state];
  const uptimeSec = status && receivedAt ? status.uptimeSec + Math.max(0, (now - receivedAt) / 1000) : null;
  const gatewayStatus = status?.requestScope === 'gateway' ? status : null;
  const hasRequests = Boolean(gatewayStatus?.totalRequests);
  const cooldown = Number(status?.cooldownAccounts || 0);

  return (
    <div className={styles.telemetry} aria-label="网关遥测">
      <div className={styles.cell}>
        <span className="hud-label">GATEWAY</span>
        <span className={`${styles.value} ${styles[`tone_${gateway.tone}`]}`}>
          <span className={`hud-led hud-led--${gateway.tone}${state === 'online' ? ' hud-led--live' : ''}`} />
          {gateway.text}
          {/* 轮询失败但还没到离线阈值：保留上一次状态，只提示正在重连，不闪 OFFLINE。 */}
          {reconnecting ? <span className="hud-label" title="网关请求失败，正在重试"> · RETRY</span> : null}
        </span>
      </div>
      <span className={styles.divider} />
      <div className={styles.cell}>
        <span className="hud-label">ACCOUNTS</span>
        <span className={`${styles.value} ${styles.tone_info}`}>
          {status && status.totalAccounts > 0 ? (
            <HudOrbitalRing percent={(status.activeAccounts / status.totalAccounts) * 100} tone="info" />
          ) : null}
          {status ? (
            <AnimatedValue changeKey={`${status.activeAccounts}/${status.totalAccounts}`}>
              {`${formatHudCount(status.activeAccounts)} / ${formatHudCount(status.totalAccounts)}`}
            </AnimatedValue>
          ) : '—'}
        </span>
      </div>
      <span className={styles.divider} />
      <div className={`${styles.cell} ${styles.optional}`}>
        <span className="hud-label">COOLDOWN</span>
        <span className={`${styles.value} ${cooldown > 0 ? styles.tone_warn : styles.tone_muted}`}>
          {status ? <AnimatedValue changeKey={cooldown}>{formatHudCount(cooldown)}</AnimatedValue> : '—'}
        </span>
      </div>
      <span className={`${styles.divider} ${styles.optional}`} />
      <div className={styles.cell}>
        <span className="hud-label">SUCCESS</span>
        <span className={`${styles.value} ${hasRequests ? styles.tone_ok : styles.tone_muted}`}>
          {hasRequests && typeof status?.successRate === 'number' ? (
            <HudOrbitalRing percent={status.successRate} tone={status.successRate >= 90 ? 'ok' : status.successRate >= 70 ? 'warn' : 'err'} />
          ) : null}
          {hasRequests ? <AnimatedValue changeKey={formatHudPercent(status?.successRate)}>{formatHudPercent(status?.successRate)}</AnimatedValue> : '—'}
        </span>
      </div>
      <span className={styles.divider} />
      <div className={`${styles.cell} ${styles.optional}`}>
        <span className="hud-label">REQUESTS</span>
        <span className={styles.value}>
          {gatewayStatus ? <AnimatedValue changeKey={gatewayStatus.totalRequests}>{formatHudCount(gatewayStatus.totalRequests)}</AnimatedValue> : '—'}
        </span>
      </div>
      <span className={`${styles.divider} ${styles.optional}`} />
      <div className={`${styles.cell} ${styles.optionalWide}`}>
        <span className="hud-label">STRATEGY</span>
        <span className={`${styles.value} ${styles.tone_warn}`}>{status?.strategy ? status.strategy.toUpperCase() : '—'}</span>
      </div>
      <span className={`${styles.divider} ${styles.optionalWide}`} />
      <div className={styles.cell}>
        <span className="hud-label">UPTIME</span>
        <span className={styles.value}>{uptimeSec === null ? '—' : formatHudUptime(uptimeSec)}</span>
      </div>
    </div>
  );
}

/** HUD 开关组：音效、CRT 扫描线、深色 / 日光主题。 */
export function HudToggles() {
  const [prefs, setPrefs] = useHudPreferences();
  const theme = useThemeMode();

  const toggleTheme = (event?: MouseEvent<HTMLButtonElement>) => {
    const next = theme === 'dark' ? 'light' : 'dark';
    let origin: { x: number; y: number } | undefined;
    if (event && (event.clientX > 0 || event.clientY > 0)) {
      origin = { x: event.clientX, y: event.clientY };
    } else if (event?.currentTarget) {
      const rect = event.currentTarget.getBoundingClientRect();
      if (rect.width > 0) origin = { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
    }
    applyThemeModeAnimated(next, origin);
    crossTabSync.broadcast('THEME_CHANGED', { theme: next });
  };

  return (
    <div className={styles.toggles}>
      <button
        type="button"
        className={styles.toggle}
        aria-pressed={prefs.sfx}
        title="切换 Web Audio 交互音效"
        onClick={() => setPrefs({ sfx: !prefs.sfx })}
      >
        <span className={styles.toggleKey}>SFX</span>
        <span className={prefs.sfx ? styles.toggleOn : styles.toggleOff}>{prefs.sfx ? 'ON' : 'MUTE'}</span>
      </button>
      <button
        type="button"
        className={styles.toggle}
        aria-pressed={prefs.crt}
        title="切换 CRT 扫描线"
        onClick={() => setPrefs({ crt: !prefs.crt })}
      >
        <span className={styles.toggleKey}>CRT</span>
        <span className={prefs.crt ? styles.toggleOn : styles.toggleOff}>{prefs.crt ? 'ON' : 'OFF'}</span>
      </button>
      <button
        type="button"
        className={styles.toggle}
        title="切换深色 / 日光 HUD"
        onClick={toggleTheme}
      >
        <span className={styles.toggleKey}>MODE</span>
        <span className={styles.toggleOn}>{theme === 'dark' ? 'NIGHT' : 'DAY'}</span>
      </button>
    </div>
  );
}

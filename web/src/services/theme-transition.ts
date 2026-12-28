// 主题切换的进场包装：默认整页交叉淡入；带点击/控件波源坐标时走「径向色散光波」。
//
// 为什么不用逐元素 transition：主题翻转改的是 :root 上的 CSS 变量，几乎每个节点都会变色；
// 给 * 加 transition 会让一次翻转重排/重绘上万次。View Transitions 在合成器快照上完成。
// 径向光波在圆形 clip-path 揭示之上叠加三层同心波环（青冷色差环、品红暖色差环、主色亮核环），
// 与 clip-path 使用同一时长与缓动曲线，保证波环恰好骑在新旧主题分界线上推进；
// 所有动画 fill:'none'，结束/打断/超时兜底都会彻底清理 overlay 与 :root 临时属性。

import type { ThemeMode } from '@/services/theme-mode';
import { applyThemeMode } from '@/services/theme-persistence';
import {
  canStartCompositorTransition,
  runThemeViewTransition,
  type ViewTransitionDocument,
} from '@/services/view-transition';

export interface ThemeTransitionOrigin {
  x: number;
  y: number;
}

let activeWaveCancel: (() => void) | null = null;
let activeSweepToken: symbol | null = null;

function readSweepDurationMs(root: HTMLElement): number {
  try {
    const raw = window.getComputedStyle(root).getPropertyValue('--motion-theme-sweep').trim();
    const parsed = Number.parseFloat(raw);
    if (!Number.isFinite(parsed) || parsed <= 0) return 420;
    return raw.endsWith('ms') ? parsed : raw.endsWith('s') ? parsed * 1000 : 420;
  } catch {
    return 420;
  }
}

function clearRootRadialVars(root: HTMLElement): void {
  root.removeAttribute('data-vt-radial');
  root.style.removeProperty('--vt-theme-x');
  root.style.removeProperty('--vt-theme-y');
  root.style.removeProperty('--vt-theme-r');
}

function spawnChromaticWave(
  root: HTMLElement,
  origin: ThemeTransitionOrigin,
  radius: number,
  durationMs: number,
  easing: string,
): { overlay: HTMLDivElement; stop: () => void } | null {
  const doc = root.ownerDocument;
  if (!doc.body || typeof Element === 'undefined' || typeof Element.prototype.animate !== 'function') {
    return null;
  }

  const overlay = doc.createElement('div');
  overlay.className = 'aih-theme-wave-overlay';
  overlay.setAttribute('aria-hidden', 'true');
  overlay.dataset.themeWave = '';
  overlay.style.setProperty('--vt-wave-x', `${origin.x.toFixed(1)}px`);
  overlay.style.setProperty('--vt-wave-y', `${origin.y.toFixed(1)}px`);
  overlay.style.setProperty('--vt-wave-r', `${radius}px`);

  const ringSpecs = [
    { cls: 'aih-theme-wave-ring aih-theme-wave-ring-cool', scaleTo: 0.985, peakOpacity: 0.9 },
    { cls: 'aih-theme-wave-ring aih-theme-wave-ring-warm', scaleTo: 1.02, peakOpacity: 0.85 },
    { cls: 'aih-theme-wave-ring aih-theme-wave-ring-core', scaleTo: 1, peakOpacity: 1 },
  ];
  const animations: Animation[] = [];
  for (const spec of ringSpecs) {
    const ring = doc.createElement('i');
    ring.className = spec.cls;
    overlay.appendChild(ring);
    animations.push(
      ring.animate(
        [{ transform: 'scale(0)' }, { transform: `scale(${spec.scaleTo})` }],
        { duration: durationMs, easing, fill: 'none' },
      ),
      ring.animate(
        [
          { opacity: 0, offset: 0 },
          { opacity: spec.peakOpacity, offset: 0.08 },
          { opacity: spec.peakOpacity, offset: 0.72 },
          { opacity: 0, offset: 1 },
        ],
        { duration: durationMs, easing: 'linear', fill: 'none' },
      ),
    );
  }
  doc.body.appendChild(overlay);

  const stop = () => {
    for (const anim of animations) {
      try { anim.cancel(); } catch { /* 忽略已完成动画的取消异常 */ }
    }
    overlay.remove();
  };
  return { overlay, stop };
}

export function applyThemeModeAnimated(mode: ThemeMode, origin?: ThemeTransitionOrigin): void {
  const doc = typeof document === 'undefined' ? null : document;
  const root = doc ? doc.documentElement : null;

  // 快速连点互斥：立即结算上一次光波的清理，不让旧波环或旧属性残留。
  if (activeWaveCancel) {
    const prevCancel = activeWaveCancel;
    activeWaveCancel = null;
    prevCancel();
  }

  const canSweep = Boolean(
    root
    && doc
    && origin
    && Number.isFinite(origin.x)
    && Number.isFinite(origin.y)
    && (origin.x > 0 || origin.y > 0)
    && canStartCompositorTransition(doc as ViewTransitionDocument),
  );

  if (!root || !doc || !canSweep || !origin) {
    activeSweepToken = null;
    if (root) clearRootRadialVars(root);
    runThemeViewTransition(() => applyThemeMode(mode));
    return;
  }

  const vw = window.innerWidth || 1440;
  const vh = window.innerHeight || 900;
  const radius = Math.ceil(Math.hypot(Math.max(origin.x, vw - origin.x), Math.max(origin.y, vh - origin.y)));
  const durationMs = readSweepDurationMs(root);
  const easing = 'cubic-bezier(0.22, 1, 0.36, 1)';
  const token = Symbol('theme-sweep');
  activeSweepToken = token;

  root.style.setProperty('--vt-theme-x', `${Math.round(origin.x)}px`);
  root.style.setProperty('--vt-theme-y', `${Math.round(origin.y)}px`);
  root.style.setProperty('--vt-theme-r', `${radius}px`);
  root.setAttribute('data-vt-radial', 'true');

  const wave = spawnChromaticWave(root, origin, radius, durationMs, easing);
  let timer: number | null = null;
  let cleaned = false;
  const cleanup = () => {
    if (cleaned) return;
    cleaned = true;
    if (timer !== null) {
      window.clearTimeout(timer);
      timer = null;
    }
    wave?.stop();
    if (activeWaveCancel === cleanup) activeWaveCancel = null;
    if (activeSweepToken === token) {
      activeSweepToken = null;
      clearRootRadialVars(root);
    }
  };
  activeWaveCancel = cleanup;
  timer = window.setTimeout(cleanup, durationMs + 1200);

  runThemeViewTransition(
    () => {
      applyThemeMode(mode);
    },
    cleanup,
  );
}

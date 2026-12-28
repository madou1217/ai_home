/**
 * 自研弹簧与液态滑块数学（仅使用标准物理/三次 Hermite 公式，零第三方依赖）。
 *
 * 设计要点：
 *  - 关键帧全部由函数预先采样成数值，用 WAAPI 以 easing: 'linear' + fill: 'none' 播放；
 *  - 元素的静态内联样式就是终点值，动画结束后不留任何残留 animation / 额外 transform；
 *  - 时长读取 design-tokens 的 --motion-*（prefers-reduced-motion 下 token 为 0ms，自动静止）。
 */

export interface SpringSpec {
  /** 响应周期（秒），越小越快 */
  response: number;
  /** 阻尼比：1 为临界阻尼（无回弹），<1 带轻微过冲 */
  dampingFraction: number;
}

const clamp01 = (value: number): number => Math.max(0, Math.min(1, value));

/** 阻尼谐振子解析解：t 秒时刻的归一化位移（0 → 1）。 */
export function springProgress(timeSec: number, spring: SpringSpec): number {
  const t = Math.max(0, timeSec);
  const omega = (2 * Math.PI) / spring.response;
  const z = spring.dampingFraction;
  if (z >= 1) {
    const phase = omega * t;
    return 1 - Math.exp(-phase) * (1 + phase);
  }
  const root = Math.sqrt(1 - z * z);
  const envelope = Math.exp(-z * omega * t);
  const phase = omega * root * t;
  return 1 - envelope * (Math.cos(phase) + (z * Math.sin(phase)) / root);
}

/** 预采样弹簧曲线（0..1 共 count+1 个进度值），末项精确为 1。 */
export function sampleSpringProgress(spring: SpringSpec, count = 24): number[] {
  const endValue = springProgress(spring.response, spring) || 1;
  return Array.from({ length: count + 1 }, (_, index) => {
    if (index === 0) return 0;
    if (index === count) return 1;
    return clamp01(springProgress((index / count) * spring.response, spring) / endValue);
  });
}

/**
 * 采样「阻尼正弦脉冲」回弹缩放关键帧：起点精确为 startScale，峰值精确归一到 peakScale，终点精确为 1。
 * 用于复制成功、状态确认等轻量微交互；配合 fill:'none' 播放结束后不留任何 transform。
 */
export function buildSpringPopFrames(
  peakScale = 1.24,
  startScale = 0.88,
  dampingFraction = 0.24,
  count = 20
): Keyframe[] {
  const omega = 1;
  const root = Math.sqrt(Math.max(1e-4, 1 - dampingFraction * dampingFraction));
  const raw: number[] = Array.from({ length: count + 1 }, (_, i) => {
    if (i === 0) return startScale;
    if (i === count) return 1;
    const t = i / count;
    // 欠阻尼正弦脉冲：从 0 迅速正向鼓起，再阻尼回落并微幅过冲负向
    const pulse = Math.exp(-dampingFraction * omega * t * 7) * Math.sin(omega * root * t * 7) / root;
    return pulse;
  });
  let peak = 0;
  for (let i = 1; i < count; i += 1) peak = Math.max(peak, raw[i] as number);
  const amp = peak > 1e-6 ? (peakScale - 1) / peak : 0;
  return raw.map((v, i) => {
    let s = i === 0 ? startScale : 1 + v * amp;
    if (i === count) s = 1;
    return { transform: `scale(${s.toFixed(4)})` };
  });
}

/**
 * 保单调三次 Hermite（Fritsch–Carlson 调和平均切线）：
 * 经过 (0,0) -> (split, mid) -> (1,1) 的 C1 连续曲线，严格单调不超调，首尾切线为 0。
 * split/mid 控制前段速度比例：右边缘用前快曲线先探出，左边缘用后追曲线再收拢，形成液态拉伸。
 */
export function monotoneHermite(progress: number, split: number, mid: number): number {
  const p = clamp01(progress);
  const h1 = split;
  const h2 = 1 - split;
  const d1 = mid / h1;
  const d2 = (1 - mid) / h2;
  // 内点切线（对 dv/dp 取调和平均，保证 |t/d| < 2 的单调条件）
  const t1 = (2 * d1 * d2) / (d1 + d2);
  if (p <= split) {
    const u = h1 > 0 ? p / h1 : 1;
    const u2 = u * u;
    const u3 = u2 * u;
    // m0 = 0, m1_local = t1 * h1
    const m1 = t1 * h1; // v0 = 0、m0 = 0 的两项为 0 已省略
    return (-2 * u3 + 3 * u2) * mid + (u3 - u2) * m1;
  }
  const u = h2 > 0 ? (p - split) / h2 : 1;
  const u2 = u * u;
  const u3 = u2 * u;
  const m0 = t1 * h2; // m1_local = 0
  return (2 * u3 - 3 * u2 + 1) * mid + (u3 - 2 * u2 + u) * m0 + (-2 * u3 + 3 * u2) * 1;
}

// 前探曲线（右边缘早行）与追随曲线（左边缘晚收）
const LEAD_SPLIT = 0.42;
const LEAD_MID = 0.86;
const TRAIL_SPLIT = 0.34;
const TRAIL_MID = 0.14;


/**
 * 生成液态滑块关键帧（配合 transform-origin: 0 0 与静态 width = toWidth 使用）。
 * 往右滑时右边缘先伸、左边缘后收；往左滑时镜像（左边缘先伸、右边缘后收）。
 */
export function buildLiquidThumbFrames(
  fromLeft: number,
  fromWidth: number,
  toLeft: number,
  toWidth: number,
  sampleCount = 28
): Keyframe[] {
  const movingRight = toLeft >= fromLeft;
  const fromRight = fromLeft + fromWidth;
  const toRight = toLeft + toWidth;
  const frames: Keyframe[] = [];

  for (let i = 0; i <= sampleCount; i += 1) {
    const p = i / sampleCount;
    let leftProgress: number;
    let rightProgress: number;
    if (p === 0) {
      leftProgress = 0;
      rightProgress = 0;
    } else if (p === 1) {
      leftProgress = 1;
      rightProgress = 1;
    } else {
      const lead = monotoneHermite(p, LEAD_SPLIT, LEAD_MID);
      const trail = monotoneHermite(p, TRAIL_SPLIT, TRAIL_MID);
      leftProgress = movingRight ? trail : lead;
      rightProgress = movingRight ? lead : trail;
    }
    const curLeft = i === sampleCount ? toLeft : fromLeft + (toLeft - fromLeft) * leftProgress;
    const curRight = i === sampleCount ? toRight : fromRight + (toRight - fromRight) * rightProgress;
    const curWidth = Math.max(2, curRight - curLeft);
    const scaleX = toWidth > 0 ? curWidth / toWidth : 1;
    const tx = i === sampleCount ? toLeft : curLeft;
    const sx = i === sampleCount ? 1 : scaleX;
    frames.push({
      transform: `translate3d(${tx.toFixed(2)}px, 0, 0) scaleX(${sx.toFixed(4)})`,
      offset: p,
    });
  }
  return frames;
}

export function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined') return true;
  try {
    return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  } catch {
    return false;
  }
}

/** 读取 --motion-* token 的毫秒数；reduced-motion 下 token 被置为 0ms 时返回 0。 */
export function readMotionDurationMs(node: HTMLElement, token = '--motion-slow', fallbackMs = 240): number {
  if (prefersReducedMotion()) return 0;
  try {
    const raw = window.getComputedStyle(node).getPropertyValue(token).trim();
    const parsed = Number.parseFloat(raw);
    if (!Number.isFinite(parsed) || parsed <= 0) return 0;
    return raw.endsWith('ms') ? parsed : raw.endsWith('s') ? parsed * 1000 : parsed;
  } catch {
    return fallbackMs;
  }
}

/** 分段按钮组的方向键漫游（←/→ 循环、Home/End 跳首尾；复用按钮自身 click 切换状态）。 */
export function handleSegmentedArrowKey(event: { key: string; currentTarget: HTMLElement; preventDefault: () => void }): void {
  if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight' && event.key !== 'Home' && event.key !== 'End') return;
  const buttons = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('button:not([disabled])'));
  if (buttons.length === 0) return;
  const current = buttons.indexOf(document.activeElement as HTMLButtonElement);
  let next = current < 0 ? 0 : current;
  if (event.key === 'ArrowRight') next = current < 0 ? 0 : (current + 1) % buttons.length;
  else if (event.key === 'ArrowLeft') next = current < 0 ? buttons.length - 1 : (current - 1 + buttons.length) % buttons.length;
  else if (event.key === 'Home') next = 0;
  else if (event.key === 'End') next = buttons.length - 1;
  event.preventDefault();
  buttons[next].focus();
  buttons[next].click();
}

import { useLayoutEffect, useRef } from 'react';
import { buildLiquidThumbFrames, readMotionDurationMs } from '@/utils/spring-motion';

interface Bounds {
  left: number;
  width: number;
}

/**
 * 测量第 index 个 [data-liquid-item] 按钮相对容器 padding box 的位置与宽度。
 * 绝对定位子元素的原点在 padding box（不含 border），因此必须减去容器 clientLeft 左边界宽度。
 */
function measureItem(container: HTMLElement | null, index: number): Bounds | null {
  if (!container) return null;
  const items = container.querySelectorAll<HTMLElement>('[data-liquid-item]');
  const target = items[index];
  if (!target || !target.isConnected) return null;
  const cRect = container.getBoundingClientRect();
  const tRect = target.getBoundingClientRect();
  if (cRect.width <= 0 || tRect.width <= 0) return null;
  return { left: tRect.left - cRect.left - container.clientLeft, width: tRect.width };
}

/**
 * 液态滑块 hook：用 WAAPI 液态关键帧过渡，静态样式始终为终点值（结束后零 transform 残留）。
 *
 * 细节约束：
 *  - 首次挂载（或布局结构切换如 compact 改变）直接落位，不从左上角 (0,0) 飞入；
 *  - ResizeObserver 与字体就绪后重测宽度，纯尺寸变化直接贴合不制造假位移动画；
 *  - 时长取 --motion-slow（reduced-motion 下为 0ms，跳过动画直接落位）。
 */
export function useLiquidThumb<T extends HTMLElement = HTMLDivElement>(
  activeIndex: number,
  layoutKey?: string | number | boolean
) {
  const containerRef = useRef<T | null>(null);
  const thumbRef = useRef<HTMLSpanElement | null>(null);
  const prevRef = useRef<Bounds | null>(null);
  const prevLayoutRef = useRef<string | number | boolean | undefined>(layoutKey);
  const animRef = useRef<Animation | null>(null);
  const activeIndexRef = useRef(activeIndex);
  activeIndexRef.current = activeIndex;

  useLayoutEffect(() => {
    const thumb = thumbRef.current;
    if (!thumb) return;
    const next = measureItem(containerRef.current, activeIndex);
    if (!next) return;

    const commitStatic = (bounds: Bounds) => {
      thumb.style.width = `${bounds.width}px`;
      thumb.style.transform = `translate3d(${bounds.left}px, 0, 0)`;
    };

    const layoutChanged = prevLayoutRef.current !== layoutKey;
    prevLayoutRef.current = layoutKey;
    const prev = prevRef.current;
    prevRef.current = next;

    animRef.current?.cancel();
    animRef.current = null;
    commitStatic(next);

    if (!prev || layoutChanged) return;
    if (Math.abs(prev.left - next.left) < 0.5 && Math.abs(prev.width - next.width) < 0.5) return;

    const duration = readMotionDurationMs(thumb, '--motion-slow', 240);
    if (duration <= 0) return;

    const frames = buildLiquidThumbFrames(prev.left, prev.width, next.left, next.width);
    animRef.current = thumb.animate(frames, { duration, easing: 'linear', fill: 'none' });
  }, [activeIndex, layoutKey]);

  useLayoutEffect(() => {
    const container = containerRef.current;
    if (!container) return undefined;

    const remeasureStatic = () => {
      const thumb = thumbRef.current;
      const next = measureItem(container, activeIndexRef.current);
      if (!thumb || !next) return;
      const prev = prevRef.current;
      if (prev && Math.abs(prev.left - next.left) < 0.25 && Math.abs(prev.width - next.width) < 0.25) return;
      animRef.current?.cancel();
      animRef.current = null;
      prevRef.current = next;
      thumb.style.width = `${next.width}px`;
      thumb.style.transform = `translate3d(${next.left}px, 0, 0)`;
    };

    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(remeasureStatic);
      ro.observe(container);
    }
    let fontCancelled = false;
    try {
      document.fonts?.ready.then(() => {
        if (!fontCancelled) remeasureStatic();
      }).catch(() => undefined);
    } catch {
      // 不支持 Font Loading API 时忽略
    }
    return () => {
      fontCancelled = true;
      ro?.disconnect();
      animRef.current?.cancel();
      animRef.current = null;
    };
  }, []);

  return { containerRef, thumbRef };
}

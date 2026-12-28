import { useLayoutEffect, useRef, type RefObject } from 'react';
import { buildSpringPopFrames, prefersReducedMotion, readMotionDurationMs } from '@/utils/spring-motion';

/**
 * 轻量弹性反馈（如复制成功、开关确认）：active 由 false 变为 true 时对目标元素播放一次
 * 弹簧过冲缩放，结束后不留 transform（fill: 'none'）。reduced-motion / 隐藏元素自动跳过。
 */
export function useSpringPop(ref: RefObject<HTMLElement | null>, active: boolean): void {
  const prevActiveRef = useRef(active);
  const animRef = useRef<Animation | null>(null);

  useLayoutEffect(() => {
    const prev = prevActiveRef.current;
    prevActiveRef.current = active;
    if (!active || prev) return;
    const node = ref.current;
    if (!node || typeof node.animate !== 'function') return;
    const doc = node.ownerDocument;
    if (doc.hidden || prefersReducedMotion() || node.getClientRects().length === 0) return;
    const duration = readMotionDurationMs(node, '--motion-slow', 240);
    if (duration <= 0) return;

    animRef.current?.cancel();
    const anim = node.animate(buildSpringPopFrames(1.22, 0.86), {
      duration,
      easing: 'linear',
      fill: 'none',
    });
    animRef.current = anim;
    const clear = () => {
      if (animRef.current === anim) animRef.current = null;
    };
    anim.onfinish = clear;
    anim.oncancel = clear;
  }, [active, ref]);

  useLayoutEffect(() => () => {
    animRef.current?.cancel();
    animRef.current = null;
  }, []);
}

export default useSpringPop;

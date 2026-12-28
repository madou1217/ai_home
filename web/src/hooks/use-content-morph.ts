import { useLayoutEffect, useRef, type RefObject } from 'react';
import { prefersReducedMotion, readMotionDurationMs } from '@/utils/spring-motion';

/**
 * 内容形变过渡（吸收灵动岛内容切换的 blur + 微缩放语义，纯 WAAPI 自研）：
 * 当 key 变化时，当前容器内的内容以 blur(5px) opacity(0.4) scale(0.992) 柔和落位到清晰 1:1。
 *
 * 约束：
 * - fill: 'none' 且不改变静态样式，结束后 getAnimations() 为 0、元素无残留 transform；
 * - 首次挂载不播；页面隐藏、reduced-motion、外层正在跑 ViewTransition 时不播；
 * - 时长读取 --motion-base token。
 */
export function useContentMorph(ref: RefObject<HTMLElement | null>, key: string | number | boolean): void {
  const prevKeyRef = useRef(key);
  const animRef = useRef<Animation | null>(null);

  useLayoutEffect(() => {
    const prev = prevKeyRef.current;
    prevKeyRef.current = key;
    if (prev === key) return;
    const node = ref.current;
    if (!node || typeof node.animate !== 'function') return;
    const doc = node.ownerDocument;
    if (
      doc.hidden
      || (typeof doc.visibilityState === 'string' && doc.visibilityState !== 'visible')
      || doc.documentElement.hasAttribute('data-vt-kind')
      || prefersReducedMotion()
      || node.getClientRects().length === 0
    ) {
      return;
    }
    const duration = readMotionDurationMs(node, '--motion-base', 180);
    if (duration <= 0) return;

    animRef.current?.cancel();
    const anim = node.animate(
      [
        { opacity: 0.4, transform: 'scale(0.992)', filter: 'blur(5px)', offset: 0 },
        { opacity: 0.86, transform: 'scale(0.998)', filter: 'blur(1.5px)', offset: 0.52 },
        { opacity: 1, transform: 'none', filter: 'blur(0px)', offset: 1 },
      ],
      { duration, easing: 'cubic-bezier(0.22, 1, 0.36, 1)', fill: 'none' }
    );
    animRef.current = anim;
    const clear = () => {
      if (animRef.current === anim) animRef.current = null;
    };
    anim.onfinish = clear;
    anim.oncancel = clear;
  }, [key, ref]);

  useLayoutEffect(() => () => {
    animRef.current?.cancel();
    animRef.current = null;
  }, []);
}

export default useContentMorph;

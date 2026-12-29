import { useLayoutEffect, useRef, type RefObject } from 'react';
import { prefersReducedMotion, readMotionDurationMs } from '@/utils/spring-motion';

/**
 * 新消息一次性弹簧入场动画（纯视觉，零接口请求）：
 *  - 只对挂载时时间戳在「刚刚 20 秒内」的新消息播放，打开历史会话时不给旧消息播入场；
 *  - 模块级 seen 集合记住已播过的消息 key，虚拟滚动卸载重挂、切会话返回、流式分块更新都不重播；
 *  - useLayoutEffect 在首帧绘制前启动 WAAPI，fill:'none'，结束后不留 transform，无闪跳；
 *  - reduced-motion / 隐藏文档 / 不支持 WAAPI 时跳过；主线程仅 1 次 element.animate 调用（<1ms）。
 */
const MAX_SEEN = 1500;
const FRESH_WINDOW_MS = 20000;
const seenKeys = new Set<string>();
const seenOrder: string[] = [];

function markSeen(key: string): void {
  seenKeys.add(key);
  seenOrder.push(key);
  while (seenOrder.length > MAX_SEEN) {
    const oldest = seenOrder.shift();
    if (oldest !== undefined) seenKeys.delete(oldest);
  }
}

function resolveMs(timestamp: number | string | undefined): number {
  if (typeof timestamp === 'number') {
    if (!Number.isFinite(timestamp) || timestamp <= 0) return 0;
    return timestamp < 1e11 ? timestamp * 1000 : timestamp;
  }
  if (typeof timestamp === 'string' && timestamp.trim() !== '') {
    const n = Number(timestamp.trim());
    if (Number.isFinite(n) && n > 0) return n < 1e11 ? n * 1000 : n;
  }
  return 0;
}

export function useNewMessageEntrance(
  ref: RefObject<HTMLDivElement | null>,
  key: string,
  timestamp: number | string | undefined,
  enabled: boolean
): void {
  const paramsRef = useRef({ timestamp, enabled });
  paramsRef.current = { timestamp, enabled };

  useLayoutEffect(() => {
    const { timestamp: ts, enabled: on } = paramsRef.current;
    if (!on || !key || seenKeys.has(key)) return undefined;
    const tsMs = resolveMs(ts);
    if (tsMs <= 0) return undefined;
    const delta = Date.now() - tsMs;
    // 仅「刚刚产生」的新消息播入场；时间戳不可信或属于历史批次则直接跳过且不记 seen（后续真新消息仍可播）。
    if (delta > FRESH_WINDOW_MS || delta < -60000) return undefined;
    markSeen(key);

    const node = ref.current;
    if (!node || typeof node.animate !== 'function' || prefersReducedMotion()) return undefined;
    if (node.ownerDocument.hidden || node.getClientRects().length === 0) return undefined;
    const duration = readMotionDurationMs(node, '--motion-slow', 240);
    if (duration <= 0) return undefined;

    const docView = node.ownerDocument.defaultView;
    const tokenEase = docView ? docView.getComputedStyle(document.documentElement).getPropertyValue('--ease-spring-soft').trim() : '';
    const easing = tokenEase || 'cubic-bezier(0.34, 1.28, 0.64, 1)';

    const anim = node.animate(
      [
        { opacity: 0, transform: 'translate3d(0, 7px, 0) scale(0.988)' },
        { opacity: 1, transform: 'translate3d(0, 0, 0) scale(1)' }
      ],
      { duration, easing, fill: 'none' }
    );
    return () => {
      anim.cancel();
    };
  }, [key, ref]);
}

export default useNewMessageEntrance;

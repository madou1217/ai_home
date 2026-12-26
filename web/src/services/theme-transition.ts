// 主题切换的进场包装：复用统一的 View Transitions 事务经纪人做整页交叉淡入。
//
// 为什么不用逐元素 transition：主题翻转改的是 :root 上的 CSS 变量，几乎每个节点都会变色；
// 给 `*` 加 background/color transition 会让一次翻转重排/重绘上万次（账号表、聊天长会话）。
// View Transitions 由浏览器对「旧帧 / 新帧」各做一次快照，过渡在合成器上完成，与 DOM 规模无关。
// 与路由/面板 ViewTransition 共享同一套事务协调器：并发触发时前序状态先同步落盘，不丢路由或状态更新，
// 页面隐藏或减少动效下直接同步切换且不产生未捕获 Promise 拒绝。

import type { ThemeMode } from '@/services/theme-mode';
import { applyThemeMode } from '@/services/theme-persistence';
import { runThemeViewTransition } from '@/services/view-transition';

export interface ThemeTransitionOrigin {
  x: number;
  y: number;
}

export function applyThemeModeAnimated(mode: ThemeMode, origin?: ThemeTransitionOrigin): void {
  const root = typeof document === 'undefined' ? null : document.documentElement;
  const useRadial = Boolean(
    root
    && origin
    && Number.isFinite(origin.x)
    && Number.isFinite(origin.y)
    && (origin.x > 0 || origin.y > 0)
  );
  if (root && useRadial && origin) {
    const vw = window.innerWidth || 1440;
    const vh = window.innerHeight || 900;
    const radius = Math.ceil(Math.hypot(Math.max(origin.x, vw - origin.x), Math.max(origin.y, vh - origin.y)));
    root.style.setProperty('--vt-theme-x', `${Math.round(origin.x)}px`);
    root.style.setProperty('--vt-theme-y', `${Math.round(origin.y)}px`);
    root.style.setProperty('--vt-theme-r', `${radius}px`);
    root.setAttribute('data-vt-radial', 'true');
  }
  runThemeViewTransition(
    () => {
      applyThemeMode(mode);
    },
    () => {
      if (!root || !useRadial) return;
      root.removeAttribute('data-vt-radial');
      root.style.removeProperty('--vt-theme-x');
      root.style.removeProperty('--vt-theme-y');
      root.style.removeProperty('--vt-theme-r');
    },
  );
}

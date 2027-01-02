import { useEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { useLocation } from '@umijs/max';
import HudPageTransitionVeil, { normalizeTransitionPath } from './HudRouteTransition';
import styles from './HudRouteTransition.module.css';

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return false;
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

/**
 * 桌面端工作区主路由承载层（单树）：
 * 1. 保留唯一 `.aih-route-stage` 锚点供 view-transition.ts 动态挂载，停靠态零额外 stacking context；
 * 2. 一级路由切换时通过 Portal 在顶层视口呈现轻盈稳定的 AI_HOME 流光页面过渡幕布（320ms + 260ms 柔和淡出），
 *    避免被 ViewTransition 快照裁切，纯 query/hash 变化（如工具箱内切换子面板）绝不误触发全页遮罩。
 */
export default function HudRouteStage({ children }: { children: ReactNode }) {
  const location = useLocation();
  const normalizedPath = normalizeTransitionPath(location.pathname);
  const prevPathRef = useRef(normalizedPath);
  const [phase, setPhase] = useState<'idle' | 'active' | 'exiting'>('idle');
  const [targetPath, setTargetPath] = useState(normalizedPath);
  const holdTimerRef = useRef<number | null>(null);
  const exitTimerRef = useRef<number | null>(null);

  useEffect(() => {
    if (prevPathRef.current === normalizedPath) return;
    prevPathRef.current = normalizedPath;
    if (prefersReducedMotion()) {
      setPhase('idle');
      return;
    }

    if (holdTimerRef.current !== null) window.clearTimeout(holdTimerRef.current);
    if (exitTimerRef.current !== null) window.clearTimeout(exitTimerRef.current);

    setTargetPath(normalizedPath);
    setPhase('active');

    holdTimerRef.current = window.setTimeout(() => {
      holdTimerRef.current = null;
      setPhase('exiting');
      exitTimerRef.current = window.setTimeout(() => {
        exitTimerRef.current = null;
        setPhase('idle');
      }, 260);
    }, 320);
  }, [normalizedPath]);

  useEffect(() => () => {
    if (holdTimerRef.current !== null) window.clearTimeout(holdTimerRef.current);
    if (exitTimerRef.current !== null) window.clearTimeout(exitTimerRef.current);
  }, []);

  const veilNode = phase !== 'idle' ? (
    <HudPageTransitionVeil
      mode="overlay"
      pathname={targetPath}
      exiting={phase === 'exiting'}
    />
  ) : null;

  return (
    <div className="aih-route-stage">
      <div
        className={[
          styles.content,
          phase === 'active' ? styles.contentEntering : '',
        ].filter(Boolean).join(' ')}
      >
        {children}
      </div>
      {veilNode && typeof document !== 'undefined' ? createPortal(veilNode, document.body) : veilNode}
    </div>
  );
}

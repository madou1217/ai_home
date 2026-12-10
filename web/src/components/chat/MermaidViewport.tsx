import { forwardRef, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useRef, useState } from 'react';
import styles from './message-bubble.module.css';

interface View {
  scale: number;
  x: number;
  y: number;
}

export interface MermaidViewportHandle {
  zoomIn: () => void;
  zoomOut: () => void;
  reset: () => void;
}

interface Props {
  svg: string;
  modal?: boolean;
}

const MAX_ZOOM = 4;

// 固定高度视口：图先等比缩小到完整可见，再允许放大和拖拽；不使用滚动条。
const MermaidViewport = forwardRef<MermaidViewportHandle, Props>(function MermaidViewport({ svg, modal = false }, ref) {
  const host = useRef<HTMLDivElement>(null);
  const [fit, setFit] = useState(1);
  const [view, setView] = useState<View>({ scale: 1, x: 0, y: 0 });
  const natural = useRef({ width: 0, height: 0 });
  const drag = useRef<{ x: number; y: number; viewX: number; viewY: number } | null>(null);

  const center = useCallback((scale: number): View => {
    const rect = host.current?.getBoundingClientRect();
    if (!rect) return { scale, x: 0, y: 0 };
    return {
      scale,
      x: (rect.width - natural.current.width * scale) / 2,
      y: (rect.height - natural.current.height * scale) / 2
    };
  }, []);

  const measure = useCallback(() => {
    const container = host.current;
    const element = container?.querySelector('svg') as SVGSVGElement | null;
    if (!container || !element) return;
    const box = element.viewBox.baseVal;
    const width = box.width || element.clientWidth || 1;
    const height = box.height || element.clientHeight || 1;
    natural.current = { width, height };
    const rect = container.getBoundingClientRect();
    const scale = Math.min(1, (rect.width - 28) / width, (rect.height - 28) / height);
    setFit(scale);
    setView(center(scale));
  }, [center]);

  useLayoutEffect(() => { measure(); }, [svg, measure]);
  // 直接改 SVG 的像素尺寸而不是 CSS scale：让浏览器按目标大小重新栅格化，缩放后仍然清晰。
  useLayoutEffect(() => {
    const element = host.current?.querySelector('svg') as SVGSVGElement | null;
    if (!element || !natural.current.width) return;
    element.style.width = `${natural.current.width * view.scale}px`;
    element.style.height = `${natural.current.height * view.scale}px`;
  }, [view.scale, svg]);
  useEffect(() => {
    const container = host.current;
    if (!container) return;
    const observer = new ResizeObserver(() => measure());
    observer.observe(container);
    return () => observer.disconnect();
  }, [measure]);

  // 滚轮以指针为中心缩放；阻止页面在图上滚动，图外仍可正常滚动文档。
  useEffect(() => {
    const container = host.current;
    if (!container) return;
    const wheel = (event: WheelEvent) => {
      event.preventDefault();
      const rect = container.getBoundingClientRect();
      const px = event.clientX - rect.left;
      const py = event.clientY - rect.top;
      const factor = event.deltaY < 0 ? 1.1 : 1 / 1.1;
      setView(current => {
        const next = Math.min(Math.max(current.scale * factor, fit), fit * MAX_ZOOM);
        if (Math.abs(next - current.scale) < 0.0005) return current;
        const ratio = next / current.scale;
        const contentWidth = natural.current.width * next;
        const contentHeight = natural.current.height * next;
        const x = px - (px - current.x) * ratio;
        const y = py - (py - current.y) * ratio;
        return {
          scale: next,
          x: Math.min(Math.max(x, 40 - contentWidth), rect.width - 40),
          y: Math.min(Math.max(y, 40 - contentHeight), rect.height - 40)
        };
      });
    };
    container.addEventListener('wheel', wheel, { passive: false });
    return () => container.removeEventListener('wheel', wheel);
  }, [fit]);

  const applyZoom = useCallback((factor: number) => {
    const rect = host.current?.getBoundingClientRect();
    if (!rect) return;
    setView(current => {
      const next = Math.min(Math.max(current.scale * factor, fit), fit * MAX_ZOOM);
      if (Math.abs(next - current.scale) < 0.001) return current;
      const ratio = next / current.scale;
      return {
        scale: next,
        x: rect.width / 2 - (rect.width / 2 - current.x) * ratio,
        y: rect.height / 2 - (rect.height / 2 - current.y) * ratio
      };
    });
  }, [fit]);

  useImperativeHandle(ref, () => ({
    zoomIn: () => applyZoom(1.25),
    zoomOut: () => applyZoom(1 / 1.25),
    reset: () => setView(center(fit))
  }), [applyZoom, center, fit]);

  const clamp = (value: number, content: number, size: number) => Math.min(Math.max(value, 40 - content), size - 40);

  const down = (event: React.PointerEvent<HTMLDivElement>) => {
    if (event.button !== 0) return;
    drag.current = { x: event.clientX, y: event.clientY, viewX: view.x, viewY: view.y };
    event.currentTarget.setPointerCapture(event.pointerId);
  };
  const move = (event: React.PointerEvent<HTMLDivElement>) => {
    const current = drag.current;
    const rect = host.current?.getBoundingClientRect();
    if (!current || !rect) return;
    setView(value => ({
      ...value,
      x: clamp(current.viewX + event.clientX - current.x, natural.current.width * value.scale, rect.width),
      y: clamp(current.viewY + event.clientY - current.y, natural.current.height * value.scale, rect.height)
    }));
  };
  const up = () => { drag.current = null; };

  return <div ref={host} className={modal ? `${styles.mermaidViewport} ${styles.mermaidViewportModal}` : styles.mermaidViewport}
    data-zoomed={view.scale > fit + 0.001 ? 'true' : undefined}
    onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
    <div className={styles.mermaidPan} style={{ transform: `translate(${view.x}px, ${view.y}px)` }}
      dangerouslySetInnerHTML={{ __html: svg }} />
  </div>;
});

export default MermaidViewport;

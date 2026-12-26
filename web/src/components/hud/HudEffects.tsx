import { useEffect, useRef } from 'react';
import { hudSfx } from '@/services/hud-sfx';
import { useHudPreferences } from './use-hud-preferences';
import { forEachHudAddedElement } from './hud-mutations';

// 会触发「按键」音效的可交互元素；链接按钮、菜单、Tabs、分段、开关、选择器都在内。
const INTERACTIVE_SELECTOR = [
  'button:not(:disabled)',
  '[role="button"]',
  'a[href]',
  '.ant-menu-item',
  '.ant-menu-submenu-title',
  '.ant-tabs-tab',
  '.ant-segmented-item',
  '.ant-switch',
  '.ant-checkbox-wrapper',
  '.ant-radio-wrapper',
  '.ant-select-selector',
  '.ant-select-item-option',
  '.ant-dropdown-menu-item',
].join(',');

const SPOTLIGHT_SELECTOR = '.hud-panel, .hud-kpi-strip, .surface-card, .unified-section-card, .ant-card:not(.ant-pro-card), .hos-page-banner';

function clearSpotlight(el: HTMLElement | null) {
  if (!el) return;
  delete el.dataset.hudSpot;
  el.style.removeProperty('--hud-mx');
  el.style.removeProperty('--hud-my');
}

function playForAddedNode(node: Element) {
  if (node.matches('.ant-message-notice') || node.querySelector('.ant-message-notice-content')) {
    if (node.querySelector('.ant-message-error, .ant-message-warning')) hudSfx.warn();
    else if (node.querySelector('.ant-message-success')) hudSfx.success();
    return;
  }
  if (node.matches('.ant-notification-notice') || node.querySelector('.ant-notification-notice')) {
    if (node.querySelector('.ant-notification-notice-icon-error, .ant-notification-notice-icon-warning')) hudSfx.warn();
    else hudSfx.success();
  }
}

/**
 * 全局 HUD 效果：空间景深氛围层 + 面板玻璃光标聚光 + CRT 扫描线覆盖层 + Web Audio 微反馈。
 * 音效与光标高光均通过事件委托接入，不改任何业务组件：
 *   - pointerdown 命中可交互元素 → 按键音
 *   - pointermove（仅桌面精确指针且非减弱动效）→ .hud-panel 光标玻璃高光
 *   - antd message / notification 出现 → 成功音或警告音
 *   - 弹窗 / 抽屉打开 → 开启音
 */
export default function HudEffects() {
  const [prefs] = useHudPreferences();
  const activeSpotRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (typeof document === 'undefined') return undefined;

    const onPointerDown = (event: PointerEvent) => {
      const target = event.target instanceof Element ? event.target : null;
      if (target?.closest('[data-hud-cube]')) return;
      if (target?.closest(INTERACTIVE_SELECTOR)) hudSfx.click();
    };
    document.addEventListener('pointerdown', onPointerDown, { capture: true, passive: true });

    const observer = typeof MutationObserver === 'undefined'
      ? null
      : new MutationObserver((records) => {
        forEachHudAddedElement(records, (node) => {
          if (node.matches('.ant-modal-root, .ant-drawer') || node.querySelector('.ant-modal-content, .ant-drawer-content')) {
            hudSfx.open();
            return;
          }
          playForAddedNode(node);
        });
      });
    observer?.observe(document.body, { childList: true, subtree: true });

    const supportsFineHover = typeof window !== 'undefined'
      && typeof window.matchMedia === 'function'
      && window.matchMedia('(hover: hover) and (pointer: fine)').matches
      && !window.matchMedia('(prefers-reduced-motion: reduce)').matches;

    let rafId = 0;
    let lastX = 0;
    let lastY = 0;
    let lastTarget: EventTarget | null = null;

    const flushSpotlight = () => {
      rafId = 0;
      const target = lastTarget instanceof Element ? lastTarget : null;
      const panel = target ? target.closest<HTMLElement>(SPOTLIGHT_SELECTOR) : null;
      if (activeSpotRef.current && activeSpotRef.current !== panel) {
        clearSpotlight(activeSpotRef.current);
        activeSpotRef.current = null;
      }
      if (!panel) return;
      const rect = panel.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) return;
      const x = Math.round(lastX - rect.left);
      const y = Math.round(lastY - rect.top);
      panel.style.setProperty('--hud-mx', `${x}px`);
      panel.style.setProperty('--hud-my', `${y}px`);
      if (panel.dataset.hudSpot !== 'on') panel.dataset.hudSpot = 'on';
      activeSpotRef.current = panel;
    };

    const onPointerMove = (event: PointerEvent) => {
      if (document.documentElement.classList.contains('aih-terminal-resizing')) return;
      lastX = event.clientX;
      lastY = event.clientY;
      lastTarget = event.target;
      if (!rafId) rafId = window.requestAnimationFrame(flushSpotlight);
    };

    const onLeave = () => {
      if (rafId) {
        window.cancelAnimationFrame(rafId);
        rafId = 0;
      }
      clearSpotlight(activeSpotRef.current);
      activeSpotRef.current = null;
      lastTarget = null;
    };

    let beaconEl: HTMLSpanElement | null = null;
    let beaconRafId = 0;
    let siderObserver: MutationObserver | null = null;

    const positionBeacon = () => {
      beaconRafId = 0;
      const sider = document.querySelector<HTMLElement>('.ant-pro-sider');
      const host = sider?.querySelector<HTMLElement>('.ant-layout-sider-children');
      if (!sider || !host) return;
      if (getComputedStyle(host).position === 'static') {
        host.style.position = 'relative';
      }
      if (!beaconEl || !host.contains(beaconEl)) {
        beaconEl?.remove();
        beaconEl = document.createElement('span');
        beaconEl.className = 'hud-sider-glide';
        beaconEl.setAttribute('aria-hidden', 'true');
        host.appendChild(beaconEl);
      }
      const selected = sider.querySelector<HTMLElement>('.ant-menu-item-selected');
      if (!selected || selected.getClientRects().length === 0) {
        beaconEl.style.opacity = '0';
        return;
      }
      const hostRect = host.getBoundingClientRect();
      const itemRect = selected.getBoundingClientRect();
      const top = Math.round(itemRect.top - hostRect.top + host.scrollTop + 4);
      const height = Math.max(14, Math.round(itemRect.height - 8));
      beaconEl.style.height = `${height}px`;
      beaconEl.style.transform = `translate3d(0, ${top}px, 0)`;
      beaconEl.style.opacity = '1';
    };

    const scheduleBeacon = () => {
      if (!beaconRafId) beaconRafId = window.requestAnimationFrame(positionBeacon);
    };

    const attachSiderBeacon = () => {
      const sider = document.querySelector<HTMLElement>('.ant-pro-sider');
      if (!sider || siderObserver) return;
      siderObserver = new MutationObserver(scheduleBeacon);
      siderObserver.observe(sider, {
        subtree: true,
        childList: true,
        attributes: true,
        attributeFilter: ['class', 'style'],
      });
      scheduleBeacon();
    };

    if (supportsFineHover) {
      document.addEventListener('pointermove', onPointerMove, { passive: true });
      document.addEventListener('pointerleave', onLeave, { passive: true });
      window.addEventListener('blur', onLeave, { passive: true });
      window.addEventListener('resize', scheduleBeacon, { passive: true });
      window.addEventListener('popstate', scheduleBeacon, { passive: true });
      attachSiderBeacon();
      // Catch delayed sider mount after initial auth gate bootstrap
      const mountRetry = window.setTimeout(attachSiderBeacon, 400);
      const origDisconnect = observer?.disconnect.bind(observer);
      if (observer && origDisconnect) {
        observer.disconnect = () => {
          window.clearTimeout(mountRetry);
          origDisconnect();
        };
      }
    }

    return () => {
      document.removeEventListener('pointerdown', onPointerDown, { capture: true });
      observer?.disconnect();
      if (supportsFineHover) {
        document.removeEventListener('pointermove', onPointerMove);
        document.removeEventListener('pointerleave', onLeave);
        window.removeEventListener('blur', onLeave);
        window.removeEventListener('resize', scheduleBeacon);
        window.removeEventListener('popstate', scheduleBeacon);
      }
      siderObserver?.disconnect();
      if (beaconRafId) window.cancelAnimationFrame(beaconRafId);
      beaconEl?.remove();
      if (rafId) window.cancelAnimationFrame(rafId);
      clearSpotlight(activeSpotRef.current);
      activeSpotRef.current = null;
    };
  }, []);

  return (
    <>
      <div className="hud-spatial-stage" aria-hidden="true">
        <span className="hud-spatial-orb hud-spatial-orb--cyan" />
        <span className="hud-spatial-orb hud-spatial-orb--violet" />
        <span className="hud-spatial-horizon" />
      </div>
      <div className="hud-crt-overlay" data-enabled={prefs.crt ? 'true' : 'false'} aria-hidden="true">
        <span className="hud-crt-sweep" />
      </div>
    </>
  );
}

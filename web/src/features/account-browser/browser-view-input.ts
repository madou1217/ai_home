import { useCallback, useEffect, useRef, type KeyboardEvent, type MouseEvent, type PointerEvent as ReactPointerEvent, type RefObject } from 'react';

export type SendBrowserCommand = (command: Record<string, unknown>) => boolean;

type InputOptions = { pointer: boolean; scroll: boolean; text: boolean; v2: boolean };
type TouchGesture = { id: number; startX: number; startY: number; lastX: number; lastY: number; scrolling: boolean };
type V2Touch = { x: number; y: number; canvas: HTMLCanvasElement };
type V2Mouse = { pointerId: number; button: number; clickCount: number; x: number; y: number; canvas: HTMLCanvasElement };
type V2TouchAction = 'start' | 'move' | 'end' | 'cancel';

const touchThreshold = 8;
const scrollInterval = 40; // At most 25 commands/sec, including the final queued movement.
const knownKeys = new Set(['Enter', 'Tab', 'Backspace', 'Delete', 'Escape', 'ArrowLeft', 'ArrowRight', 'ArrowDown', 'ArrowUp', 'Home', 'End', 'PageUp', 'PageDown']);
const clampDelta = (value: number) => Math.max(-2000, Math.min(2000, value));
const clampUnit = (value: number) => Math.max(0, Math.min(1, value));
const buttonMasks = [1, 4, 2, 8, 16]; // DOM PointerEvent.button -> DOM/CDP buttons bit.

function buttonMask(button: number) {
  return buttonMasks[button] || 0;
}

function modifiersOf(event: { altKey: boolean; ctrlKey: boolean; metaKey: boolean; shiftKey: boolean }) {
  return (event.altKey ? 1 : 0) | (event.ctrlKey ? 2 : 0) | (event.metaKey ? 4 : 0) | (event.shiftKey ? 8 : 0);
}

function pointFor(canvas: HTMLCanvasElement, clientX: number, clientY: number, clamp: boolean) {
  const box = canvas.getBoundingClientRect();
  if (!box.width || !box.height) return null;
  const rawX = (clientX - box.left) / box.width;
  const rawY = (clientY - box.top) / box.height;
  if (!clamp && (rawX < 0 || rawX > 1 || rawY < 0 || rawY > 1)) return null;
  return { x: clampUnit(rawX), y: clampUnit(rawY) };
}

function releasePointer(canvas: HTMLCanvasElement, id: number) {
  try {
    if (canvas.hasPointerCapture(id)) canvas.releasePointerCapture(id);
  } catch (_) { /* The browser may have already cancelled the pointer. */ }
}

export function useBrowserViewInput(canvasRef: RefObject<HTMLCanvasElement>, send: SendBrowserCommand, options: InputOptions) {
  const optionsRef = useRef(options);
  optionsRef.current = options;
  const touchesRef = useRef(new Map<number, HTMLCanvasElement>());
  const gestureRef = useRef<TouchGesture | null>(null);
  const rejectedRef = useRef(false);
  const pendingScrollRef = useRef({ x: 0, y: 0 });
  const scrollTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const lastScrollRef = useRef(0);
  const v2TouchesRef = useRef(new Map<number, V2Touch>());
  const v2MouseRef = useRef<V2Mouse | null>(null);
  const lastClickRef = useRef<{ button: number; x: number; y: number; at: number; count: number } | null>(null);

  const clearScroll = useCallback(() => {
    if (scrollTimerRef.current !== null) clearTimeout(scrollTimerRef.current);
    scrollTimerRef.current = null;
    pendingScrollRef.current = { x: 0, y: 0 };
  }, []);

  const reset = useCallback(() => {
    clearScroll();
    gestureRef.current = null;
    rejectedRef.current = false;
    lastScrollRef.current = 0;
    lastClickRef.current = null;
    const touches = Array.from(touchesRef.current);
    touchesRef.current.clear();
    for (const [id, canvas] of touches) releasePointer(canvas, id);
    const v2Touches = Array.from(v2TouchesRef.current);
    v2TouchesRef.current.clear();
    for (const [id, touch] of v2Touches) releasePointer(touch.canvas, id);
    const mouse = v2MouseRef.current;
    v2MouseRef.current = null;
    if (mouse) releasePointer(mouse.canvas, mouse.pointerId);
  }, [clearScroll]);

  const queueScroll = useCallback((x: number, y: number) => {
    if (!optionsRef.current.scroll || !Number.isFinite(x) || !Number.isFinite(y)) return;
    const pending = pendingScrollRef.current;
    pending.x = clampDelta(pending.x + x);
    pending.y = clampDelta(pending.y + y);
    if (scrollTimerRef.current !== null) return;
    const flush = () => {
      scrollTimerRef.current = null;
      const delta = pendingScrollRef.current;
      pendingScrollRef.current = { x: 0, y: 0 };
      lastScrollRef.current = performance.now();
      if (optionsRef.current.scroll && (delta.x || delta.y)) send({ type: 'scroll', deltaX: delta.x, deltaY: delta.y });
    };
    const wait = Math.max(0, scrollInterval - (performance.now() - lastScrollRef.current));
    scrollTimerRef.current = setTimeout(flush, wait);
  }, [send]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const wheel = (event: WheelEvent) => {
      const box = canvas.getBoundingClientRect();
      if (!box.width || !box.height) return;
      event.preventDefault();
      const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? box.height : 1;
      if (optionsRef.current.v2) {
        if (!optionsRef.current.scroll) return;
        const point = pointFor(canvas, event.clientX, event.clientY, true);
        if (!point) return;
        send({
          type: 'mouse',
          action: 'wheel',
          x: point.x,
          y: point.y,
          deltaX: clampDelta((event.deltaX * unit) * canvas.width / box.width),
          deltaY: clampDelta((event.deltaY * unit) * canvas.height / box.height),
          buttons: event.buttons || 0,
          modifiers: modifiersOf(event),
        });
        return;
      }
      queueScroll(event.deltaX * unit * canvas.width / box.width, event.deltaY * unit * canvas.height / box.height);
    };
    // React's delegated wheel listener can be passive; keep scrolling on this surface.
    canvas.addEventListener('wheel', wheel, { passive: false });
    return () => { canvas.removeEventListener('wheel', wheel); reset(); };
  }, [canvasRef, queueScroll, reset, send]);

  // ---- Input protocol v2: real mouse and touch events ---------------------

  const sendV2Touch = (action: V2TouchAction, modifiers: number) => {
    const touches = Array.from(v2TouchesRef.current, ([id, touch]) => ({ id, x: touch.x, y: touch.y }));
    send({ type: 'touch', action, touches, modifiers });
  };

  const finishV2Touches = (action: 'end' | 'cancel', modifiers: number) => {
    const active = Array.from(v2TouchesRef.current);
    v2TouchesRef.current.clear();
    for (const [id, touch] of active) releasePointer(touch.canvas, id);
    if (active.length) send({ type: 'touch', action, touches: [], modifiers });
  };

  const endV2Mouse = (event: ReactPointerEvent<HTMLCanvasElement>, cancelled = false) => {
    const mouse = v2MouseRef.current;
    if (!mouse || mouse.pointerId !== event.pointerId) return;
    v2MouseRef.current = null;
    releasePointer(mouse.canvas, event.pointerId);
    const point = pointFor(mouse.canvas, event.clientX, event.clientY, true) || { x: mouse.x, y: mouse.y };
    mouse.x = point.x;
    mouse.y = point.y;
    send({
      type: 'mouse',
      action: 'up',
      x: point.x,
      y: point.y,
      button: mouse.button,
      buttons: cancelled ? 0 : event.buttons || 0,
      clickCount: mouse.clickCount,
      modifiers: modifiersOf(event),
    });
  };

  const handleV2PointerDown = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (!optionsRef.current.pointer) return;
    const canvas = event.currentTarget;
    if (event.pointerType === 'touch') {
      const point = pointFor(canvas, event.clientX, event.clientY, true);
      if (!point) return;
      event.preventDefault();
      try { canvas.setPointerCapture(event.pointerId); } catch (_) { /* Capture is best effort. */ }
      v2TouchesRef.current.set(event.pointerId, { ...point, canvas });
      sendV2Touch('start', modifiersOf(event));
      return;
    }
    if (event.pointerType !== 'mouse' && event.pointerType !== 'pen') return;
    if (event.button < 0 || event.button > 4) return;
    const point = pointFor(canvas, event.clientX, event.clientY, true);
    if (!point) return;
    event.preventDefault();
    const now = performance.now();
    const last = lastClickRef.current;
    const repeated = Boolean(last && last.button === event.button && now - last.at <= 500
      && Math.hypot(event.clientX - last.x, event.clientY - last.y) <= 6);
    const clickCount = repeated ? Math.min(3, (last?.count || 0) + 1) : 1;
    lastClickRef.current = { button: event.button, x: event.clientX, y: event.clientY, at: now, count: clickCount };
    try { canvas.setPointerCapture(event.pointerId); } catch (_) { /* Capture is best effort. */ }
    canvas.focus({ preventScroll: true });
    const buttons = event.buttons || buttonMask(event.button);
    v2MouseRef.current = { pointerId: event.pointerId, button: event.button, clickCount, x: point.x, y: point.y, canvas };
    send({
      type: 'mouse',
      action: 'down',
      x: point.x,
      y: point.y,
      button: event.button,
      buttons,
      clickCount,
      modifiers: modifiersOf(event),
    });
  };

  const handleV2PointerMove = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (event.pointerType === 'touch') {
      const touch = v2TouchesRef.current.get(event.pointerId);
      if (!touch) return;
      const point = pointFor(touch.canvas, event.clientX, event.clientY, true);
      if (!point) return;
      event.preventDefault();
      touch.x = point.x;
      touch.y = point.y;
      sendV2Touch('move', modifiersOf(event));
      return;
    }
    if (!optionsRef.current.pointer) return;
    const mouse = v2MouseRef.current;
    const dragging = Boolean(mouse && mouse.pointerId === event.pointerId);
    const point = pointFor(event.currentTarget, event.clientX, event.clientY, dragging);
    if (!point) return;
    if (dragging && mouse) {
      mouse.x = point.x;
      mouse.y = point.y;
      event.preventDefault();
      send({
        type: 'mouse',
        action: 'move',
        x: point.x,
        y: point.y,
        buttons: event.buttons || buttonMask(mouse.button),
        modifiers: modifiersOf(event),
      });
      return;
    }
    send({
      type: 'mouse',
      action: 'move',
      x: point.x,
      y: point.y,
      buttons: event.buttons || 0,
      modifiers: modifiersOf(event),
    });
  };

  const handleV2PointerUp = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (event.pointerType === 'touch') {
      if (!v2TouchesRef.current.has(event.pointerId)) return;
      event.preventDefault();
      finishV2Touches('end', modifiersOf(event));
      return;
    }
    if (!v2MouseRef.current || v2MouseRef.current.pointerId !== event.pointerId) return;
    event.preventDefault();
    endV2Mouse(event);
  };

  const handleV2PointerCancel = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (event.pointerType === 'touch') {
      if (!v2TouchesRef.current.has(event.pointerId)) return;
      event.preventDefault();
      finishV2Touches('cancel', modifiersOf(event));
      return;
    }
    if (!v2MouseRef.current || v2MouseRef.current.pointerId !== event.pointerId) return;
    event.preventDefault();
    endV2Mouse(event, true);
  };

  // ---- Input protocol v1 fallback for servers without inputProtocol 2 -----

  const tap = (event: ReactPointerEvent<HTMLCanvasElement>, button = 0) => {
    if (!optionsRef.current.pointer) return;
    const box = event.currentTarget.getBoundingClientRect();
    if (!box.width || !box.height) return;
    const x = (event.clientX - box.left) / box.width;
    const y = (event.clientY - box.top) / box.height;
    if (x < 0 || x > 1 || y < 0 || y > 1) return;
    send({ type: 'pointer', x, y, button });
  };

  const moveTouch = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    const gesture = gestureRef.current;
    if (!gesture || gesture.id !== event.pointerId || rejectedRef.current) return;
    if (!gesture.scrolling && Math.hypot(event.clientX - gesture.startX, event.clientY - gesture.startY) < touchThreshold) return;
    gesture.scrolling = true;
    const box = event.currentTarget.getBoundingClientRect();
    if (box.width && box.height) {
      queueScroll((gesture.lastX - event.clientX) * event.currentTarget.width / box.width,
        (gesture.lastY - event.clientY) * event.currentTarget.height / box.height);
    }
    gesture.lastX = event.clientX;
    gesture.lastY = event.clientY;
  };

  const cancelTouch = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (optionsRef.current.v2) {
      handleV2PointerCancel(event);
      return;
    }
    if (!touchesRef.current.has(event.pointerId)) return;
    touchesRef.current.delete(event.pointerId);
    gestureRef.current = null;
    rejectedRef.current = touchesRef.current.size > 0;
    clearScroll();
    releasePointer(event.currentTarget, event.pointerId);
  };

  const handleLegacyPointerDown = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (event.pointerType !== 'touch') {
      if (!touchesRef.current.size && (event.button === 0 || event.button === 2)) {
        tap(event, event.button);
        event.currentTarget.focus({ preventScroll: true });
      }
      return;
    }
    touchesRef.current.set(event.pointerId, event.currentTarget);
    try { event.currentTarget.setPointerCapture(event.pointerId); } catch (_) { /* Cancellation is handled below. */ }
    if (!event.isPrimary || touchesRef.current.size !== 1 || rejectedRef.current) {
      rejectedRef.current = true;
      gestureRef.current = null;
      clearScroll();
      return;
    }
    // Touch never focuses an input or clicks until it has ended without scrolling.
    gestureRef.current = { id: event.pointerId, startX: event.clientX, startY: event.clientY,
      lastX: event.clientX, lastY: event.clientY, scrolling: false };
  };

  const handleLegacyPointerMove = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (event.pointerType !== 'touch') return;
    event.preventDefault();
    moveTouch(event);
  };

  const handleLegacyPointerUp = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (event.pointerType !== 'touch' || !touchesRef.current.has(event.pointerId)) return;
    event.preventDefault();
    moveTouch(event); // A release beyond the threshold must never become a click.
    const gesture = gestureRef.current;
    if (!rejectedRef.current && gesture?.id === event.pointerId && !gesture.scrolling) tap(event);
    touchesRef.current.delete(event.pointerId);
    if (gesture?.id === event.pointerId) gestureRef.current = null;
    if (!touchesRef.current.size) rejectedRef.current = false;
    releasePointer(event.currentTarget, event.pointerId);
  };

  return {
    reset,
    canvasProps: {
      onPointerDown(event: ReactPointerEvent<HTMLCanvasElement>) {
        if (optionsRef.current.v2) handleV2PointerDown(event);
        else handleLegacyPointerDown(event);
      },
      onPointerMove(event: ReactPointerEvent<HTMLCanvasElement>) {
        if (optionsRef.current.v2) handleV2PointerMove(event);
        else handleLegacyPointerMove(event);
      },
      onPointerUp(event: ReactPointerEvent<HTMLCanvasElement>) {
        if (optionsRef.current.v2) handleV2PointerUp(event);
        else handleLegacyPointerUp(event);
      },
      onPointerCancel: cancelTouch,
      onLostPointerCapture(event: ReactPointerEvent<HTMLCanvasElement>) {
        if (optionsRef.current.v2) {
          if (v2TouchesRef.current.has(event.pointerId) || v2MouseRef.current?.pointerId === event.pointerId) {
            handleV2PointerCancel(event);
          }
          return;
        }
        cancelTouch(event);
      },
      onContextMenu(event: MouseEvent<HTMLCanvasElement>) { event.preventDefault(); },
      onKeyDown(event: KeyboardEvent<HTMLCanvasElement>) {
        if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || event.metaKey || event.ctrlKey || event.altKey) return;
        if (knownKeys.has(event.key)) {
          if (!optionsRef.current.text) return;
          event.preventDefault();
          send({ type: 'key', key: event.key });
        } else if (optionsRef.current.text && /^[\x20-\x7e]$/.test(event.key)) {
          event.preventDefault();
          send({ type: 'text', text: event.key });
        }
      },
    },
  };
}

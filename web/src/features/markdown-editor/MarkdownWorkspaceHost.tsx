import { createContext, lazy, Suspense, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import type { HistoryLike } from '@/services/route-view-transition';
import AppErrorBoundary from '@/components/ui/AppErrorBoundary';
import { resolveAppRoutePathname } from '@/services/app-navigation';
import { MARKDOWN_STUDIO_PATH } from './markdown-route';
import styles from './MarkdownWorkspaceHost.module.css';

const MarkdownEditorPanel = lazy(() => import('@/features/markdown-editor/MarkdownEditorPanel'));
type Attach = (slot: HTMLElement) => () => void;
const Workspace = createContext<Attach | null>(null);

type ParentWithMove = HTMLElement & { moveBefore?: (node: Node, child: Node | null) => void };
interface SelectionPoint { field: string; offset: number }
interface EditingFocus {
  field: HTMLElement;
  sourceStart?: string;
  anchor?: SelectionPoint;
  focus?: SelectionPoint;
}

function selectionPoint(node: Node | null, offset: number): SelectionPoint | undefined {
  const field = (node instanceof Element ? node : node?.parentElement)?.closest<HTMLElement>('[data-source-start]');
  if (!field || !node) return;
  const range = document.createRange();
  range.selectNodeContents(field);
  range.setEnd(node, offset);
  return { field: field.dataset.sourceStart!, offset: range.toString().length };
}

function findPoint(host: HTMLElement, point?: SelectionPoint): [Node, number] | undefined {
  if (!point) return;
  const field = host.querySelector<HTMLElement>(`[data-source-start="${point.field}"]`);
  if (!field) return;
  const nodes = document.createTreeWalker(field, NodeFilter.SHOW_TEXT);
  let offset = point.offset;
  let text = nodes.nextNode();
  while (text) {
    const length = text.textContent?.length || 0;
    if (offset <= length) return [text, offset];
    offset -= length;
    text = nodes.nextNode();
  }
  return [field, field.childNodes.length];
}

function moveHost(parent: ParentWithMove, host: HTMLElement) {
  if (parent.moveBefore && host.isConnected && parent.isConnected) parent.moveBefore(host, null);
  else parent.appendChild(host);
}

// The outer route tree is replaced at the mobile breakpoint. Move the live
// workspace through a connected parking slot so focus, composition and Monaco
// stay in the document while the new route shell loads.
export function MarkdownWorkspaceProvider({ children, history }: { children: ReactNode; history?: HistoryLike }) {
  const parking = useRef<HTMLDivElement>(null);
  const persistentHost = useRef<HTMLDivElement | null>(null);
  const [openedHost, setOpenedHost] = useState<HTMLDivElement | null>(null);
  const editing = useRef<EditingFocus | null>(null);
  const release = useCallback(() => {
    persistentHost.current = null;
    editing.current = null;
    setOpenedHost(null);
  }, []);
  useEffect(() => {
    if (!openedHost) return;
    return history?.listen(({ location }) => {
      if (resolveAppRoutePathname(location.pathname) !== MARKDOWN_STUDIO_PATH) release();
    });
  }, [history, openedHost, release]);
  const attach = useCallback<Attach>((slot) => {
    const host = persistentHost.current ?? document.createElement('div');
    persistentHost.current = host;
    moveHost(slot, host);
    setOpenedHost(host);
    const last = editing.current;
    editing.current = null;
    const frame = last ? requestAnimationFrame(() => {
      const field = host.contains(last.field) ? last.field :
        last.sourceStart === undefined ? null : host.querySelector<HTMLElement>(`[data-source-start="${last.sourceStart}"]`);
      if (field && document.activeElement !== field) field.focus({ preventScroll: true });
      const anchor = findPoint(host, last.anchor);
      const focus = findPoint(host, last.focus);
      if (anchor && focus) window.getSelection()?.setBaseAndExtent(...anchor, ...focus);
    }) : undefined;
    return () => {
      if (frame !== undefined) cancelAnimationFrame(frame);
      if (!parking.current || resolveAppRoutePathname(window.location.pathname) !== MARKDOWN_STUDIO_PATH) {
        release();
        return;
      }
      const field = document.activeElement;
      if (field instanceof HTMLElement && host.contains(field)) {
        const selection = window.getSelection();
        editing.current = {
          field,
          sourceStart: field.dataset.sourceStart,
          anchor: selectionPoint(selection?.anchorNode ?? null, selection?.anchorOffset ?? 0),
          focus: selectionPoint(selection?.focusNode ?? null, selection?.focusOffset ?? 0),
        };
        // Older engines detach on appendChild. End the pending text edit while
        // the old DOM is still attached, before restoring its source offset.
        if (!(parking.current as ParentWithMove).moveBefore) field.blur();
      }
      moveHost(parking.current, host);
    };
  }, [release]);
  return <Workspace.Provider value={attach}>
    {children}
    {openedHost && <div ref={parking} style={{ position: 'fixed', width: 0, height: 0, overflow: 'hidden', pointerEvents: 'none' }} />}
    {openedHost && createPortal(
      <AppErrorBoundary><Suspense fallback={null}><MarkdownEditorPanel /></Suspense></AppErrorBoundary>,
      openedHost
    )}
  </Workspace.Provider>;
}

export function MarkdownWorkspaceSlot() {
  const attach = useContext(Workspace);
  const slot = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (attach && slot.current) return attach(slot.current);
  }, [attach]);
  return <div ref={slot} className={styles.slot} />;
}

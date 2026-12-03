import { useCallback, useLayoutEffect, useRef, useState, type RefObject } from 'react';
import { boundaryDelete, focusPreviewAt, previewLeaves, previewRange, replacePreviewRange, type PreviewEdit } from './markdown-preview-selection';

interface Options {
  host: RefObject<HTMLDivElement>;
  source: string;
  whole: boolean;
  change: (text: string) => void;
  history: (redo: boolean) => void;
  select?: (start: number, end: number, focus?: number) => void;
}

export function usePreviewEditing(options: Options) {
  const latest = useRef(options);
  latest.current = options;
  const pending = useRef<{ source: string; offset: number }>();
  const [revision, redraw] = useState(0);
  const apply = useCallback((edit: PreviewEdit) => {
    const root = latest.current.host.current;
    if (!root) return;
    const { source, change, select } = latest.current;
    const next = source.slice(0, edit.start) + edit.insert + source.slice(edit.end);
    if (next === source) {
      focusPreviewAt(root, source, edit.caret, edit.caret > edit.start);
      select?.(edit.caret, edit.caret);
    } else {
      pending.current = { source: next, offset: edit.caret };
      change(next);
    }
  }, []);
  useLayoutEffect(() => {
    const caret = pending.current;
    if (!caret) return;
    pending.current = undefined;
    if (options.host.current && caret.source === options.source) {
      focusPreviewAt(options.host.current, options.source, caret.offset);
      options.select?.(caret.offset, caret.offset);
    }
  }, [options.host, options.source, options.select, revision]);
  useLayoutEffect(() => {
    const root = options.host.current;
    if (!root) return;
    const events = new AbortController();
    const listen = { signal: events.signal };
    const owned = (event: Event) => event.target instanceof Element && !event.target.closest('textarea,input,button,select,summary,a,[contenteditable=false]');
    const selection = () => {
      const s = document.getSelection();
      if (!s?.rangeCount) return;
      const range = s.getRangeAt(0);
      return root.contains(range.startContainer) && root.contains(range.endContainer) ? range : undefined;
    };
    function replacement(range: AbstractRange, text: string) {
      if (!root) return;
      const { source, whole } = latest.current;
      if (whole && range.startContainer === root && range.startOffset === 0 && range.endContainer === root && range.endOffset === root.childNodes.length) {
        return { start: 0, end: source.length, insert: text, caret: text.length };
      }
      const bounds = previewRange(root, source, range);
      return bounds && replacePreviewRange(source, bounds, text);
    }
    function erase(range: Range, direction: boolean) {
      if (!root) return;
      if (!range.collapsed) return replacement(range, '');
      const bounds = previewRange(root, latest.current.source, range);
      return bounds && boundaryDelete(root, latest.current.source, bounds.first, direction);
    }
    let composition: { range: PreviewEdit; source: string } | undefined;
    root.addEventListener('compositionstart', event => {
      const range = selection();
      const edit = owned(event) && range && replacement(range, '');
      if (edit) composition = { range: edit, source: latest.current.source };
    }, listen);
    root.addEventListener('compositionend', event => {
      const saved = composition;
      composition = undefined;
      if (!saved) return;
      // WebKit/Chromium own the marked text until commit. Rebuild the affected DOM even on cancellation.
      if (saved.source === latest.current.source && event.data) {
        const { range } = saved;
        const at = range.caret - range.start;
        apply({ ...range, insert: range.insert.slice(0, at) + event.data + range.insert.slice(at), caret: range.caret + event.data.length });
      } else if (saved.source === latest.current.source) pending.current = { source: saved.source, offset: saved.range.caret };
      redraw(n => n + 1);
    }, listen);
    root.addEventListener('keydown', event => {
      if (!owned(event) || event.isComposing || composition) return;
      if ((event.metaKey || event.ctrlKey) && !event.altKey && event.key.toLowerCase() === 'a') {
        event.preventDefault();
        const range = document.createRange();
        range.selectNodeContents(root);
        const s = document.getSelection();
        s?.removeAllRanges(); s?.addRange(range);
        return;
      }
      if (!['Backspace', 'Delete'].includes(event.key) || event.altKey || event.metaKey || event.ctrlKey) return;
      const range = selection();
      const edit = range && erase(range, event.key === 'Backspace');
      if (edit) { event.preventDefault(); apply(edit); }
    }, listen);
    root.addEventListener('beforeinput', event => {
      if (!owned(event) || composition || event.isComposing) return;
      const range = selection();
      if (!range || !event.cancelable) return;
      event.preventDefault();
      const type = event.inputType;
      if (type === 'historyUndo' || type === 'historyRedo') { latest.current.history(type === 'historyRedo'); return; }
      const newline = latest.current.source.includes('\r\n') ? '\r\n' : '\n';
      let edit: PreviewEdit | undefined;
      if (type.startsWith('delete')) {
        edit = erase(range, type.endsWith('Backward')) ?? replacement(event.getTargetRanges()[0] || range, '');
      } else if (type === 'insertParagraph' || type === 'insertLineBreak') {
        edit = replacement(range, type === 'insertParagraph' ? newline + newline : newline);
      } else if (type.startsWith('insert') && event.data !== null) {
        edit = replacement(event.getTargetRanges()[0] || range, event.data);
      }
      if (edit) apply(edit);
    }, listen);
    root.addEventListener('paste', event => {
      if (!owned(event) || event.defaultPrevented || !event.clipboardData) return;
      const text = event.clipboardData.getData('text/plain');
      const range = selection();
      if (!range || !text) return;
      const newline = latest.current.source.includes('\r\n') ? '\r\n' : '\n';
      const edit = replacement(range, text.replace(/\r\n|\r|\n/g, newline));
      if (edit) { event.preventDefault(); apply(edit); }
    }, listen);
    // Caret anchors belong to the editing surface. Keep authored zero-width characters
    // and the browser's rich clipboard formats when a selection crosses a picture.
    function copyAcrossImage(range: Range, clipboard: DataTransfer) {
      if (!root || range.collapsed || !Array.from(root.querySelectorAll('[data-md-image-caret]')).some(node => range.intersectsNode(node))) return false;
      const clean = range.cloneRange();
      const anchorAt = (node: Node) => (node instanceof Element ? node : node.parentElement)?.closest('[data-md-image-caret]');
      const start = anchorAt(clean.startContainer), end = anchorAt(clean.endContainer);
      if (start) clean.setStartAfter(start);
      if (end) clean.setEndBefore(end);
      const box = document.createElement('div');
      box.append(clean.cloneContents());
      box.querySelectorAll('[data-md-image-caret], button:not(:has(img)), input, textarea').forEach(node => node.remove());
      box.style.cssText = 'position:fixed;left:-100000px;white-space:pre-wrap;pointer-events:none';
      document.body.append(box);
      try {
        clipboard.setData('text/plain', box.innerText);
        clipboard.setData('text/html', box.innerHTML);
      } finally { box.remove(); }
      return true;
    }
    root.addEventListener('copy', event => {
      const range = selection();
      if (owned(event) && event.clipboardData && range && copyAcrossImage(range, event.clipboardData)) event.preventDefault();
    }, listen);
    root.addEventListener('cut', event => {
      const range = selection();
      if (!owned(event) || !event.clipboardData || !range || range.collapsed) return;
      const edit = replacement(range, '');
      if (!edit) return;
      if (!copyAcrossImage(range, event.clipboardData)) event.clipboardData.setData('text/plain', range.toString());
      event.preventDefault(); apply(edit);
    }, listen);
    const reportSelection = () => {
      if (composition || document.activeElement !== root) return;
      const range = selection();
      const bounds = range && previewRange(root, latest.current.source, range);
      if (bounds && range) {
        const sel = document.getSelection();
        const backwards = sel?.focusNode === range.startContainer && sel.focusOffset === range.startOffset;
        latest.current.select?.(bounds.first.offset, bounds.last.offset, backwards ? bounds.first.offset : bounds.last.offset);
      }
    };
    document.addEventListener('selectionchange', reportSelection, listen);
    root.addEventListener('pointerup', reportSelection, listen);
    root.addEventListener('focus', () => {
      if (latest.current.source || selection()) return;
      const field = previewLeaves(root)[0];
      if (field) document.getSelection()?.collapse(field, 0);
    }, listen);
    return () => events.abort();
  }, [options.host, apply]);
  return { revision, apply };
}

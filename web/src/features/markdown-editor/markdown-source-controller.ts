import * as monaco from 'monaco-editor/editor/editor.api';
import { applySourceChanges, type SourceProjection } from './markdown-image-projection';
import styles from './MarkdownSourceEditor.module.css';
import { bindMarkdownFind } from './markdown-find';

type Editor = monaco.editor.IStandaloneCodeEditor;
interface Callbacks {
  project: (text: string) => SourceProjection;
  change: (text: string) => void;
  select: (start: number, end: number) => void;
  cursor: (line: number) => void;
  scroll: (line: number) => void;
  findVisibility: (open: boolean) => void;
  selection: () => { start: number; end: number };
  undo: (redo: boolean) => string;
}

export function bindSourceEditor(editor: Editor, initial: string, callbacks: () => Callbacks) {
  const model = editor.getModel()!;
  const search = bindMarkdownFind(editor, open => callbacks().findVisibility(open));
  const project = callbacks().project;
  let view = project(initial);
  let selectedImage = -1;
  let updating = false;
  let revision = 0;
  const decorations = editor.createDecorationsCollection();
  function decorate() {
    decorations.set(view.images.map(image => {
      const p = model.getPositionAt(image.at);
      const id = ' md-image-at-' + image.at + (selectedImage === image.at ? ' ' + styles.selected : '');
      return { range: new monaco.Range(p.lineNumber, p.column, p.lineNumber, p.column + 1), options: {
        inlineClassName: styles.imageGlyph + id,
        before: { content: '▧ ' + image.label, inlineClassName: styles.imageLabel + id,
          cursorStops: monaco.editor.InjectedTextCursorStops.Left },
        hoverMessage: { value: '点击选中图片，按 Backspace 或 Delete 删除。' },
        stickiness: monaco.editor.TrackedRangeStickiness.NeverGrowsWhenTypingAtEdges,
      } };
    }));
  }
  function selectRaw(start: number, end: number) {
    const first = model.getPositionAt(view.toView(start));
    const last = model.getPositionAt(view.toView(end, end !== start));
    editor.setSelection(monaco.Range.fromPositions(first, last));
  }
  function sync(source: string, force = false) {
    if (!force && view.source === source) return;
    revision++;
    updating = true;
    try {
      view = project(source);
      if (model.getValue() !== view.text) model.setValue(view.text);
      const range = callbacks().selection();
      decorate();
      selectRaw(range.start, range.end);
    } finally { updating = false; }
  }
  sync(initial, true);
  const changed = editor.onDidChangeModelContent(e => {
    if (updating) return;
    if (e.isUndoing || e.isRedoing) {
      const next = callbacks().undo(e.isRedoing);
      queueMicrotask(() => { if (!model.isDisposed()) sync(next, true); });
      return;
    }
    const ticket = ++revision;
    view = applySourceChanges(view, e.changes);
    callbacks().change(view.source);
    queueMicrotask(() => {
      if (ticket !== revision || model.isDisposed()) return;
      const compact = project(view.source);
      if (compact.text === view.text) {
        view = compact;
        decorate();
        return;
      }
      const selection = editor.getSelection();
      if (selection) callbacks().select(view.toRaw(model.getOffsetAt(selection.getStartPosition())),
        view.toRaw(model.getOffsetAt(selection.getEndPosition())));
      sync(view.source, true);
    });
  });
  function rawLine(pos: monaco.IPosition) {
    const offset = model.getOffsetAt(pos);
    return pos.lineNumber + view.images.reduce((count, image) =>
      count + (image.at < offset ? image.hiddenLines : 0), 0);
  }
  const focus = editor.onDidFocusEditorText(() => {
    const pos = editor.getPosition();
    if (!updating && pos) callbacks().cursor(rawLine(pos));
  });
  const click = editor.onMouseUp(({ target }) => {
    if (target.position && editor.hasTextFocus()) {
      const pos = editor.getPosition();
      if (pos) callbacks().cursor(rawLine(pos));
    }
  });
  const scroll = editor.onDidScrollChange(event => {
    const visible = event.scrollTopChanged && editor.getVisibleRanges()[0];
    if (visible && !updating) callbacks().scroll(rawLine(visible.getStartPosition()));
  });
  const cursor = editor.onDidChangeCursorSelection(({ selection }) => {
    if (updating || !editor.hasTextFocus()) return;
    const pos = selection.getPosition();
    const start = model.getOffsetAt(selection.getStartPosition()), end = model.getOffsetAt(selection.getEndPosition());
    const selected = end === start + 1 && view.images.some(image => image.at === start) ? start : -1;
    if (selected !== selectedImage) { selectedImage = selected; decorate(); }
    callbacks().cursor(rawLine(pos));
    callbacks().select(view.toRaw(start), view.toRaw(end));
  });
  const dom = editor.getDomNode()!;
  const events = new AbortController();
  dom.addEventListener('mousedown', event => {
    const target = event.target instanceof Element && event.target.closest('[class*="md-image-at-"]');
    if (!target || event.button !== 0 || event.shiftKey || event.metaKey || event.ctrlKey) return;
    const token = /(?:^|\s)md-image-at-(\d+)/.exec(target.className);
    const image = token && view.images.find(item => item.at === Number(token[1]));
    if (!image) return;
    event.preventDefault(); event.stopPropagation();
    editor.focus(); selectRaw(image.start, image.end);
  }, { capture: true, signal: events.signal });
  function clipboard(event: ClipboardEvent) {
    const selections = editor.getSelections();
    if (!selections?.length || !event.clipboardData || !view.images.length) return;
    const ranges = selections.map(s => s.isEmpty() ? new monaco.Range(s.startLineNumber, 1,
      Math.min(s.startLineNumber + 1, model.getLineCount()), s.startLineNumber < model.getLineCount() ? 1 : model.getLineMaxColumn(s.startLineNumber)) : s);
    const offsets = ranges.map(r => ({ start: model.getOffsetAt(r.getStartPosition()), end: model.getOffsetAt(r.getEndPosition()) }));
    if (!offsets.some(r => view.images.some(image => image.at >= r.start && image.at < r.end))) return;
    event.clipboardData.setData('text/plain', offsets.map(r => view.source.slice(view.toRaw(r.start), view.toRaw(r.end))).join('\n'));
    event.preventDefault(); event.stopImmediatePropagation();
    if (event.type === 'cut') editor.executeEdits('cut-image', ranges.map(range => ({ range, text: '' })));
  }
  dom.addEventListener('paste', event => {
    const data = event.clipboardData;
    if (event.defaultPrevented || !data || data.files.length) return;
    const text = data.getData('text/plain');
    const selections = editor.getSelections();
    if (!selections?.length || !/data:image\/[\w.+-]+;base64,/i.test(text)) return;
    // Bypass the visible model for copied image Markdown. The payload goes to
    // the document buffer and even a multi-megabyte paste renders as one cell.
    event.preventDefault(); event.stopImmediatePropagation();
    const insert = text.replace(/\r\n?|\n/g, view.source.includes('\r\n') ? '\r\n' : '\n');
    const ranges = selections.map(s => ({
      start: view.toRaw(model.getOffsetAt(s.getStartPosition())),
      end: view.toRaw(model.getOffsetAt(s.getEndPosition())),
    })).sort((a, b) => b.start - a.start);
    let next = view.source;
    for (const range of ranges) next = next.slice(0, range.start) + insert + next.slice(range.end);
    const caret = ranges[ranges.length - 1].start + insert.length;
    callbacks().change(next); callbacks().select(caret, caret);
    sync(next, true);
  }, { capture: true, signal: events.signal });
  dom.addEventListener('copy', clipboard, { capture: true, signal: events.signal });
  dom.addEventListener('cut', clipboard, { capture: true, signal: events.signal });
  return {
    sync, selectRaw,
    find: search.open,
    closeFind: search.close,
    goToLine(line: number) {
      let visibleLine = line;
      for (const image of view.images) {
        if (!image.hiddenLines) continue;
        const at = model.getPositionAt(image.at).lineNumber;
        if (at >= visibleLine) break;
        visibleLine -= Math.min(image.hiddenLines, visibleLine - at);
      }
      const pos = { lineNumber: visibleLine, column: 1 };
      editor.setPosition(pos); editor.revealPositionInCenter(pos);
    },
    offsetAt(x: number, y: number) {
      const pos = editor.getTargetAtClientPoint(x, y)?.position;
      return pos ? view.toRaw(model.getOffsetAt(pos)) : undefined;
    },
    restore() {
      const { start, end } = callbacks().selection();
      selectRaw(start, end);
      if (start) editor.revealPositionInCenterIfOutsideViewport(model.getPositionAt(view.toView(start)));
    },
    dispose() { revision++; search.dispose(); events.abort(); changed.dispose(); cursor.dispose(); scroll.dispose(); focus.dispose(); click.dispose(); decorations.clear(); },
  };
}

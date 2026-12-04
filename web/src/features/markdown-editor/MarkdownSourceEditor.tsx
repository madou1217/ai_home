import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import 'monaco-editor/nls/lang/zh-cn';
import '../../../node_modules/monaco-editor/esm/vs/base/browser/ui/codicons/codicon/codicon.css';
import Editor, { loader, type OnMount } from '@monaco-editor/react';
import * as monaco from 'monaco-editor/editor/editor.api';
import 'monaco-editor/languages/definitions/markdown/register';
import 'monaco-editor/features/find/register';
import 'monaco-editor/features/suggest/register';
import 'monaco-editor/features/snippet/register';
import 'monaco-editor/features/folding/register';
import { readThemeMode, subscribeThemeMode } from '@/services/theme-mode';

import type { SourceProjection } from './markdown-image-projection';
import { markdownSourceTheme } from './markdown-source-theme';
import { bindSourceEditor } from './markdown-source-controller';

loader.config({ monaco });
export type SourceEditor = ReturnType<typeof bindSourceEditor>;
// Source columns are one-based. A task can be a list item or a marker inside a table cell.
function taskAt(line: string, column: number) {
  for (let i = Math.max(0, column - 3); i < Math.min(column, line.length); i++) {
    if (line[i] === '[' && /[ xX]/.test(line.charAt(i + 1)) && line[i + 2] === ']') {
      return { column: i + 2, done: line[i + 1] !== ' ' };
    }
  }
}
interface Props {
  hud: boolean;
  content: string;
  project: (source: string) => SourceProjection;
  change: (text: string) => void;
  select: (start: number, end: number) => void;
  cursor: (line: number) => void;
  scroll: (line: number) => void;
  selection: () => { start: number; end: number };
  undo: (redo: boolean) => string;
  ready: (editor: SourceEditor | null) => void;
  findVisibility: (open: boolean) => void;
}
export default function MarkdownSourceEditor(props: Props) {
  const [mode, setMode] = useState(readThemeMode);
  useLayoutEffect(() => {
    setMode(readThemeMode());
    return subscribeThemeMode(setMode);
  }, []);
  const theme = useMemo(() => markdownSourceTheme(mode, props.hud), [mode, props.hud]);
  useLayoutEffect(() => { monaco.editor.defineTheme(theme.name, theme.data); }, [theme]);
  const binding = useRef<SourceEditor>();
  const latest = useRef(props);
  latest.current = props;
  useLayoutEffect(() => { binding.current?.sync(props.content); }, [props.content]);
  useEffect(() => {
    const provider = monaco.languages.registerCompletionItemProvider('markdown', {
      provideCompletionItems(model, pos) {
        const word = model.getWordUntilPosition(pos);
        const range = new monaco.Range(pos.lineNumber, word.startColumn, pos.lineNumber, pos.column);
        return { suggestions: [['待办', '- [ ] '], ['链接', '[标题](https://)'], ['表格', '| 名称 | 值 |\n| --- | --- |\n| 条目 | 内容 |']].map(([label, insertText]) => ({
          label, insertText, range, kind: monaco.languages.CompletionItemKind.Snippet
        })) };
      }
    });
    return () => { provider.dispose(); binding.current?.dispose(); binding.current = undefined; latest.current.ready(null); };
  }, []);
  const mount: OnMount = (editor) => {
    binding.current = bindSourceEditor(editor, latest.current.content, () => latest.current);
    latest.current.ready(binding.current);
    const toggleTask = (pos: monaco.IPosition) => {
      const model = editor.getModel();
      if (!model) return false;
      const line = model.getLineContent(pos.lineNumber);
      const task = taskAt(line, pos.column);
      if (!task) return false;
      const left = line.slice(0, task.column - 2);
      if (/(?:^|[^\\])(?:\\\\)*\\$/.test(left) || /^[([]/.test(line.slice(task.column + 1))) return false;
      // A bracket in an inline code span or fenced example is literal Markdown.
      let ticks = '';
      for (const token of left.matchAll(/`+/g)) {
        if (!ticks) ticks = token[0]; else if (ticks === token[0]) ticks = '';
      }
      if (ticks) return false;
      let fence = '';
      for (let i = 1; i <= pos.lineNumber; i++) {
        const match = /^(?:[ \t]*>[ \t]?)* {0,3}(`{3,}|~{3,})(.*)$/.exec(model.getLineContent(i));
        if (match && !fence) fence = match[1];
        else if (match && match[1][0] === fence[0] && match[1].length >= fence.length && !match[2].trim()) fence = '';
      }
      if (fence) return false;
      const range = new monaco.Range(pos.lineNumber, task.column, pos.lineNumber, task.column + 1);
      editor.pushUndoStop();
      editor.executeEdits('markdown-task', [{ range, text: task.done ? ' ' : 'x' }]);
      editor.pushUndoStop();
      return true;
    };
    editor.onMouseDown(({ target, event }) => {
      if (event.leftButton && !event.shiftKey && !event.altKey && !event.ctrlKey && !event.metaKey &&
          target.type === monaco.editor.MouseTargetType.CONTENT_TEXT && target.position) toggleTask(target.position);
    });
    editor.onKeyDown(event => {
      if (event.keyCode !== monaco.KeyCode.Space || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey ||
          event.browserEvent.isComposing || !editor.getSelection()?.isEmpty()) return;
      const pos = editor.getPosition();
      if (pos && toggleTask(pos)) { event.preventDefault(); event.stopPropagation(); }
    });
  };
  return <Editor height="100%" language="markdown" theme={theme.name}
    defaultValue="" onMount={mount}
    options={{ ariaLabel: 'Markdown 源码编辑器', automaticLayout: true, folding: true,
      fontFamily: theme.fontFamily, fontSize: 14, lineHeight: 23,
      lineNumbersMinChars: 3, lineDecorationsWidth: 12, overviewRulerLanes: 0, renderLineHighlight: 'line',
      scrollbar: { verticalScrollbarSize: 7, horizontalScrollbarSize: 7 },
      find: { addExtraSpaceOnTop: false }, minimap: { enabled: false }, padding: { top: 18, bottom: 18 }, scrollBeyondLastLine: false, wordWrap: 'on' }} />;
}

import { useEffect, useRef, useState } from 'react';
import Editor, { loader, type OnMount } from '@monaco-editor/react';
import * as monaco from 'monaco-editor/editor/editor.api';
import 'monaco-editor/languages/definitions/markdown/register';
import 'monaco-editor/features/find/register';
import 'monaco-editor/features/suggest/register';
import 'monaco-editor/features/snippet/register';
import 'monaco-editor/features/folding/register';
import { readThemeMode, subscribeThemeMode } from '@/services/theme-mode';

loader.config({ monaco });
// Match the editor paper and sidebar palette in both system appearances.
const sourceThemes = {
  light: { paper: '#f8faf6', ink: '#29372f', accent: '#285f49', muted: '#69786f', code: '#805233', active: '#edf3eb', selection: '#c9dfcf' },
  dark: { paper: '#18221d', ink: '#dce6df', accent: '#acd9bc', muted: '#99aaa0', code: '#e6b694', active: '#222f27', selection: '#385544' },
};
function defineSourceThemes() {
  for (const [mode, color] of Object.entries(sourceThemes)) {
    monaco.editor.defineTheme('aih-markdown-' + mode, {
      base: mode === 'dark' ? 'vs-dark' : 'vs', inherit: true,
      rules: [
        { token: 'keyword', foreground: color.accent.slice(1), fontStyle: 'bold' },
        { token: 'keyword.table', foreground: color.muted.slice(1), fontStyle: '' },
        { token: 'comment', foreground: color.muted.slice(1) },
        { token: 'variable', foreground: color.code.slice(1) },
        { token: 'string.link', foreground: color.accent.slice(1) },
      ],
      colors: {
        'editor.background': color.paper, 'editor.foreground': color.ink,
        'editorGutter.background': color.paper, 'editorLineNumber.foreground': color.muted,
        'editorLineNumber.activeForeground': color.accent, 'editorCursor.foreground': color.accent,
        'editor.lineHighlightBackground': color.active, 'editor.selectionBackground': color.selection,
      },
    });
  }
}
defineSourceThemes();
export type SourceEditor = monaco.editor.IStandaloneCodeEditor;
// Source columns are one-based. A task can be a list item or a marker inside a table cell.
function taskAt(line: string, column: number) {
  for (let i = Math.max(0, column - 3); i < Math.min(column, line.length); i++) {
    if (line[i] === '[' && /[ xX]/.test(line.charAt(i + 1)) && line[i + 2] === ']') {
      return { column: i + 2, done: line[i + 1] !== ' ' };
    }
  }
}
interface Props {
  content: string;
  change: (text: string) => void;
  select: (start: number, end: number) => void;
  cursor: (line: number) => void;
  ready: (editor: SourceEditor | null) => void;
}
export default function MarkdownSourceEditor(props: Props) {
  const [themeMode, setThemeMode] = useState(readThemeMode);
  useEffect(() => subscribeThemeMode(setThemeMode), []);
  const latest = useRef(props);
  latest.current = props;
  useEffect(() => {
    const provider = monaco.languages.registerCompletionItemProvider('markdown', {
      triggerCharacters: ['['],
      provideCompletionItems(model, pos) {
        const line = model.getLineContent(pos.lineNumber);
        const marker = taskAt(line, pos.column);
        if (marker) {
          const { done, column: taskColumn } = marker;
          return { suggestions: [{ label: done ? '清除 x · 待办' : '填写 x · 完成',
            kind: monaco.languages.CompletionItemKind.Value, insertText: done ? ' ' : 'x',
            filterText: line.slice(taskColumn - 1, pos.column - 1),
            range: new monaco.Range(pos.lineNumber, taskColumn, pos.lineNumber, taskColumn + 1) }] };
        }
        const word = model.getWordUntilPosition(pos);
        const range = new monaco.Range(pos.lineNumber, word.startColumn, pos.lineNumber, pos.column);
        return { suggestions: [['待办', '- [ ] '], ['链接', '[标题](https://)'], ['表格', '| 名称 | 值 |\n| --- | --- |\n| 条目 | 内容 |']].map(([label, insertText]) => ({
          label, insertText, range, kind: monaco.languages.CompletionItemKind.Snippet
        })) };
      }
    });
    return () => { provider.dispose(); latest.current.ready(null); };
  }, []);
  const mount: OnMount = (editor) => {
    latest.current.ready(editor);
    editor.onDidChangeCursorSelection(({ selection }) => {
      const model = editor.getModel();
      if (!model || !editor.hasTextFocus()) return;
      latest.current.cursor(editor.getPosition()?.lineNumber || 1);
      latest.current.select(model.getOffsetAt(selection.getStartPosition()), model.getOffsetAt(selection.getEndPosition()));
    });
    editor.onMouseDown(({ target }) => {
      const pos = target.position;
      if (!pos) return;
      const marker = taskAt(editor.getModel()?.getLineContent(pos.lineNumber) || '', pos.column);
      if (marker) {
        requestAnimationFrame(() => {
          editor.setPosition({ lineNumber: pos.lineNumber, column: marker.column });
          editor.trigger('markdown', 'editor.action.triggerSuggest', {});
        });
      }
    });
  };
  return <Editor height="100%" language="markdown" theme={'aih-markdown-' + themeMode}
    value={props.content} onChange={(next) => props.change(next ?? '')} onMount={mount}
    options={{ ariaLabel: 'Markdown 源码编辑器', automaticLayout: true, folding: true,
      fontFamily: '"SFMono-Regular", "Cascadia Code", Consolas, "Liberation Mono", monospace', fontSize: 14, lineHeight: 23,
      lineNumbersMinChars: 3, lineDecorationsWidth: 12, overviewRulerLanes: 0, renderLineHighlight: 'line',
      scrollbar: { verticalScrollbarSize: 7, horizontalScrollbarSize: 7 },
      minimap: { enabled: false }, padding: { top: 18, bottom: 18 }, scrollBeyondLastLine: false, wordWrap: 'on' }} />;
}

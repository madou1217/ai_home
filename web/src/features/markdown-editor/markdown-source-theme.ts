import type { editor } from 'monaco-editor/editor/editor.api';
import type { ThemeMode } from '@/services/theme-mode';

const sourceThemes = {
  light: { paper: '#f8faf6', ink: '#29372f', accent: '#285f49', muted: '#69786f', code: '#805233', active: '#edf3eb', selection: '#c9dfcf' },
  dark: { paper: '#18221d', ink: '#dce6df', accent: '#acd9bc', muted: '#99aaa0', code: '#e6b694', active: '#222f27', selection: '#385544' },
};
// Monaco expects resolved color values rather than CSS custom properties.
export function markdownSourceTheme(mode: ThemeMode, hud: boolean) {
  const name = 'aih-markdown-' + (hud ? 'hud-' : '') + mode;
  const tokens = getComputedStyle(document.documentElement);
  const token = (key: string) => tokens.getPropertyValue('--color-' + key).trim();
  const color = hud ? {
    paper: token('surface'), ink: token('text'), accent: token('accent'), muted: token('muted'),
    code: token('warning'), active: token('surface-raised'), selection: token('border-strong'),
  } : sourceThemes[mode];
  const data: editor.IStandaloneThemeData = {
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
      'editorWidget.background': color.paper, 'editorWidget.foreground': color.ink,
      'widget.border': color.selection, 'focusBorder': color.accent,
      'input.background': color.active, 'input.foreground': color.ink, 'input.placeholderForeground': color.muted,
      'inputOption.activeBorder': color.accent, 'toolbar.hoverBackground': color.selection,
      'editorGutter.background': color.paper, 'editorLineNumber.foreground': color.muted,
      'editorLineNumber.activeForeground': color.accent, 'editorCursor.foreground': color.accent,
      'editor.lineHighlightBackground': color.active, 'editor.selectionBackground': color.selection,
    },
  };
  const fontFamily = hud ? tokens.getPropertyValue('--font-mono').trim() : '"SFMono-Regular", "Cascadia Code", Consolas, "Liberation Mono", monospace';
  return { name, data, fontFamily };
}

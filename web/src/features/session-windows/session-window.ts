import type { GlobalSessionPreviewEntry, GlobalSessionRow } from '@/services/api';

export type SessionState = 'working' | 'waiting' | 'idle' | 'online';

export interface SessionItem extends GlobalSessionRow {
  key: string;
  state: SessionState;
  stateLabel: string;
  title: string;
  accountLabel: string;
  projectPath: string;
  projectName: string;
  lastActive: number;
  latestMessage: string;
  preview: GlobalSessionPreviewEntry[];
  previewSource: string;
}

// Older servers also return recoverable history. Live on a tmux row means
// attached, not alive: a detached pane is still a valid window.
export function isLiveWindow(row: GlobalSessionRow) {
  if (row.PaneDead || row.Origin === 'aih-ended') return false;
  if (row.Socket?.trim()) return !row.NativeOnly && row.PanePID > 0 && Boolean(row.Name?.trim());
  return row.Live === true;
}

function resolveState(row: GlobalSessionRow): { state: SessionState; label: string } {
  const turn = String(row.TurnState || '').toLowerCase();
  if (turn === 'working') return { state: 'working', label: '运行中' };
  if (turn === 'waiting') return { state: 'waiting', label: '等待输入' };
  if (turn === 'completed' || turn === 'idle') return { state: 'idle', label: '空闲' };
  return { state: 'online', label: '在线' };
}

function projectNameOf(path: string): string {
  const normalized = String(path || '').replace(/\\/g, '/').replace(/\/+$/, '');
  if (!normalized) return '未指定目录';
  const parts = normalized.split('/').filter(Boolean);
  return parts.length > 0 ? parts[parts.length - 1] : normalized;
}

export function toItem(row: GlobalSessionRow): SessionItem {
  const state = resolveState(row);
  const nativeId = String(row.NativeID || '').trim();
  const sessionKey = String(row.Socket || '').trim() && String(row.Name || '').trim()
    ? `tmux:${row.Socket}:${row.Name}`
    : JSON.stringify([row.Provider, row.AccountRef, nativeId || row.Name]);
  const message = String(row.LastMessage || '').trim();
  const role = String(row.LastMessageRole || '').trim();
  const preview = Array.isArray(row.Preview) ? row.Preview.filter((entry) => String(entry?.Text || '').trim()) : [];
  return {
    ...row,
    key: row.TerminalSessionKey || sessionKey,
    state: state.state,
    stateLabel: state.label,
    title: String(row.Label || row.Title || row.Name || row.Provider || '未命名会话').trim(),
    accountLabel: row.AccountID
      ? `#${row.AccountID}`
      : row.AccountRef
        ? `#${row.AccountRef.slice(-6)}`
        : '-',
    projectPath: String(row.Path || row.StartPath || '').trim(),
    projectName: projectNameOf(row.Path || row.StartPath || ''),
    lastActive: Number(row.LastMessageAtMS || row.LastActiveAtMS || row.LastActivityAtMS || row.CreatedAtMS || 0),
    latestMessage: message ? (role ? `${role} · ${message}` : message) : '',
    preview,
    previewSource: String(row.PreviewSource || (preview.length > 0 ? 'transcript' : '')),
  };
}

export function formatTime(ms: number): string {
  if (!ms) return '-';
  const date = new Date(ms < 1e11 ? ms * 1000 : ms);
  const pad = (value: number) => String(value).padStart(2, '0');
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

// `aih ss` matches the tmux name, not the thread currently visible inside it.
export function entryCommand(item: SessionItem): string {
  const target = (item.Socket ? item.Name : item.NativeID || item.Name)?.trim();
  if (!target || !/^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$/.test(target)) return '';
  return `aih ss --all ${target}`;
}

export function matchesWindow(item: SessionItem, focus: string) {
  return Boolean(focus) && (item.key === focus || item.Name === focus || item.NativeID === focus
    || Boolean(item.Socket && `tmux:${item.Socket}:${item.Name}` === focus));
}

export function providerAccent(provider: string): string {
  switch (String(provider || '').toLowerCase()) {
    case 'claude':
      return '#d97757';
    case 'codex':
      return '#10a37f';
    case 'codebuddy':
    case 'codebuddycn':
      return '#4f7cff';
    case 'gemini':
    case 'agy':
      return '#4285f4';
    case 'grok':
      return '#8b5cf6';
    default:
      return 'var(--color-accent)';
  }
}

export function entryRoleClass(entry: GlobalSessionPreviewEntry): string {
  const kind = String(entry.Kind || '').toLowerCase();
  if (kind === 'screen') return 'is-screen';
  if (kind === 'user') return 'is-user';
  if (kind === 'tool') return 'is-tool';
  return 'is-assistant';
}

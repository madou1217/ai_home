import type { GlobalSessionPreviewEntry, GlobalSessionRow } from '@/services/api';

export type SessionState = 'working' | 'waiting' | 'failed' | 'interrupted' | 'idle' | 'online';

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
  if (turn === 'failed') return { state: 'failed', label: '失败' };
  if (turn === 'interrupted') return { state: 'interrupted', label: '已中断' };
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

// 注意力优先级（参考 OpenBot Needs you / OpenFactory 顺序）：异常与中断仍置顶，
// 其次「等待你处理」高于普通运行中会话，让用户打开默认首屏先看到需要自己拍板的窗口。
export const SESSION_STATE_RANK: Record<SessionState, number> = {
  failed: 0,
  interrupted: 1,
  waiting: 2,
  working: 3,
  online: 4,
  idle: 5,
};

export function compareSessionItems(a: SessionItem, b: SessionItem, focusSessionKey: string): number {
  const focusDiff = Number(matchesWindow(b, focusSessionKey)) - Number(matchesWindow(a, focusSessionKey));
  if (focusDiff !== 0) return focusDiff;

  const stateDiff = SESSION_STATE_RANK[a.state] - SESSION_STATE_RANK[b.state];
  if (stateDiff !== 0) return stateDiff;

  if (a.state === 'working' && b.state === 'working') {
    const bucketDiff = Math.floor(b.lastActive / 60000) - Math.floor(a.lastActive / 60000);
    if (bucketDiff !== 0) return bucketDiff;
    const createdDiff = (b.CreatedAtMS || 0) - (a.CreatedAtMS || 0);
    if (createdDiff !== 0) return createdDiff;
    return a.key.localeCompare(b.key);
  }

  return b.lastActive - a.lastActive || a.key.localeCompare(b.key);
}

export function sessionPreviewLines(item: SessionItem, limit = 9): string[] {
  return item.preview
    .slice(-limit)
    .map((entry) => `${entry.Kind || ''}|${entry.Role || ''}|${entry.Text || ''}`);
}

export function sessionPreviewSignature(item: SessionItem): string {
  return `${item.previewSource}|${item.preview.length}|${sessionPreviewLines(item).join('\n')}`;
}

export function findUpdatedLineIndices(prevLines: string[], nextLines: string[]): Set<number> {
  const changed = new Set<number>();
  if (prevLines.length === 0 || nextLines.length === 0) return changed;

  // Detect classic upward terminal scroll: largest suffix of prev matching prefix of next
  const maxOverlap = Math.min(prevLines.length, nextLines.length);
  for (let overlap = maxOverlap; overlap >= 1; overlap -= 1) {
    let matches = true;
    const prevStart = prevLines.length - overlap;
    for (let i = 0; i < overlap; i += 1) {
      if (prevLines[prevStart + i] !== nextLines[i]) {
        matches = false;
        break;
      }
    }
    if (matches) {
      if (overlap < nextLines.length) {
        for (let i = overlap; i < nextLines.length; i += 1) {
          changed.add(i);
        }
        return changed;
      }
      // Identical suffix/prefix: no scroll change if lengths match; check in-place diff below
      if (prevLines.length === nextLines.length) return changed;
      break;
    }
  }

  for (let i = 0; i < nextLines.length; i += 1) {
    if (prevLines[i] !== nextLines[i]) {
      changed.add(i);
    }
  }
  return changed;
}

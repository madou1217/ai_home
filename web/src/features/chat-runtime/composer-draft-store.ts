import { resolveActiveTransportTarget, type WebUiTransportTarget } from '@/services/webui-auth-transport';

const STORAGE_KEY = 'aih:composer-drafts:v1';
const MAX_DRAFTS = 80;
const CARRY_WINDOW_MS = 5000;

/**
 * 草稿归属 = 「这段输入是写给哪个会话的」。
 *
 * 账号与 provider 是**运行目标**，不是会话身份：同一会话换账号、草稿换 provider 时用户的
 * 输入不该丢。因此 key 只由 Server + 会话（未绑定的新会话统一为 `new`）+ 项目目录组成；
 * 新会话在不同 provider 之间切换会生成新的 draft id，但都落在同一个 `new` 槽位上。
 * Chat / Work 由 projectPath 区分（空 = chat），不再单独存一份模式。
 */
export interface ComposerDraftIdentity {
  readonly device?: WebUiTransportTarget;
  readonly sessionId?: string;
  /** 尚未绑定原生/运行时会话的新会话：所有 provider 共用同一个草稿槽位。 */
  readonly draft?: boolean;
  readonly projectPath?: string;
}

interface DraftVersion {
  readonly value: string;
  readonly revision: string;
}

interface DraftStore {
  values: Record<string, string>;
  revisions: Record<string, string>;
}

export type CarryDraft = (instance: string) => void;
let pendingCarry: { from: string; target: string; instance: string; at: number; version: DraftVersion } | undefined;

export function composerDraftKey(identity: ComposerDraftIdentity): string {
  const server = identity.device ?? resolveActiveTransportTarget();
  return [
    server.serverId || 'local',
    server.isRemote ? server.scopeKey : 'same-origin',
    identity.draft ? 'new' : (identity.sessionId || 'new'),
    identity.projectPath || '',
  ].map((part) => encodeURIComponent(String(part))).join('|');
}

// Keep v1 text values readable by older windows. Revisions live in the same
// localStorage record so a write cannot leave the old revision on new text.
function readAll(): DraftStore {
  const raw = JSON.parse(window.localStorage.getItem(STORAGE_KEY) || '{}');
  const strings = (obj: unknown): Record<string, string> => Object.fromEntries(
    Object.entries(obj && typeof obj === 'object' ? obj : {})
      .filter((pair): pair is [string, string] => typeof pair[1] === 'string'),
  );
  return { values: strings(raw), revisions: strings(raw?.revisions) };
}

function save({ values, revisions }: DraftStore): void {
  const kept = Object.entries(values).slice(-MAX_DRAFTS);
  window.localStorage.setItem(STORAGE_KEY, JSON.stringify({
    ...Object.fromEntries(kept),
    revisions: Object.fromEntries(kept.map(([key]) => [key, revisions[key] || ''])),
  }));
}

function matches(all: DraftStore, key: string, version: DraftVersion): boolean {
  return all.values[key] === version.value && (all.revisions[key] || '') === version.revision;
}

// Never guess which chat a provider change came from by looking at the most
// recent edit. The caller knows the exact source and the new draft instance.
export function carryComposerDraftToNextSession(source: ComposerDraftIdentity, instance: string, version: DraftVersion): void {
  const from = composerDraftKey(source);
  const target = composerDraftKey({ ...source, draft: true });
  pendingCarry = from === target || !version.value ? undefined : { from, target, instance, version, at: Date.now() };
  const carry = pendingCarry;
  if (carry) window.setTimeout(() => {
    if (pendingCarry === carry) pendingCarry = undefined;
  }, CARRY_WINDOW_MS);
}

export function readComposerDraft(key: string, instance?: string): DraftVersion {
  const empty = { value: '', revision: '' };
  try {
    const all = readAll();
    const carry = pendingCarry;
    if (carry && carry.target === key && carry.instance === instance) {
      pendingCarry = undefined;
      if (!all.values[key] && matches(all, carry.from, carry.version) && Date.now() - carry.at <= CARRY_WINDOW_MS) {
        move(all, carry.from, key);
      }
    }
    return { value: all.values[key] || '', revision: all.revisions[key] || '' };
  } catch {
    return empty;
  }
}

function move(all: DraftStore, from: string, to: string): void {
  all.values[to] = all.values[from];
  all.revisions[to] = all.revisions[from] || '';
  delete all.values[from];
  delete all.revisions[from];
  save(all);
}

// A draft receiving its first native id stays mounted. Keep both unsaved
// input and its version when promoting the provisional storage slot.
export function adoptComposerDraft(from: string, to: string, version: DraftVersion): void {
  try {
    const all = readAll();
    if (!all.values[to] && matches(all, from, version)) move(all, from, to);
  } catch { /* Preserve the in-memory text if storage is unavailable. */ }
}

export function writeComposerDraft(key: string, version: DraftVersion): void {
  try {
    const all = readAll();
    delete all.values[key];
    if (version.value) {
      all.values[key] = version.value;
      all.revisions[key] = version.revision;
    }
    save(all);
  } catch { /* Storage failures must never interrupt typing. */ }
}

export function clearSubmittedDraft(key: string, version: DraftVersion): void {
  try {
    const all = readAll();
    if (!matches(all, key, version)) return;
    delete all.values[key];
    save(all);
  } catch { /* A receipt is still valid without local storage. */ }
}

// Legacy remote keys did not include the endpoint. Never auto-load that text
// on a potentially reassigned profile. Recovery is local and explicitly opted in.
export function legacyRemoteDraft(identity: ComposerDraftIdentity, restore = false): string {
  if (!identity.device?.isRemote || !identity.device.targetOrigin) return '';
  const target = composerDraftKey(identity);
  const parts = target.split('|');
  parts[1] = 'remote';
  const from = parts.join('|');
  try {
    const all = readAll();
    if (!all.values[from] || all.values[target]) return '';
    const text = all.values[from];
    if (restore) move(all, from, target);
    return text;
  } catch {
    return '';
  }
}

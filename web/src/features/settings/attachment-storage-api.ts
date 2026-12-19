import { fetchAuthorizedWebUiResource, isTransportTargetStillValid, resolveActiveTransportTarget, type WebUiTransportTarget } from '@/services/webui-auth-transport';
import { awaitControlOperation } from '@/services/control-operation';

export type FileTotals = { files: number; logicalBytes: number };
export type QueueSummary = { pending: number; due: number; blocked: number; otherHost: number; unknown: number; reasons: Record<string, number> };
export type Candidate = { relativePath: string; logicalBytes: number; modifiedAt: number };
export type AttachmentInspection = {
  observedAt: number;
  references: { records: number; uniquePaths: number };
  releases: QueueSummary;
  uploads: QueueSummary;
  inventory: {
    scope: string; complete: boolean; referenceCoverageComplete: boolean;
    entryLimit: number; examinedEntries: number; skippedEntries: number; incompleteReasons: string[];
    total: FileTotals; registered: FileTotals; trackedWork: FileTotals;
    unreferencedCandidates: FileTotals; unclassified: FileTotals;
    candidates: Candidate[]; candidateListTruncated: boolean;
  };
};

const invalid = () => new Error('服务返回的附件统计格式无效，请检查 Server 版本。');
function object(value: unknown): Record<string, unknown> {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) throw invalid();
  return value as Record<string, unknown>;
}
function count(value: unknown): number {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) throw invalid();
  return value;
}
function flag(value: unknown): boolean {
  if (typeof value !== 'boolean') throw invalid();
  return value;
}
function timestamp(value: unknown): number {
  const n = count(value);
  if (n > 8640000000000000) throw invalid();
  return n;
}
function totals(value: unknown): FileTotals {
  const v = object(value);
  return { files: count(v.files), logicalBytes: count(v.logicalBytes) };
}
function queue(value: unknown): QueueSummary {
  const v = object(value);
  const reasons = Object.fromEntries(Object.entries(object(v.reasons)).map(([k, n]) => [k, count(n)]));
  return { pending: count(v.pending), due: count(v.due), blocked: count(v.blocked), otherHost: count(v.otherHost), unknown: count(v.unknown), reasons };
}
function parse(value: unknown): AttachmentInspection {
  const body = object(value);
  if (body.ok !== true) throw invalid();
  const r = object(body.inspection), refs = object(r.references), i = object(r.inventory);
  if (i.scope !== 'aih_chat_attachments' || !Array.isArray(i.candidates) || i.candidates.length > 50 ||
      !Array.isArray(i.incompleteReasons) || !i.incompleteReasons.every(reason => typeof reason === 'string')) throw invalid();
  return {
    observedAt: timestamp(r.observedAt),
    references: { records: count(refs.records), uniquePaths: count(refs.uniquePaths) },
    releases: queue(r.releases), uploads: queue(r.uploads),
    inventory: {
      scope: i.scope, complete: flag(i.complete), referenceCoverageComplete: flag(i.referenceCoverageComplete),
      entryLimit: count(i.entryLimit), examinedEntries: count(i.examinedEntries), skippedEntries: count(i.skippedEntries),
      incompleteReasons: i.incompleteReasons, total: totals(i.total), registered: totals(i.registered),
      trackedWork: totals(i.trackedWork), unreferencedCandidates: totals(i.unreferencedCandidates), unclassified: totals(i.unclassified),
      candidateListTruncated: flag(i.candidateListTruncated),
      candidates: i.candidates.map(value => {
        const c = object(value);
        if (typeof c.relativePath !== 'string' || !c.relativePath || c.relativePath.startsWith('/') ||
            c.relativePath.includes('\\') || c.relativePath.split('/').some(p => p === '..')) throw invalid();
        return { relativePath: c.relativePath, logicalBytes: count(c.logicalBytes), modifiedAt: timestamp(c.modifiedAt) };
      }),
    },
  };
}
export function sameAttachmentServer(a: WebUiTransportTarget, b: WebUiTransportTarget): boolean {
  return a.scopeKey === b.scopeKey && a.targetOrigin === b.targetOrigin && a.serverId === b.serverId;
}
export async function readAttachmentStorage(target: WebUiTransportTarget, signal: AbortSignal): Promise<AttachmentInspection> {
  if (!target.targetOrigin || !isTransportTargetStillValid(target) || !sameAttachmentServer(target, resolveActiveTransportTarget())) {
    throw new Error('当前 Server 已变化，请重新检查。');
  }
  const body = await awaitControlOperation<Record<string, unknown>>(
    '/v0/webui/chat/sessions/storage/attachments', 'workspace', { method: 'GET', cache: 'no-store', signal }, 35000,
    async (url, init) => {
      if (!isTransportTargetStillValid(target) || !sameAttachmentServer(target, resolveActiveTransportTarget())) {
        throw new Error('当前 Server 已变化，请重新检查。');
      }
      let response = await fetchAuthorizedWebUiResource(url, { ...init, cache: 'no-store' }, target);
      // A saved Server may still reject receipt parameters. Only that
      // explicit rejection permits one legacy, read-only inspection.
      if (response.status === 400 && new URL(url, window.location.origin).searchParams.get('async') === '1') {
        const failure = await response.json().catch(() => null);
        if (failure?.error === 'attachment_inspection_query_invalid') {
          if (!isTransportTargetStillValid(target) || !sameAttachmentServer(target, resolveActiveTransportTarget())) {
            throw new Error('当前 Server 已变化，请重新检查。');
          }
          const legacy = new URL(url, window.location.origin);
          legacy.searchParams.delete('async');
          response = await fetchAuthorizedWebUiResource(legacy.pathname + legacy.search, { ...init, cache: 'no-store' }, target);
        }
      }
      if (response.status === 401 || response.status === 403) throw new Error('当前 Server 管理鉴权失败，请检查连接配置。');
      if (response.status === 404 || response.status === 405) throw new Error('当前 Server 尚未支持附件存储检查，请升级服务。');
      if (!response.ok) throw new Error('附件存储检查失败（HTTP ' + response.status + '），请重试。');
      return { status: response.status, payload: await response.json() };
    },
  );
  const result = parse(body);
  if (!isTransportTargetStillValid(target) || !sameAttachmentServer(target, resolveActiveTransportTarget())) throw new Error('当前 Server 已变化，请重新检查。');
  return result;
}

import { fetchAuthorizedWebUiResource, resolveActiveTransportTarget, isTransportTargetStillValid, type WebUiTransportTarget } from '@/services/webui-auth-transport';
import { awaitControlOperation } from '@/services/control-operation';
import { sameRunServer } from './agent-run-api';

export const storageKinds = {
  usage_ledger:'Gateway 原始账本', usage_agent_runs:'Gateway Run 关联',
  usage_run_history:'Gateway 历史索引', gateway_agent_tool_events:'Gateway 工具观测证据', gateway_gemini_tool_events:'Gemini 工具观测证据', model_usage_records:'模型用量观测',
  native_agent_turn_claims:'原生任务声明', model_usage_native_turn_evidence:'Codex 轮次证据',
  native_claude_message_evidence:'Claude 消息证据', native_agent_tool_events:'工具生命周期证据',
} as const;
type Kind = keyof typeof storageKinds;
function invalid(): never {throw new Error('Server 返回的存储检查格式无效。');}
function obj(v:unknown):Record<string,unknown>{if (!v||typeof v!=='object'||Array.isArray(v)) return invalid();return v as Record<string,unknown>;}
function num(v:unknown):number{if(typeof v!=='number'||!Number.isSafeInteger(v)||v<0)return invalid();return v;}
function bool(v:unknown):boolean{if(typeof v!=='boolean')return invalid();return v;}
function files(v:unknown,max=4){const x=obj(v);const result={files:num(x.files),bytes:num(x.logical_bytes),incomplete:bool(x.incomplete)};if(result.files>max)return invalid();return result;}
export async function readRunStorage(days: number, target: WebUiTransportTarget, signal: AbortSignal) {
  const check = () => {
    signal.throwIfAborted();
    if (!isTransportTargetStillValid(target) || !sameRunServer(target, resolveActiveTransportTarget())) {
      throw new Error('当前 Server 已变化，请重新检查。');
    }
  };
  const path = `/v0/webui/management/usage/run-storage?days=${days}`;
  const b = await awaitControlOperation<Record<string, unknown>>(path, 'run_storage_preview', { signal }, 12000,
    async (url, request) => {
      check();
      // Older servers accept only days. Opt in via Prefer on the initial
      // GET; every subsequent request reads the same inspection by ID.
      const next = new URL(url, window.location.origin);
      const headers = new Headers();
      if (next.searchParams.has('async')) {
        next.searchParams.delete('async');
        headers.set('Prefer', 'respond-async');
      }
      const res = await fetchAuthorizedWebUiResource(next.pathname + next.search,
        { ...request, method: 'GET', headers, cache: 'no-store' }, target);
      if (res.status === 401 || res.status === 403) throw new Error('管理鉴权失败。');
      if (res.status === 404 || res.status === 405) throw new Error('当前 Server 尚未支持存储检查，请升级。');
      if (res.status === 410) throw new Error('检查结果已过期，请重新检查。');
      if (res.status === 429) throw new Error('正在检查其他存储记录，请稍后重试。');
      if (!res.ok) throw new Error(`检查失败（HTTP ${res.status}），请重试。`);
      const payload = obj(await res.json());
      check();
      return { status: res.status, payload };
    });
  check();
  if(b.ok!==true||b.scope!=='run_storage_preview')return invalid();
  const r=obj(b.report),x=obj(r.registry);
  if(r.days!==days||r.retention!=='preserve_evidence'||!Array.isArray(r.counts)||(r.counts.length!==8&&r.counts.length!==9&&r.counts.length!==10))return invalid();
  const at=num(r.observed_at_ms),cutoff=num(r.cutoff_ms);
  const examined=num(x.examined),launches=num(x.valid),older=num(x.older),skipped=num(x.skipped);
  if(cutoff>=at||examined>4096||launches+skipped!==examined||older>launches)return invalid();
  const seen=new Set<string>();
  const counts=r.counts.map(value=>{const c=obj(value);
    if(typeof c.kind!=='string'||!Object.prototype.hasOwnProperty.call(storageKinds,c.kind)||seen.has(c.kind))return invalid();
    seen.add(c.kind);const rows=num(c.rows),truncated=bool(c.truncated);
    if(rows>100000||(truncated&&rows!==100000))return invalid();
    return {kind:c.kind as Kind,rows,truncated};
  });
  if(Object.keys(storageKinds).some(k=>k!=='gateway_agent_tool_events'&&k!=='gateway_gemini_tool_events'&&!seen.has(k)))return invalid();
  const preservedIndex=x.preserved_index===undefined?null:files(x.preserved_index,32);
  const recoveryGenerations=x.recovery_generations===undefined?null:num(x.recovery_generations);
  if((preservedIndex===null)!==(recoveryGenerations===null)||(recoveryGenerations!==null&&recoveryGenerations>8))return invalid();
  return {preservedIndex,recoveryGenerations,at,cutoff,days,database:files(r.database),index:files(x.index),examined,launches,older,skipped,
    receiptBytes:num(x.receipt_bytes),truncated:bool(x.truncated),counts};
}
export type RunStorageReport=Awaited<ReturnType<typeof readRunStorage>>;

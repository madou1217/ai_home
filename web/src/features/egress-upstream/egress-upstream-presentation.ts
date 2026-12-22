// 上游地区策略的纯展示逻辑（被 PoolScopePicker / EgressUpstreamPanel / 账号出口弹窗共用）。

import { describeEgressError } from '@/features/accounts/zcode-egress-presentation';
import type {
  EgressActionResult,
  EgressCatalogGroup,
  EgressGeo,
  EgressMatchField,
  EgressNodeVerdict,
  EgressPoolScope,
  EgressRule,
  EgressUpstream,
  EgressUpstreamAccount,
  EgressUpstreamNode,
  EgressVerdictStatus
} from './types';

export const MATCH_FIELD_LABELS: Record<EgressMatchField, string> = {
  country: '国家/地区',
  region: '省/州',
  city: '城市',
  asn: 'ASN',
  cidr: 'IP 段',
  nodes: '节点',
  groups: '自建分组'
};

export const EDITABLE_MATCH_FIELDS: EgressMatchField[] = ['country', 'region', 'city', 'asn', 'cidr'];

export type VerdictTone = 'success' | 'error' | 'processing' | 'default' | 'warning';

/** 判定 → 标签文字 + 色调。soft = 依据只是预置提示 / 位置推断，可被实测推翻。 */
export function describeVerdict(verdict: Pick<EgressNodeVerdict, 'status' | 'source' | 'soft'> | null | undefined): { label: string; tone: VerdictTone } {
  if (!verdict) return { label: '未知', tone: 'default' };
  const { status, source } = verdict;
  if (status === 'pending') return { label: '待定位', tone: 'processing' };
  if (status === 'denied') {
    if (source === 'manual') return { label: '全局已关闭', tone: 'error' };
    if (source === 'policy') return { label: '全局拦截', tone: 'error' };
    if (source === 'cooldown') return { label: '冷却中', tone: 'warning' };
    if (source === 'rule') return { label: '规则拒绝', tone: 'error' };
    if (source === 'evidence') return { label: '实测被拒', tone: 'error' };
    return { label: '提示拒绝', tone: 'warning' };
  }
  if (status === 'allowed') {
    if (source === 'rule') return { label: '规则允许', tone: 'success' };
    if (source === 'evidence') return { label: verdict.soft ? '可连通' : '实测可用', tone: 'success' };
    return { label: '位置允许', tone: 'success' };
  }
  return { label: '未知', tone: 'default' };
}

export function isUsable(status: EgressVerdictStatus) {
  return status === 'allowed' || status === 'unknown';
}

/** 「🇺🇸 US」：国家码 → 旗帜 + 码；没有国家码返回 ''。 */
export function countryFlag(code?: string | null) {
  const value = String(code || '').trim().toUpperCase();
  if (!/^[A-Z]{2}$/.test(value)) return '';
  return String.fromCodePoint(...[...value].map((char) => 0x1f1a5 + char.charCodeAt(0)));
}

export function describeGeo(geo?: EgressGeo | null) {
  if (!geo || !geo.country) return '位置未知';
  return [`${countryFlag(geo.country)} ${geo.country}`, geo.region, geo.city !== geo.region ? geo.city : ''].filter(Boolean).join(' · ');
}

/** 规则一句话：「拒绝 · 国家/地区 HK、MO · 城市 hong kong」。 */
export function summarizeRule(rule: Pick<EgressRule, 'effect' | 'match'>) {
  const parts = (Object.keys(MATCH_FIELD_LABELS) as EgressMatchField[])
    .filter((field) => rule.match[field] && rule.match[field].length)
    .map((field) => `${MATCH_FIELD_LABELS[field]} ${rule.match[field].join('、')}`);
  return `${rule.effect === 'allow' ? '允许' : '拒绝'} · ${parts.join(' 且 ') || '（空规则）'}`;
}

export function emptyMatch() {
  return { country: [], region: [], city: [], asn: [], cidr: [], nodes: [], groups: [] };
}

/** 有效期：「7 天」「12 小时」「30 分钟」。 */
export function formatTtl(ms: number) {
  const value = Number(ms) || 0;
  const day = 24 * 60 * 60 * 1000;
  const hour = 60 * 60 * 1000;
  if (value >= day && value % day === 0) return `${value / day} 天`;
  if (value >= hour && value % hour === 0) return `${value / hour} 小时`;
  return `${Math.max(1, Math.round(value / 60000))} 分钟`;
}

/** HTTP 成功不代表每个节点可连通，后台任务也可能被已有任务占用。 */
export function describeProbeResult(result: EgressActionResult) {
  if (!result.ok) return { tone: 'warning' as const, text: result.message?.trim() || result.error?.trim() || '未能执行测试' };
  if (result.alreadyRunning) return { tone: 'info' as const, text: '已有后台测试在运行，本次未启动新测试' };
  if (result.background) return { tone: 'info' as const, text: `已启动后台测试${result.count ? `（${result.count} 个节点）` : ''}` };
  const results = result.results || [];
  if (!results.length) return { tone: 'warning' as const, text: '没有返回节点测试结果' };
  const reachable = results.filter((item) => item.status === 'reachable').length;
  const blocked = results.filter((item) => item.status === 'blocked').length;
  const skipped = results.length - reachable - blocked;
  return {
    tone: blocked || skipped ? 'warning' as const : 'success' as const,
    text: `测试结果：${reachable} 个可连通，${blocked} 个被拒，${skipped} 个跳过`
  };
}

export function poolScopeProblem(scope: EgressPoolScope) {
  if (scope.kind === 'nodes' && !scope.nodes?.some((id) => id.trim())) return '请至少选择一个节点，或切换为全部节点';
  if (scope.kind === 'groups' && !scope.groups?.some((id) => id.trim())) return '请至少选择一个分组，或切换为全部节点';
  return '';
}

/** 用完整上游候选解析旧 identity。新 ID 优先，重名、缺 ID 和未加载的引用原样保留，不代选。 */
export function resolvePoolScope(nodes: EgressUpstreamNode[], input: EgressPoolScope) {
  const ids = new Set<string>();
  const duplicates = new Set<string>();
  const legacy = new Map<string, string>();
  for (const { nodeId, identity, legacyIdentityUnique } of nodes) {
    if (nodeId?.trim()) {
      if (ids.has(nodeId)) duplicates.add(nodeId);
      ids.add(nodeId);
    }
    if (identity) legacy.set(identity, legacyIdentityUnique === false || legacy.has(identity) ? '' : nodeId);
  }
  const selectable = (id: string) => ids.has(id) && !duplicates.has(id);
  const refs = [...new Set((input.nodes || []).map((ref) => {
    const id = legacy.get(ref);
    return !ids.has(ref) && id && selectable(id) ? id : ref;
  }))];
  const changed = !input.nodes || !input.groups || refs.length !== input.nodes.length || refs.some((ref, i) => ref !== input.nodes[i]);
  const scope = changed ? { ...input, nodes: refs, groups: input.groups || [] } : input;
  const selected = new Set(refs.filter(selectable));
  const missing = refs.filter((ref) => !selectable(ref));
  const groups = new Set(scope.groups);
  const inScope = nodes.filter((node) => {
    if (scope.kind === 'nodes') return selected.has(node.nodeId);
    if (scope.kind === 'groups') return node.groups.some((id) => groups.has(id));
    return true;
  });
  return { scope, selected, missing, selectable, inScope };
}

/** 范围 × 判定的汇总，和探测共用同一批解析后的节点。 */
export function summarizeScope(inScope: EgressUpstreamNode[]) {
  const usable = inScope.filter((node) => isUsable(node.verdict.status));
  const denied = inScope.filter((node) => node.verdict.status === 'denied');
  const pending = inScope.filter((node) => node.verdict.status === 'pending');
  return { inScope: inScope.length, usable: usable.length, denied: denied.length, pending: pending.length };
}

export function describeScopeSummary(summary: ReturnType<typeof summarizeScope>) {
  if (summary.inScope === 0) return { tone: 'error' as const, text: '所选范围里没有节点' };
  if (summary.usable === 0) {
    return summary.pending > 0
      ? { tone: 'warning' as const, text: `正在查询 ${summary.pending} 个节点的位置，查到后才会放行` }
      : { tone: 'error' as const, text: `所选 ${summary.inScope} 个节点当前均不可用，请检查全局状态和上游判定` };
  }
  const extra = [
    summary.denied ? `排除 ${summary.denied} 个被拒` : '',
    summary.pending ? `${summary.pending} 个待查位置` : ''
  ].filter(Boolean).join('，');
  return { tone: 'success' as const, text: `当前可用 ${summary.usable} 个节点${extra ? `（${extra}）` : ''}` };
}

/** 节点里出现过的国家（地区筛选芯片），按数量降序。 */
export function countriesOf(nodes: EgressUpstreamNode[]) {
  const counts = new Map<string, number>();
  nodes.forEach((node) => {
    const country = node.geo?.country || '';
    if (country) counts.set(country, (counts.get(country) || 0) + 1);
  });
  return [...counts.entries()].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).map(([code, count]) => ({ code, count }));
}

export function groupLabel(group: EgressCatalogGroup) {
  return `${group.name} · ${group.profileName}（${group.size}）`;
}

/** 同上游里还没设置出口的其它账号（保存后提示「一起设置」）。 */
export function sameUpstreamUnbound(upstream: EgressUpstream | null | undefined, accountRef: string): EgressUpstreamAccount[] {
  if (!upstream) return [];
  return upstream.accounts.filter((account) => account.accountRef !== accountRef && !account.egress);
}

/** 账号的出口一句话（账号列表徽标 / 上游面板）。 */
export function describeAccountEgress(account: EgressUpstreamAccount) {
  if (account.network && account.network.status === 'denied') {
    return { tone: 'error' as const, label: '网络被拒', detail: account.network.detail };
  }
  if (!account.egress) return { tone: 'default' as const, label: '未设置', detail: '使用默认网络' };
  if (account.egress.mode === 'pool') {
    if (account.lane?.blocked === 'egress_pool_lane_overflow') {
      return { tone: 'error' as const, label: '车道已满', detail: '已保存，尚未分配出口。释放车道后自动重试，或改用共享轮换。' };
    }
    if (account.lane?.blocked === 'egress_pool_not_ready') {
      return { tone: 'default' as const, label: '出口池未就绪', detail: '查看状态不会启动内核，可在出口池面板全局启动。' };
    }
    if (account.lane?.blocked) return { tone: 'error' as const, label: '出口池无可用节点', detail: describeEgressError(account.lane.blocked) };
    if (account.network) {
      return {
        tone: 'success' as const,
        label: '出口池 · 直连节点',
        detail: account.network.geoText || 'HTTP/SOCKS/SSH 直连节点'
      };
    }
    const actual = account.lane?.strategy || account.egress.strategy;
    const strategy = actual === 'sticky' ? '独占' : actual === 'session' ? '会话独占'
      : account.egress.strategy === 'sticky' ? '临时共享' : '共享';
    return {
      tone: 'success' as const,
      label: `出口池 · ${strategy}`,
      detail: account.lane ? `${account.lane.activeLabel || account.lane.activeNode || '选择中'} · 可用 ${account.lane.allowedCount}/${account.lane.scopeCount}` : ''
    };
  }
  const labels: Record<string, string> = { url: '代理地址', system: '系统代理', tun: '外部 TUN', ssh: 'SSH 出口' };
  return { tone: 'success' as const, label: labels[account.egress.mode] || account.egress.mode, detail: account.network?.geoText || account.egress.proxyUrl || '' };
}

export type BulkQuickSelect = 'unbound' | 'denied' | 'none';

/** 批量设置的快捷选择：未设置出口的 / 当前网络被拒的。 */
export function quickSelectAccounts(upstreams: EgressUpstream[], kind: BulkQuickSelect) {
  if (kind === 'none') return [];
  return upstreams.flatMap((upstream) => upstream.accounts
    .filter((account) => (kind === 'unbound'
      ? !account.egress
      : account.network?.status === 'denied'))
    .map((account) => account.accountRef));
}

/** 所选账号是否属于同一个上游（是 → 弹窗可以显示该上游的节点判定）。 */
export function commonUpstream(upstreams: EgressUpstream[], accountRefs: string[]) {
  if (accountRefs.length === 0) return null;
  const owners = new Set(accountRefs.map((ref) => upstreams.find((upstream) => upstream.accounts.some((account) => account.accountRef === ref))?.id || ''));
  if (owners.size !== 1) return null;
  const [id] = [...owners];
  return upstreams.find((upstream) => upstream.id === id) || null;
}

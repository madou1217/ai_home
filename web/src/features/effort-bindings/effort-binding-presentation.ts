import type { EffortBindingAccountOption, EffortBindingRule, EffortBindingRuleInput } from '@/services/api';

export const CANONICAL_EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'] as const;

export const EFFORT_LABELS: Record<string, string> = {
  none: '无 (None)',
  minimal: '极轻 (Minimal)',
  low: '低 (Low)',
  medium: '中 (Medium)',
  high: '高 (High)',
  xhigh: '极高 (XHigh)',
  max: 'Max',
  ultra: 'Ultra',
};

export const EFFORT_SHORT_LABELS: Record<string, string> = {
  none: '无',
  minimal: '极轻',
  low: '低',
  medium: '中',
  high: '高',
  xhigh: '极高',
  max: 'Max',
  ultra: 'Ultra',
};

export const EFFORT_SELECT_OPTIONS = CANONICAL_EFFORTS.map((value) => ({
  value,
  label: EFFORT_LABELS[value] || value,
}));

export const DEFAULT_SOURCE = 'max';
export const DEFAULT_PRIORITY = 10;

/** 草稿连线：与持久化 Rule 对应，带稳定的草稿 id（新连线用 draft- 前缀，保存后换成服务端 id）。 */
export interface DraftEdge {
  id: string;
  source: string;
  targetEffort: string;
  targetProvider: string;
  accountRef: string;
  priority: number;
  enabled: boolean;
  note: string;
}

export interface TargetNodeOption {
  /** 画布目标节点唯一 key：池为 pool:<provider>（auto 池为 pool:auto），具体账号为 acct:<accountRef>。 */
  key: string;
  kind: 'pool' | 'account';
  targetProvider: string;
  accountRef: string;
  title: string;
  subTitle: string;
  provider: string;
  enabled: boolean;
}

export function targetNodeKeyForRule(rule: Pick<EffortBindingRule, 'accountRef' | 'targetProvider'>): string {
  if (rule.accountRef && rule.accountRef.trim()) return 'acct:' + rule.accountRef.trim();
  const provider = (rule.targetProvider || 'auto').trim().toLowerCase() || 'auto';
  return 'pool:' + provider;
}

export function targetNodeKeyForDraft(edge: Pick<DraftEdge, 'accountRef' | 'targetProvider'>): string {
  if (edge.accountRef.trim()) return 'acct:' + edge.accountRef.trim();
  const provider = (edge.targetProvider || 'auto').trim().toLowerCase() || 'auto';
  return 'pool:' + provider;
}

export function buildTargetNodeOptions(
  accounts: EffortBindingAccountOption[],
  providers: string[],
): TargetNodeOption[] {
  const options: TargetNodeOption[] = [];
  const providerSet = new Set<string>(['auto']);
  for (const p of providers || []) {
    if (p && p !== 'all') providerSet.add(p.toLowerCase());
  }
  for (const a of accounts || []) {
    if (a.provider) providerSet.add(a.provider.toLowerCase());
  }
  for (const provider of Array.from(providerSet).sort()) {
    options.push({
      key: 'pool:' + provider,
      kind: 'pool',
      targetProvider: provider,
      accountRef: '',
      title: provider === 'auto' ? '自动账号池' : provider.toUpperCase() + ' 账号池',
      subTitle: provider === 'auto' ? '池内任意 Provider 符合阶梯与准入的账号' : provider + ' 下符合目标模型的候选账号',
      provider,
      enabled: true,
    });
  }
  const sortedAccounts = [...(accounts || [])].sort((a, b) => {
    if (a.provider !== b.provider) return a.provider.localeCompare(b.provider);
    return a.label.localeCompare(b.label);
  });
  for (const account of sortedAccounts) {
    options.push({
      key: 'acct:' + account.accountRef,
      kind: 'account',
      targetProvider: account.provider,
      accountRef: account.accountRef,
      title: account.cliAccountId ? account.provider + ':' + account.cliAccountId : account.label.split(' · ')[0],
      subTitle: account.email || account.label || account.accountRef,
      provider: account.provider.toLowerCase(),
      enabled: account.enabled,
    });
  }
  return options;
}

export function ruleToDraft(rule: EffortBindingRule): DraftEdge {
  return {
    id: rule.id,
    source: rule.source,
    targetEffort: rule.targetEffort,
    targetProvider: rule.targetProvider || 'auto',
    accountRef: rule.accountRef || '',
    priority: Number(rule.priority) || 0,
    enabled: rule.enabled !== false,
    note: rule.note || '',
  };
}

export function rulesToDraftsBySource(rules: EffortBindingRule[]): Record<string, DraftEdge[]> {
  const out: Record<string, DraftEdge[]> = {};
  for (const s of CANONICAL_EFFORTS) out[s] = [];
  for (const rule of rules || []) {
    const src = String(rule.source || '').toLowerCase();
    if (!out[src]) out[src] = [];
    out[src].push(ruleToDraft(rule));
  }
  for (const key of Object.keys(out)) {
    out[key] = sortDraftEdges(out[key]);
  }
  return out;
}

export function sortDraftEdges(edges: DraftEdge[]): DraftEdge[] {
  return [...edges].sort((a, b) => {
    if (a.priority !== b.priority) return b.priority - a.priority;
    const ak = targetNodeKeyForDraft(a);
    const bk = targetNodeKeyForDraft(b);
    if (ak !== bk) return ak.localeCompare(bk);
    return a.id.localeCompare(b.id);
  });
}

export function draftEdgesToInputs(edges: DraftEdge[]): EffortBindingRuleInput[] {
  return edges.map((edge) => ({
    targetEffort: edge.targetEffort,
    targetProvider: edge.targetProvider || 'auto',
    accountRef: edge.accountRef || '',
    priority: Number(edge.priority) || 0,
    enabled: edge.enabled !== false,
    note: edge.note || '',
  }));
}

function normalizeForCompare(edges: DraftEdge[]): string {
  const inputs = draftEdgesToInputs(sortDraftEdges(edges)).map((item) => ({
    targetEffort: item.targetEffort,
    targetProvider: item.targetProvider || 'auto',
    accountRef: item.accountRef || '',
    priority: item.priority || 0,
    enabled: item.enabled !== false,
    note: item.note || '',
  }));
  inputs.sort((a, b) => JSON.stringify(a).localeCompare(JSON.stringify(b)));
  return JSON.stringify(inputs);
}

export function sourceDraftDirty(savedRules: EffortBindingRule[], source: string, draft: DraftEdge[]): boolean {
  const savedForSource = (savedRules || []).filter((r) => r.source === source).map(ruleToDraft);
  return normalizeForCompare(savedForSource) !== normalizeForCompare(draft);
}

/** 客户端即时冲突预检：规则与服务端 ValidateCollection 同源，保存前给出可读反馈。 */
export function findDraftConflict(edges: DraftEdge[]): string | null {
  const enabled = edges.filter((e) => e.enabled);
  for (let i = 0; i < enabled.length; i++) {
    for (let j = i + 1; j < enabled.length; j++) {
      const a = enabled[i];
      const b = enabled[j];
      if (a.priority !== b.priority) continue;
      const pA = a.targetProvider || 'auto';
      const pB = b.targetProvider || 'auto';
      const providerOverlap = pA === 'auto' || pB === 'auto' || pA === pB;
      const accountOverlap = !a.accountRef || !b.accountRef || a.accountRef === b.accountRef;
      if (!providerOverlap || !accountOverlap) continue;
      if (a.targetEffort === b.targetEffort) {
        return '同一层存在完全相同的连线（P' + a.priority + ' → ' + a.targetEffort + '），请调整优先级或删除重复项。';
      }
      return '第 P' + a.priority + ' 层内目标重叠却绑定了两个不同档位（' + a.targetEffort + ' 与 ' + b.targetEffort + '）。同一层合池时无法同时发两个档位：请合并同档、把不同档位放到不同 Priority 层，或收窄到具体账号。';
    }
  }
  return null;
}

export interface DraftTierGroup {
  priority: number;
  edges: DraftEdge[];
}

export function groupDraftTiers(edges: DraftEdge[]): DraftTierGroup[] {
  const map = new Map<number, DraftEdge[]>();
  for (const edge of edges) {
    const list = map.get(edge.priority) || [];
    list.push(edge);
    map.set(edge.priority, list);
  }
  return Array.from(map.keys())
    .sort((a, b) => b - a)
    .map((priority) => ({
      priority,
      edges: (map.get(priority) || []).slice().sort((a, b) => targetNodeKeyForDraft(a).localeCompare(targetNodeKeyForDraft(b))),
    }));
}

/** 上移（更早尝试）/下移（更晚回退）整层：与相邻层交换 Priority 值。 */
export function moveDraftTier(edges: DraftEdge[], priority: number, direction: 'up' | 'down'): DraftEdge[] {
  const priorities = Array.from(new Set(edges.map((e) => e.priority))).sort((a, b) => b - a);
  const index = priorities.indexOf(priority);
  if (index < 0) return edges;
  const neighborIndex = direction === 'up' ? index - 1 : index + 1;
  if (neighborIndex < 0 || neighborIndex >= priorities.length) return edges;
  const neighbor = priorities[neighborIndex];
  return sortDraftEdges(edges.map((edge) => {
    if (edge.priority === priority) return { ...edge, priority: neighbor };
    if (edge.priority === neighbor) return { ...edge, priority };
    return edge;
  }));
}

export function tierIndexForPriority(tiers: DraftTierGroup[], priority: number): number {
  return tiers.findIndex((t) => t.priority === priority);
}

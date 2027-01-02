import type {
  RequirementAgentRoleId,
  RequirementOrchestrationCatalog,
  RequirementOrchestrationModelOption,
  RequirementOrchestrationProfile,
  RequirementOrchestrationRoleMeta
} from './requirements-api';

export const REQUIREMENT_AGENT_ROLES: readonly RequirementAgentRoleId[] = [
  'orchestrator',
  'planner',
  'backend',
  'executor',
  'frontend',
  'reviewer',
  'tester',
  'explorer'
];

export const EFFORT_ORDER: Record<string, number> = {
  none: 1,
  minimal: 2,
  low: 3,
  medium: 4,
  high: 5,
  xhigh: 6,
  max: 7,
  ultra: 8
};

export const EFFORT_LABELS: Record<string, string> = {
  none: 'None',
  minimal: 'Minimal',
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'XHigh',
  max: 'Max',
  ultra: 'Ultra',
  skip: '跳过',
  on_demand: '按需'
};

export interface OrchestrationValidationIssue {
  field: string;
  role?: RequirementAgentRoleId;
  message: string;
}

export interface ModelDistributionSlice {
  model: string;
  count: number;
  percent: number;
  roles: RequirementAgentRoleId[];
}

export function buildOrchestrationEmbeddedEffortMap(catalog?: RequirementOrchestrationCatalog): Map<string, string> {
  const map = new Map<string, string>();
  for (const item of catalog?.models || []) {
    const emb = item.embeddedEffort?.trim();
    const id = item.id?.trim().toLowerCase();
    if (id && emb) map.set(id, emb);
  }
  return map;
}

export function cloneOrchestrationProfile(profile: RequirementOrchestrationProfile): RequirementOrchestrationProfile {
  return JSON.parse(JSON.stringify(profile)) as RequirementOrchestrationProfile;
}

export function isEffortAllowed(effort: string, profile: RequirementOrchestrationProfile): { ok: boolean; reason?: string } {
  const normalized = effort.trim().toLowerCase();
  const order = EFFORT_ORDER[normalized];
  if (!order) return { ok: false, reason: `无效的推理级别 ${effort}` };
  const { scheduler } = profile;
  const minOrder = EFFORT_ORDER[scheduler.minEffort.trim().toLowerCase()];
  const maxOrder = EFFORT_ORDER[scheduler.maxEffort.trim().toLowerCase()];
  if (minOrder && order < minOrder) {
    return { ok: false, reason: `低于最低推理级别 ${EFFORT_LABELS[scheduler.minEffort] || scheduler.minEffort}` };
  }
  if (maxOrder && order > maxOrder) {
    return { ok: false, reason: `高于最高推理级别 ${EFFORT_LABELS[scheduler.maxEffort] || scheduler.maxEffort}` };
  }
  return { ok: true };
}

export function validateOrchestrationProfile(
  profile: RequirementOrchestrationProfile,
  embeddedEfforts?: ReadonlyMap<string, string>
): OrchestrationValidationIssue[] {
  const issues: OrchestrationValidationIssue[] = [];
  const { scheduler, dynamicEffortMatrix } = profile;

  const minOrder = EFFORT_ORDER[scheduler.minEffort.toLowerCase()] || 0;
  const defOrder = EFFORT_ORDER[scheduler.defaultEffort.toLowerCase()] || 0;
  const maxOrder = EFFORT_ORDER[scheduler.maxEffort.toLowerCase()] || 0;
  if (minOrder && maxOrder && minOrder > maxOrder) {
    issues.push({ field: 'scheduler.minEffort', message: '最低推理级别不能高于最高推理级别' });
  }
  if (minOrder && defOrder && defOrder < minOrder) {
    issues.push({ field: 'scheduler.defaultEffort', message: '默认推理级别不能低于最低推理级别' });
  }
  if (maxOrder && defOrder && defOrder > maxOrder) {
    issues.push({ field: 'scheduler.defaultEffort', message: '默认推理级别不能高于最高推理级别' });
  }
  if (scheduler.maxParallelAgents < 1 || scheduler.maxParallelAgents > 16) {
    issues.push({ field: 'scheduler.maxParallelAgents', message: '最大并行子代理数必须在 1–16 之间' });
  }

  for (const role of REQUIREMENT_AGENT_ROLES) {
    const entry = profile.agents[role];
    if (!entry?.enabled) continue;
    if (!entry.model?.trim()) {
      issues.push({ field: `agents.${role}.model`, role, message: '模型不能为空' });
    }
    if (!embeddedEfforts?.get((entry.model || '').trim().toLowerCase())) {
      const check = isEffortAllowed(entry.effort, profile);
      if (!check.ok) {
        issues.push({
          field: `agents.${role}.effort`,
          role,
          message: check.reason || '推理级别不符合约束'
        });
      }
    }
  }

  if (scheduler.dynamicEffort) {
    for (const rule of dynamicEffortMatrix) {
      for (const col of ['planner', 'executor', 'reviewer'] as const) {
        const val = (rule[col] || '').trim().toLowerCase();
        if (val === 'skip' || val === 'on_demand') continue;
        const check = isEffortAllowed(val, profile);
        if (!check.ok) {
          issues.push({
            field: `dynamicEffortMatrix.${rule.complexity}.${col}`,
            role: col,
            message: `${rule.label} · ${col}: ${check.reason}`
          });
        }
      }
    }
  }

  return issues;
}

export function getAvailableEffortOptions(
  modelOption: RequirementOrchestrationModelOption | undefined,
  profile: RequirementOrchestrationProfile,
  allEfforts: readonly string[]
): Array<{ value: string; label: string; disabled: boolean; hint?: string }> {
  const candidates =
    modelOption?.effortDeclared && modelOption.supportedEfforts.length > 0
      ? modelOption.supportedEfforts
      : allEfforts.filter((effort) => effort !== 'none');

  return candidates.map((effort) => {
    const check = isEffortAllowed(effort, profile);
    return {
      value: effort,
      label: EFFORT_LABELS[effort] || effort,
      disabled: !check.ok,
      hint: check.reason
    };
  });
}

export function computeModelDistribution(profile: RequirementOrchestrationProfile): ModelDistributionSlice[] {
  const counts = new Map<string, RequirementAgentRoleId[]>();
  let total = 0;
  for (const role of REQUIREMENT_AGENT_ROLES) {
    const entry = profile.agents[role];
    if (!entry?.enabled || !entry.model?.trim()) continue;
    const model = entry.model.trim();
    const list = counts.get(model) || [];
    list.push(role);
    counts.set(model, list);
    total++;
  }
  if (total === 0) return [];
  return Array.from(counts.entries())
    .map(([model, roles]) => ({
      model,
      count: roles.length,
      percent: Math.round((roles.length / total) * 100),
      roles
    }))
    .sort((a, b) => b.count - a.count || a.model.localeCompare(b.model));
}

export function renderOrchestrationPreview(
  profile: RequirementOrchestrationProfile,
  rolesMeta: RequirementOrchestrationRoleMeta[] = [],
  embeddedEfforts?: ReadonlyMap<string, string>
): { yaml: string; json: string } {
  const metaMap = new Map(rolesMeta.map((item) => [item.id, item]));
  const lines: string[] = [];
  lines.push('# 需求管理多 Agent 编排策略（Provider 无关）');
  lines.push('mode: custom');
  lines.push('scheduler:');
  lines.push(`  min_effort: ${profile.scheduler.minEffort}`);
  lines.push(`  default_effort: ${profile.scheduler.defaultEffort}`);
  lines.push(`  max_effort: ${profile.scheduler.maxEffort}`);
  lines.push(`  max_parallel_agents: ${profile.scheduler.maxParallelAgents}`);
  lines.push(`  dynamic_effort: ${profile.scheduler.dynamicEffort}`);
  lines.push(`  skip_planner_for_simple_tasks: ${profile.scheduler.skipPlannerForSimpleTasks}`);
  lines.push(`  require_review_for_critical_tasks: ${profile.scheduler.requireReviewForCriticalTasks}`);
  lines.push(`  require_tests: ${profile.scheduler.requireTests}`);
  lines.push(`  speed: ${profile.scheduler.speed}`);
  lines.push('roles:');
  let enabledAny = false;
  for (const role of REQUIREMENT_AGENT_ROLES) {
    const entry = profile.agents[role];
    if (!entry?.enabled) continue;
    enabledAny = true;
    const embedded = embeddedEfforts?.get((entry.model || '').trim().toLowerCase());
    const meta = metaMap.get(role);
    lines.push(`  ${role}:`);
    lines.push(`    model: ${entry.model}`);
    lines.push(`    effort: ${embedded || entry.effort}${embedded ? ' # 模型自带' : ''}`);
    if (entry.description?.trim() || meta?.defaultDescription) {
      lines.push(`    description: ${JSON.stringify(entry.description?.trim() || meta?.defaultDescription || '')}`);
    }
  }
  if (!enabledAny) {
    lines.push('  {} # 未启用子角色，沿用主执行器默认策略');
  }
  if (profile.scheduler.dynamicEffort && profile.dynamicEffortMatrix.length > 0) {
    lines.push('dynamic_effort_matrix:');
    for (const rule of profile.dynamicEffortMatrix) {
      lines.push(`  - complexity: ${rule.complexity} # ${rule.label}`);
      lines.push(`    planner: ${rule.planner}`);
      lines.push(`    executor: ${rule.executor}`);
      lines.push(`    reviewer: ${rule.reviewer}`);
    }
  }

  return {
    yaml: lines.join('\n'),
    json: JSON.stringify({ mode: 'custom', profile }, null, 2)
  };
}

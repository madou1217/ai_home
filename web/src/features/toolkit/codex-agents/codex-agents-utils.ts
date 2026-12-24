import type {
  CodexAgentDriveMode,
  CodexAgentRoleId,
  CodexAgentsModelCatalog,
  CodexAgentsModelOption,
  CodexAgentsProfile,
  CodexAgentsRoleMeta,
  CodexAgentsValidationIssue
} from '@/types';

export const CODEX_AGENT_ROLES: readonly CodexAgentRoleId[] = [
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

export const COMPLEXITY_ORDER = [
  'simple',
  'standard',
  'complex',
  'cross_module_refactor',
  'distributed_concurrency',
  'critical_race_deadlock'
] as const;

const CROSS_PROVIDER_PREFIXES = [
  'gemini-',
  'claude-',
  'deepseek-',
  'kimi-',
  'minimax-',
  'doubao-',
  'qwen-',
  'glm-',
  'grok-'
];

export function buildEmbeddedEffortMap(catalog?: CodexAgentsModelCatalog): Map<string, string> {
  const map = new Map<string, string>();
  if (!catalog) return map;
  const collect = (items?: CodexAgentsModelOption[]) => {
    for (const item of items || []) {
      const emb = item.embeddedEffort?.trim();
      const id = item.id?.trim().toLowerCase();
      if (id && emb) map.set(id, emb);
    }
  };
  collect(catalog.aihServerModels);
  collect(catalog.oauthModels);
  collect(catalog.accountModels);
  return map;
}

export function cloneProfile(profile: CodexAgentsProfile): CodexAgentsProfile {
  return JSON.parse(JSON.stringify(profile)) as CodexAgentsProfile;
}

export function isCrossProviderModelForOAuth(model: string): boolean {
  let lower = model.trim().toLowerCase();
  if (!lower) return false;
  const slash = lower.lastIndexOf('/');
  if (slash >= 0) lower = lower.slice(slash + 1);
  return CROSS_PROVIDER_PREFIXES.some((prefix) => lower.startsWith(prefix));
}

export function isModelAllowed(
  model: string,
  driveMode: CodexAgentDriveMode,
  allowCustomOAuthModels = false
): { ok: boolean; reason?: string } {
  const trimmed = model.trim();
  if (!trimmed) return { ok: false, reason: '模型不能为空' };
  if (driveMode === 'oauth' && !allowCustomOAuthModels && isCrossProviderModelForOAuth(trimmed)) {
    return { ok: false, reason: 'OAuth 直连驱动不支持跨 Provider 模型' };
  }
  return { ok: true };
}

export function isEffortAllowed(effort: string, profile: CodexAgentsProfile): { ok: boolean; reason?: string } {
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

export function validateProfileClient(
  profile: CodexAgentsProfile,
  driveMode: CodexAgentDriveMode,
  allowCustomOAuthModels = false,
  embeddedEfforts?: ReadonlyMap<string, string>
): CodexAgentsValidationIssue[] {
  const issues: CodexAgentsValidationIssue[] = [];
  const { scheduler, dynamicEffortMatrix } = profile;

  const minOrder = EFFORT_ORDER[scheduler.minEffort.toLowerCase()] || 0;
  const defOrder = EFFORT_ORDER[scheduler.defaultEffort.toLowerCase()] || 0;
  const maxOrder = EFFORT_ORDER[scheduler.maxEffort.toLowerCase()] || 0;
  if (minOrder && maxOrder && minOrder > maxOrder) {
    issues.push({ driveMode, field: 'scheduler.minEffort', message: '最低推理级别不能高于最高推理级别' });
  }
  if (minOrder && defOrder && defOrder < minOrder) {
    issues.push({ driveMode, field: 'scheduler.defaultEffort', message: '默认推理级别不能低于最低推理级别' });
  }
  if (maxOrder && defOrder && defOrder > maxOrder) {
    issues.push({ driveMode, field: 'scheduler.defaultEffort', message: '默认推理级别不能高于最高推理级别' });
  }
  if (scheduler.maxParallelAgents < 1 || scheduler.maxParallelAgents > 16) {
    issues.push({ driveMode, field: 'scheduler.maxParallelAgents', message: '最大并行子代理数必须在 1–16 之间' });
  }

  for (const role of CODEX_AGENT_ROLES) {
    const entry = profile.agents[role];
    if (!entry?.enabled) continue;
    const modelCheck = isModelAllowed(entry.model, driveMode, allowCustomOAuthModels);
    if (!modelCheck.ok) {
      issues.push({
        driveMode,
        field: `agents.${role}.model`,
        role,
        message: modelCheck.reason || '模型不符合约束'
      });
    }
    if (!embeddedEfforts?.get(entry.model.trim().toLowerCase())) {
      const effortCheck = isEffortAllowed(entry.effort, profile);
      if (!effortCheck.ok) {
        issues.push({
          driveMode,
          field: `agents.${role}.effort`,
          role,
          message: effortCheck.reason || '推理级别不符合约束'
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
            driveMode,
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

export function getCatalogModelsForMode(
  catalog: CodexAgentsModelCatalog | undefined,
  driveMode: CodexAgentDriveMode,
  allowCustomOAuthModels = false
): CodexAgentsModelOption[] {
  if (!catalog) return [];
  if (driveMode === 'aih_server') {
    return catalog.aihServerModels || [];
  }
  if (allowCustomOAuthModels && catalog.accountModels && catalog.accountModels.length > 0) {
    const merged = new Map<string, CodexAgentsModelOption>();
    for (const item of catalog.oauthModels || []) {
      merged.set(item.id.toLowerCase(), item);
    }
    for (const item of catalog.accountModels) {
      merged.set(item.id.toLowerCase(), item);
    }
    return Array.from(merged.values()).sort((a, b) => a.id.localeCompare(b.id));
  }
  return catalog.oauthModels || [];
}

export function getAvailableEffortOptions(
  modelOption: CodexAgentsModelOption | undefined,
  profile: CodexAgentsProfile,
  allEfforts: readonly string[]
): Array<{ value: string; label: string; disabled: boolean; hint?: string }> {
  const candidates =
    modelOption?.effortDeclared && modelOption.supportedEfforts.length > 0
      ? modelOption.supportedEfforts
      : allEfforts.filter((e) => e !== 'none');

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

export interface ModelDistributionSlice {
  model: string;
  count: number;
  percent: number;
  roles: CodexAgentRoleId[];
}

export function computeModelDistribution(profile: CodexAgentsProfile): ModelDistributionSlice[] {
  const counts = new Map<string, CodexAgentRoleId[]>();
  let total = 0;
  for (const role of CODEX_AGENT_ROLES) {
    const entry = profile.agents[role];
    if (!entry?.enabled || !entry.model.trim()) continue;
    total++;
    const key = entry.model.trim();
    const list = counts.get(key) || [];
    list.push(role);
    counts.set(key, list);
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

export function renderClientPreview(
  profile: CodexAgentsProfile,
  driveMode: CodexAgentDriveMode,
  roleMetaList: readonly CodexAgentsRoleMeta[],
  embeddedEfforts?: ReadonlyMap<string, string>
): { toml: string; yaml: string } {
  const metaMap = new Map(roleMetaList.map((item) => [item.id, item]));
  const enabledRoles = CODEX_AGENT_ROLES.filter((role) => profile.agents[role]?.enabled);
  const subagents = enabledRoles.filter((role) => role !== 'orchestrator');
  const orch = profile.agents.orchestrator;
  const speedTier = profile.scheduler.speed === 'fast' ? 'fast' : 'default';
  const hasEmbedded = (model?: string) => Boolean(model && embeddedEfforts?.get(model.trim().toLowerCase()));

  let toml = '';
  if (enabledRoles.length === 0) {
    toml = '# 所有 Agent 开关当前均为关闭状态：将完全使用 Codex Harness 默认调度，不注入任何覆盖配置。';
  } else {
    const parts: string[] = [];
    if (orch?.enabled) {
      const orchNote = hasEmbedded(orch.model) ? ' # 模型自带' : '';
      parts.push(
        `# Orchestrator（主控会话）\nmodel = ${JSON.stringify(orch.model)}\nmodel_reasoning_effort = ${JSON.stringify(orch.effort)}${orchNote}\nservice_tier = ${JSON.stringify(speedTier)}`
      );
    }
    if (subagents.length > 0) {
      const subLines = [
        '[agents]',
        'enabled = true',
        `max_concurrent_threads_per_session = ${profile.scheduler.maxParallelAgents}`
      ];
      for (const role of subagents) {
        const entry = profile.agents[role];
        const desc = entry.description?.trim() || metaMap.get(role)?.defaultDescription || '';
        const roleNote = hasEmbedded(entry.model) ? ' (模型自带)' : '';
        subLines.push(
          `\n[agents.${role}]\ndescription = ${JSON.stringify(desc)}\nconfig_file = "~/.ai_home/run/codex-agents/.../${driveMode}/${role}.toml"\n# -> model = ${JSON.stringify(entry.model)}, model_reasoning_effort = ${JSON.stringify(entry.effort)}${roleNote}`
        );
      }
      parts.push(subLines.join('\n'));
    }
    toml = parts.join('\n\n');
  }

  const yamlLines = [`# Drive Mode: ${driveMode}`];
  if (orch?.enabled) {
    const orchNote = hasEmbedded(orch.model) ? ' # 模型自带' : '';
    yamlLines.push(`orchestrator:\n  enabled: true\n  model: ${orch.model}\n  effort: ${orch.effort}${orchNote}\n`);
  } else {
    yamlLines.push('orchestrator:\n  enabled: false # Codex Harness 默认\n');
  }
  yamlLines.push('agents:');
  for (const role of CODEX_AGENT_ROLES.filter((r) => r !== 'orchestrator')) {
    const entry = profile.agents[role];
    yamlLines.push(`  ${role}:`);
    if (!entry?.enabled) {
      yamlLines.push('    enabled: false # Codex Harness 默认');
    } else {
      const roleNote = hasEmbedded(entry.model) ? ' # 模型自带' : '';
      yamlLines.push(`    enabled: true\n    model: ${entry.model}\n    effort: ${entry.effort}${roleNote}`);
    }
  }
  yamlLines.push(
    `\nscheduler:\n  min_effort: ${profile.scheduler.minEffort}\n  max_effort: ${profile.scheduler.maxEffort}\n  default_effort: ${profile.scheduler.defaultEffort}\n  max_parallel_agents: ${profile.scheduler.maxParallelAgents}\n  dynamic_effort: ${profile.scheduler.dynamicEffort}\n  skip_planner_for_simple_tasks: ${profile.scheduler.skipPlannerForSimpleTasks}\n  require_review_for_critical_tasks: ${profile.scheduler.requireReviewForCriticalTasks}\n  require_tests: ${profile.scheduler.requireTests}\n  speed: ${profile.scheduler.speed}`
  );

  return { toml, yaml: yamlLines.join('\n') };
}

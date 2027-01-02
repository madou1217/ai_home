import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { CODEX_AGENT_ROLES } from '@/features/toolkit/codex-agents/codex-agents-utils';
import type { Requirement, RequirementSchedulerSettings } from './requirements-api';
import { REQUIREMENT_STAGES, STAGE_NAME, type StageAgentSpec } from './requirement-stage-types';

function identity(spec: StageAgentSpec | RequirementSchedulerSettings, automatic = false) {
  const pooled = spec.accountRef === 'gateway' || (!spec.accountRef && automatic && spec.provider === 'codex');
  const account = pooled ? '网关池化' : spec.accountRef || (automatic && spec.provider ? '自动选号' : '未配置账号');
  return [spec.provider, account, spec.model || '未配置模型', spec.reasoningEffort, spec.serviceTier].filter(Boolean).join(' · ');
}

function orchestrationSummary(settings: RequirementSchedulerSettings) {
  const orch = settings.orchestration;
  if (!orch || orch.mode === 'single') return '单执行器模式';
  const drive = orch.driveMode === 'oauth' ? 'OAuth 直连' : 'AIH Server';
  if (orch.mode === 'inherit_codex') return `继承 Codex 全局 Agents（${drive}）`;
  const profile = orch.profiles?.[orch.driveMode || 'aih_server'];
  const roles = profile ? CODEX_AGENT_ROLES.filter((role) => profile.agents[role]?.enabled) : [];
  return roles.length > 0
    ? `独立多 Agent 编排（${drive} · ${roles.length}/8）：${roles.join(', ')}`
    : `独立多 Agent 编排（${drive} · 未启用子代理，按 Harness 默认）`;
}

interface Props {
  item: Requirement;
  settings: RequirementSchedulerSettings;
  target: WebUiTransportTarget;
}

export default function RequirementDispatchTarget({ item, settings, target }: Props) {
  const server = !item.workflow && settings.serverProfileId
    ? [settings.serverLabel, settings.serverProfileId].filter(Boolean).join(' · ') : '当前设备';
  const { workflow } = item;
  return <div style={{ display: 'grid', gap: 6, overflowWrap: 'anywhere' }}>
    <strong>{item.title}</strong>
    <div>设备：{target.isRemote ? target.serverId : '本地'} · {target.targetOrigin}</div>
    <div>工作区：{item.workspaceKind} · {item.workspacePath}</div>
    <div>执行端：{server}</div>
    {workflow ? REQUIREMENT_STAGES.map(stage => <div key={stage}>
      <strong>{STAGE_NAME[stage]}</strong>：{identity(workflow[stage])}
    </div>) : <>
      <div>执行账号与模型：{identity(settings, true)}</div>
      <div>调度编排：{orchestrationSummary(settings)}</div>
    </>}
  </div>;
}

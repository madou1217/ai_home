import { useEffect, useState } from 'react';
import { Input, Select, Switch, Tag, message } from 'antd';
import Button from '@/components/ui/AppButton';
import RequirementStageAccount, { useStageAccounts } from './requirement-stage-account';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { requirementsAPI, type RequirementSchedulerSettings } from './requirements-api';
import { REQUIREMENT_STAGES, STAGE_NAME, stageError, type RequirementStage, type RequirementStageCatalog, type RequirementWorkflow, type StageAgentSpec } from './requirement-stage-types';
import styles from './requirement-stages.module.css';

const DEFAULT_INSTRUCTIONS: Record<RequirementStage, string> = {
  plan: '阅读需求与项目现状，明确范围、依赖、实施步骤和可执行的验收标准；发现信息不足时说明阻塞点。',
  do: '按已确认计划实施需求，逐步记录真实改动与验证结果；遇到偏差时说明原因，不把未运行的验证写成通过。',
  review: '独立审查本轮固定候选版本，核对需求、差异、验证证据和遗留风险；明确给出通过或需要修改的结论。'
};

export function createStageWorkflow(settings?: Partial<RequirementSchedulerSettings>): RequirementWorkflow {
  const orch = settings?.orchestration;
  const activeProfile = orch?.mode === 'custom' ? orch.profiles?.[orch.driveMode || 'aih_server'] : undefined;
  const roleForStage = (phase: RequirementStage) => {
    if (!activeProfile) return undefined;
    if (phase === 'plan') return activeProfile.agents.planner?.enabled ? activeProfile.agents.planner : undefined;
    if (phase === 'review') return activeProfile.agents.reviewer?.enabled ? activeProfile.agents.reviewer : undefined;
    if (activeProfile.agents.executor?.enabled) return activeProfile.agents.executor;
    return activeProfile.agents.orchestrator?.enabled ? activeProfile.agents.orchestrator : undefined;
  };
  const stage = (phase: RequirementStage): StageAgentSpec => {
    const role = roleForStage(phase);
    const tier = activeProfile?.scheduler.speed === 'fast' ? 'fast' : (settings?.serviceTier || 'default');
    return {
      name: phase === 'plan' ? 'Planner' : phase === 'do' ? 'Implementer' : 'Reviewer',
      developerInstructions: role?.instructions?.trim() || DEFAULT_INSTRUCTIONS[phase], provider: 'codex',
      accountRef: settings?.provider === 'codex' && settings.accountRef?.startsWith('acct_') ? settings.accountRef : '',
      model: role?.model?.trim() || (settings?.provider === 'codex' ? settings.model || '' : ''),
      reasoningEffort: role?.effort?.trim() || settings?.reasoningEffort || '',
      serviceTier: tier
    };
  };
  return { plan: stage('plan'), do: stage('do'), review: stage('review') };
}

// Settings seed a new workflow only. Never treat the scheduler default or a
// historical run's identity as the operator's selection for this draft.
function workflowAccount(value?: RequirementWorkflow | null): string {
  const ref = value?.plan.accountRef;
  return value && ref?.startsWith('acct_') && REQUIREMENT_STAGES.every((stage) => value[stage].provider === 'codex' && value[stage].accountRef === ref) ? ref : '';
}

export function validateStageWorkflow(value: RequirementWorkflow | null | undefined, catalog: RequirementStageCatalog | null, unsupportedReason: string): string | undefined {
  if (!value) return undefined;
  if (unsupportedReason) return unsupportedReason;
  const accountRef = workflowAccount(value);
  if (!accountRef) return '请为三个阶段明确选择同一个本地 Codex 账号。';
  if (!catalog || catalog.provider !== 'codex' || catalog.accountRef !== accountRef) return '请先取得所选账号的有效原生模型目录。';
  for (const phase of REQUIREMENT_STAGES) {
    const spec = value[phase];
    const label = STAGE_NAME[phase];
    if (!spec?.name?.trim()) return `${label}：请填写 agent 名称。`;
    if (!spec.developerInstructions?.trim()) return `${label}：请填写 agent 指令。`;
    const model = catalog.models.find((item) => item.id === spec.model);
    if (!model) return `${label}：所选模型不在当前账号的原生目录中，请明确选择可用模型。`;
    if (!model.supportedEfforts?.includes(spec.reasoningEffort)) return `${label}：请明确选择该模型支持的 effort，不会自动降档。`;
    if (!catalog.serviceTiers.includes(spec.serviceTier)) return `${label}：请明确选择支持的服务模式。`;
  }
  return undefined;
}

interface Props {
  value?: RequirementWorkflow | null;
  original?: RequirementWorkflow | null;
  onChange?: (value: RequirementWorkflow | null) => void;
  settings?: Partial<RequirementSchedulerSettings>;
  unsupportedReason: string;
  onCatalog: (catalog: RequirementStageCatalog | null) => void;
  allowDisable?: boolean;
}

export default function RequirementStageConfig({ value, original, onChange, settings, unsupportedReason, onCatalog, allowDisable = true }: Props) {
  const [catalog, setCatalog] = useState<RequirementStageCatalog | null>(null);
  const [loading, setLoading] = useState(false);
  const [failure, setFailure] = useState('');
  const enabled = Boolean(value);
  const accountRef = workflowAccount(value);
  const accounts = useStageAccounts(enabled && !unsupportedReason, accountRef);
  const { selected } = accounts;
  const { target } = useDeviceOperationScope();

  useEffect(() => {
    let active = true;
    setCatalog(null); onCatalog(null); setFailure('');
    if (!selected) { setLoading(false); return; }
    setLoading(true);
    const controller = new AbortController();
    void requirementsAPI.stageCatalog(accountRef, target, controller.signal).then((next) => {
      if (!active) return;
      if (next.provider !== 'codex' || next.accountRef !== accountRef || !Array.isArray(next.models) || !Array.isArray(next.serviceTiers)) {
        setFailure('原生目录与所选账号不一致，已阻止保存。');
        return;
      }
      setCatalog(next); onCatalog(next);
    }).catch((error) => { if (active) setFailure(stageError(error).message); })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; controller.abort(); };
  }, [accountRef, onCatalog, selected, target]);

  function update(phase: RequirementStage, patch: Partial<StageAgentSpec>) {
    if (value) onChange?.({ ...value, [phase]: { ...value[phase], ...patch } });
  }

  function selectAccount(ref: string) {
    if (!value || ref === accountRef) return;
    setCatalog(null); onCatalog(null);
    const bind = (phase: RequirementStage) => ({ ...value[phase], provider: 'codex', accountRef: ref });
    onChange?.({ plan: bind('plan'), do: bind('do'), review: bind('review') });
  }

  function applyOrchestrationPreset() {
    if (!value || !catalog || settings?.orchestration?.mode !== 'custom') return;
    const profile = settings.orchestration.profiles?.[settings.orchestration.driveMode || 'aih_server'];
    if (!profile) return;
    const pickRole = (phase: RequirementStage) => {
      if (phase === 'plan') return profile.agents.planner?.enabled ? profile.agents.planner : undefined;
      if (phase === 'review') return profile.agents.reviewer?.enabled ? profile.agents.reviewer : undefined;
      if (profile.agents.executor?.enabled) return profile.agents.executor;
      return profile.agents.orchestrator?.enabled ? profile.agents.orchestrator : undefined;
    };
    const next = { ...value };
    let applied = 0;
    for (const phase of REQUIREMENT_STAGES) {
      const role = pickRole(phase);
      if (!role) continue;
      const matched = catalog.models.find((item) => item.id === role.model);
      if (!matched) continue;
      const effort = matched.supportedEfforts?.includes(role.effort) ? role.effort : next[phase].reasoningEffort;
      const tier = profile.scheduler.speed === 'fast' && catalog.serviceTiers.includes('fast') ? 'fast' : (catalog.serviceTiers.includes('default') ? 'default' : next[phase].serviceTier);
      next[phase] = {
        ...next[phase],
        model: matched.id,
        reasoningEffort: effort,
        serviceTier: tier,
        ...(role.instructions?.trim() ? { developerInstructions: role.instructions.trim() } : {})
      };
      applied++;
    }
    onChange?.(next);
    if (applied > 0) message.success(`已按调度编排填充 ${applied} 个阶段`);
    else message.info('编排中的模型不在当前账号原生目录内，未覆盖原配置');
  }

  const invalid = validateStageWorkflow(value, catalog, unsupportedReason);
  const canFillFromOrch = Boolean(enabled && catalog && settings?.orchestration?.mode === 'custom');
  return <section className={styles.configuration} aria-label="Plan Do Review 阶段配置">
    <div className={styles.heading}>
      <div><strong>分阶段 Agent 与模型</strong><p>每个阶段使用独立会话，分别保存配置和执行结果。</p></div>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        {canFillFromOrch ? <Button size="small" onClick={applyOrchestrationPreset}>按调度编排填充</Button> : null}
        {allowDisable ? <Switch aria-label="启用 Plan Do Review 阶段流程" checked={enabled} onChange={(checked) => onChange?.(checked ? createStageWorkflow(settings) : null)} /> : <Tag>仅用于新修订</Tag>}
      </div>
    </div>
    {!enabled ? <p className={styles.muted}>未启用阶段流程。现有执行、需求优化和人工 Review 保留原有记录，不补记模型阶段。</p> : <>
      {!unsupportedReason ? <RequirementStageAccount accounts={accounts} previousRef={workflowAccount(original)} onSelect={selectAccount}
        onRefresh={() => { setCatalog(null); onCatalog(null); accounts.refresh(); }} /> : null}
      {original && !workflowAccount(original) ? <p className={styles.muted}>原配置未绑定统一账号。选择后会同时替换三个阶段的账号。</p> : null}
      <p className={styles.muted}>三个阶段共用所选账号，不更改调度器或历史会话。换号后保留模型、Effort 和服务模式，请核对描述与指令中的旧账号限制。Plan / Review 请求只读，实际权限和 Fast 以原生回执为准。</p>
      {loading || catalog ? <span className={styles.muted}>{catalog ? `来源：${catalog.source}` : '读取原生模型目录…'}</span> : null}
      {unsupportedReason || failure ? <div role="alert" className={styles.error}>{unsupportedReason || failure}</div> : null}
      <div className={styles.configStages}>{REQUIREMENT_STAGES.map((phase) => {
        const spec = value![phase];
        const model = catalog?.models.find((item) => item.id === spec.model);
        return <section key={phase} className={styles.configStage} aria-label={STAGE_NAME[phase]}>
          <div className={styles.heading}><h4>{STAGE_NAME[phase]}</h4><Tag>{phase === 'do' ? '项目实施' : '独立会话 · 请求只读'}</Tag></div>
          <label className={styles.field}><span>Agent 名称</span><Input aria-label={`${phase} agent 名称`} value={spec.name} maxLength={80} onChange={(event) => update(phase, { name: event.target.value })} /></label>
          <div className={styles.configRow}>
            <label className={styles.field}><span>模型</span><Select aria-label={`${phase} 模型`} showSearch optionFilterProp="label" value={spec.model || undefined} placeholder="明确选择模型" loading={loading} disabled={!catalog || loading} options={catalog?.models.map((item) => ({ label: item.label && item.label !== item.id ? `${item.label} · ${item.id}` : item.id, value: item.id })) || []} onChange={(modelId) => {
              const selected = catalog?.models.find((item) => item.id === modelId);
              update(phase, { model: modelId, reasoningEffort: selected?.supportedEfforts?.includes(spec.reasoningEffort) ? spec.reasoningEffort : '' });
            }} /></label>
            <label className={styles.field}><span>Effort</span><Select aria-label={`${phase} effort`} value={spec.reasoningEffort || undefined} placeholder="明确选择" disabled={!model || loading} options={model?.supportedEfforts?.map((effort) => ({ label: effort, value: effort })) || []} onChange={(reasoningEffort) => update(phase, { reasoningEffort })} /></label>
            <label className={styles.field}><span>服务模式</span><Select aria-label={`${phase} 服务模式`} value={spec.serviceTier || undefined} placeholder="明确选择" disabled={!catalog || loading} options={catalog?.serviceTiers.map((tier) => ({ label: tier === 'fast' ? 'Fast · 请求快速模式' : tier === 'default' ? '标准模式' : tier, value: tier })) || []} onChange={(serviceTier) => update(phase, { serviceTier })} /></label>
          </div>
          <label className={styles.field}><span>Agent 指令</span><Input.TextArea aria-label={`${phase} agent 指令`} rows={3} value={spec.developerInstructions || ''} onChange={(event) => update(phase, { developerInstructions: event.target.value })} /></label>
        </section>;
      })}</div>
      {!accounts.loading && !accounts.problem && !loading && invalid && !unsupportedReason && !failure ? <p role="status" className={styles.validation}>{invalid}</p> : null}
      <p className={styles.muted}>启动后配置冻结。需要改变方向时，先暂停当前阶段，再保存指导并重新规划；此前运行记录保留。</p>
    </>}
  </section>;
}

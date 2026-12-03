import { useEffect, useState } from 'react';
import { Button, Input, Select, Space, Switch, Tag } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { accountsAPI } from '@/services/api';
import { requirementsAPI, type RequirementSchedulerSettings } from './requirements-api';
import { REQUIREMENT_STAGES, STAGE_NAME, stageError, type RequirementStage, type RequirementStageCatalog, type RequirementWorkflow, type StageAgentSpec } from './requirement-stage-types';
import styles from './requirement-stages.module.css';

const DEFAULT_INSTRUCTIONS: Record<RequirementStage, string> = {
  plan: '阅读需求与项目现状，明确范围、依赖、实施步骤和可执行的验收标准；发现信息不足时说明阻塞点。',
  do: '按已确认计划实施需求，逐步记录真实改动与验证结果；遇到偏差时说明原因，不把未运行的验证写成通过。',
  review: '独立审查本轮固定候选版本，核对需求、差异、验证证据和遗留风险；明确给出通过或需要修改的结论。'
};

export function createStageWorkflow(settings?: Partial<RequirementSchedulerSettings>): RequirementWorkflow {
  const stage = (phase: RequirementStage): StageAgentSpec => ({
    name: phase === 'plan' ? 'Planner' : phase === 'do' ? 'Implementer' : 'Reviewer',
    developerInstructions: DEFAULT_INSTRUCTIONS[phase], provider: 'codex',
    accountRef: settings?.accountRef || '', model: settings?.provider === 'codex' ? settings.model || '' : '',
    reasoningEffort: settings?.reasoningEffort || '', serviceTier: settings?.serviceTier || ''
  });
  return { plan: stage('plan'), do: stage('do'), review: stage('review') };
}

export function validateStageWorkflow(value: RequirementWorkflow | null | undefined, catalog: RequirementStageCatalog | null, accountRef: string, unsupportedReason: string): string | undefined {
  if (!value) return undefined;
  if (unsupportedReason) return unsupportedReason;
  if (!accountRef) return '请先在调度器中明确绑定本地 Codex 账号，不能使用自动选号。';
  if (!catalog || catalog.provider !== 'codex' || catalog.accountRef !== accountRef) return '尚未取得固定账号的有效原生模型目录，请刷新目录后保存。';
  for (const phase of REQUIREMENT_STAGES) {
    const spec = value[phase];
    const label = STAGE_NAME[phase];
    if (!spec?.name?.trim()) return `${label}：请填写 agent 名称。`;
    if (!spec.developerInstructions?.trim()) return `${label}：请填写 agent 指令。`;
    if (spec.provider !== 'codex' || spec.accountRef !== accountRef) return `${label}：必须使用当前绑定的本地 Codex 账号。`;
    const model = catalog.models.find((item) => item.id === spec.model);
    if (!model) return `${label}：所选模型不在当前账号的原生目录中，请明确选择可用模型。`;
    if (!model.supportedEfforts.includes(spec.reasoningEffort)) return `${label}：请明确选择该模型支持的 effort，不会自动降档。`;
    if (!catalog.serviceTiers.includes(spec.serviceTier)) return `${label}：请明确选择支持的服务模式。`;
  }
  return undefined;
}

interface Props {
  value?: RequirementWorkflow | null;
  onChange?: (value: RequirementWorkflow | null) => void;
  settings?: Partial<RequirementSchedulerSettings>;
  unsupportedReason: string;
  onCatalog: (catalog: RequirementStageCatalog | null) => void;
  allowDisable?: boolean;
}

export default function RequirementStageConfig({ value, onChange, settings, unsupportedReason, onCatalog, allowDisable = true }: Props) {
  const [catalog, setCatalog] = useState<RequirementStageCatalog | null>(null);
  const [loading, setLoading] = useState(false);
  const [failure, setFailure] = useState('');
  const [accountLabel, setAccountLabel] = useState('固定账号');
  const [reload, setReload] = useState(0);
  const enabled = Boolean(value);
  const accountRef = settings?.accountRef || '';

  useEffect(() => {
    let active = true;
    setCatalog(null); onCatalog(null); setFailure(''); setAccountLabel('固定账号');
    if (!enabled || !accountRef || unsupportedReason) { setLoading(false); return () => { active = false; }; }
    setLoading(true);
    void Promise.allSettled([requirementsAPI.stageCatalog(accountRef), accountsAPI.list()]).then(([models, accounts]) => {
      if (!active) return;
      if (models.status === 'fulfilled') {
        const next = models.value;
        if (next.provider !== 'codex' || next.accountRef !== accountRef || !Array.isArray(next.models) || !Array.isArray(next.serviceTiers)) {
          setFailure('目录回执与固定账号不一致，已阻止保存。');
        } else { setCatalog(next); onCatalog(next); }
      } else setFailure(stageError(models.reason).message);
      if (accounts.status === 'fulfilled') {
        const account = accounts.value.accounts?.find((item) => item.accountRef === accountRef) as { label?: string; displayName?: string; email?: string } | undefined;
        setAccountLabel(account?.label || account?.displayName || account?.email || '固定账号');
      }
      setLoading(false);
    });
    return () => { active = false; };
  }, [accountRef, enabled, onCatalog, reload, unsupportedReason]);

  function update(phase: RequirementStage, patch: Partial<StageAgentSpec>) {
    if (value) onChange?.({ ...value, [phase]: { ...value[phase], ...patch } });
  }

  const invalid = enabled ? validateStageWorkflow(value, catalog, accountRef, unsupportedReason) : undefined;
  return <section className={styles.configuration} aria-label="Plan Do Review 阶段配置">
    <div className={styles.heading}>
      <div><strong>分阶段 Agent 与模型</strong><p>每个阶段使用独立会话，分别保存配置和执行结果。</p></div>
      {allowDisable ? <Switch aria-label="启用 Plan Do Review 阶段流程" checked={enabled} onChange={(checked) => onChange?.(checked ? createStageWorkflow(settings) : null)} /> : <Tag>仅用于新修订</Tag>}
    </div>
    {!enabled ? <p className={styles.muted}>未启用阶段流程。现有执行、需求优化和人工 Review 保留原有记录，不补记模型阶段。</p> : <>
      <div className={styles.accountLine}><Tag>本地 native Codex</Tag><strong>{accountLabel}</strong><code>{accountRef || '尚未绑定账号'}</code></div>
      <p className={styles.muted}>三个阶段固定使用此账号，不自动切号或改选模型。Plan / Review 须使用运行时只读策略；实际权限和 Fast 是否生效，以原生回执为准。</p>
      <Space wrap><Button size="small" icon={<ReloadOutlined />} loading={loading} disabled={!accountRef || Boolean(unsupportedReason)} onClick={() => setReload((count) => count + 1)}>刷新原生模型目录</Button><span className={styles.muted}>{loading ? '读取账号模型与 effort…' : catalog ? `来源：${catalog.source}` : '尚无有效目录'}</span></Space>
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
              update(phase, { model: modelId, reasoningEffort: selected?.supportedEfforts.includes(spec.reasoningEffort) ? spec.reasoningEffort : '' });
            }} /></label>
            <label className={styles.field}><span>Effort</span><Select aria-label={`${phase} effort`} value={spec.reasoningEffort || undefined} placeholder="明确选择" disabled={!model || loading} options={model?.supportedEfforts.map((effort) => ({ label: effort, value: effort })) || []} onChange={(reasoningEffort) => update(phase, { reasoningEffort })} /></label>
            <label className={styles.field}><span>服务模式</span><Select aria-label={`${phase} 服务模式`} value={spec.serviceTier || undefined} placeholder="明确选择" disabled={!catalog || loading} options={catalog?.serviceTiers.map((tier) => ({ label: tier === 'fast' ? 'Fast · 请求快速模式' : tier === 'default' ? '标准模式' : tier, value: tier })) || []} onChange={(serviceTier) => update(phase, { serviceTier })} /></label>
          </div>
          <label className={styles.field}><span>Agent 指令</span><Input.TextArea aria-label={`${phase} agent 指令`} rows={3} value={spec.developerInstructions || ''} onChange={(event) => update(phase, { developerInstructions: event.target.value })} /></label>
        </section>;
      })}</div>
      {!loading && invalid && !unsupportedReason && !failure ? <p role="status" className={styles.validation}>{invalid}</p> : null}
      <p className={styles.muted}>启动后配置冻结。需要改变方向时，先暂停当前阶段，再保存指导并重新规划；此前运行记录保留。</p>
    </>}
  </section>;
}

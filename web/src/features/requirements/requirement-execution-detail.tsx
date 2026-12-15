import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { useRef, useState } from 'react';
import { CheckCircleOutlined, EditOutlined, LinkOutlined, ReloadOutlined } from '@ant-design/icons';
import { Button, Form, Input, Modal, Select, Space, Tag, message } from 'antd';
import { requirementsAPI, type Requirement, type RequirementInterventionType, type RequirementStep } from './requirements-api';
import styles from './requirement-execution.module.css';
import { needsHistoricalReview } from './requirement-dependencies';
import RequirementTimeline from './requirement-timeline';
import { outcomePending } from './requirement-stage-types';

const STEP_LABEL: Record<RequirementStep['status'], string> = { pending: '待执行', running: '执行中', done: '已完成', blocked: '受阻' };
const STEP_TONE: Record<RequirementStep['status'], string> = { pending: 'default', running: 'processing', done: 'success', blocked: 'error' };

// A resumed Do can retain unfinished steps that have not reported in this turn.
// Completed contributions intentionally have no reportStageRunId.
function currentDoReport(requirement: Requirement, step: RequirementStep) {
  return requirement.activeStage === 'do' && requirement.activeStageStatus === 'running'
    && requirement.status === 'running' && Boolean(step.reportStageRunId) && step.reportStageRunId === requirement.activeStageRunId;
}

function earlierReport(requirement: Requirement, step: RequirementStep) {
  return Boolean(requirement.workflow && step.status !== 'done' && step.reportStageRunId
    && requirement.activeStageRunId && step.reportStageRunId !== requirement.activeStageRunId);
}

export function stepStatusTag(requirement: Requirement, step: RequirementStep) {
  const { status } = step;
  if (status === 'running' && outcomePending(requirement)) return <Tag color="orange">结果待核对</Tag>;
  if (earlierReport(requirement, step)) {
    if (status === 'running') return <Tag>此前进展</Tag>;
    if (status === 'blocked') return <Tag color="orange">此前受阻</Tag>;
  }
  if (status === 'running') {
    if (requirement.status !== 'running') return <Tag>未确认完成</Tag>;
    if (requirement.workflow && !currentDoReport(requirement, step)) return <Tag>进展待核对</Tag>;
  }
  return <Tag color={STEP_TONE[status]}>{STEP_LABEL[status]}</Tag>;
}

function PreviousSteps({ steps }: { steps: RequirementStep[] }) {
  return <details className={styles.previousSteps}>
    <summary>查看纠偏前的步骤与结果</summary>
    <ol>{steps.map((step, index) => (
      <li key={step.id || index}>
        <strong>{(step.index ?? index) + 1}. {step.text}</strong>{' '}
        {step.status === 'running' ? <Tag>当时执行中</Tag> : <Tag color={STEP_TONE[step.status]}>{STEP_LABEL[step.status]}</Tag>}
        {step.outputSummary ? <p>{step.outputSummary}</p> : null}
        {step.blockedReason ? <p>阻塞：{step.blockedReason}</p> : null}
      </li>
    ))}</ol>
  </details>;
}

const INTERVENTION_LABEL: Record<RequirementInterventionType, string> = { clarify: '补充说明', correct: '执行纠偏', rework: 'Review 返工' };
const EDITABLE_STATES = ['paused', 'waiting', 'review', 'completed', 'blocked'];
const STAGE_CONTEXT: Partial<Record<Requirement['status'], [string, string]>> = {
  idea: ['需求尚待确认', '完善目标与验收标准，确认后进入排期'],
  ready: ['等待调度', '前置需求保存验收快照后，由调度器分配执行'],
  queued: ['任务已领取', '等待执行会话报告当前步骤'],
  running: ['正在执行', '等待执行器报告下一步'],
  waiting: ['等待补充输入', '补充说明后继续原会话'],
  paused: ['执行已暂停', '检查已完成结果，补充或纠偏后点击继续'],
  completed: ['执行结束，等待 Review', '检查步骤输出、实际改动与验证结果'],
  review: ['正在 Review', '检查差异和验证结果；通过后保存验收快照，发现问题则退回返工'],
  blocked: ['执行受阻', '检查阻塞原因，补充指导或纠偏后继续'],
  done: ['已验收快照', '查看源码分支交付计划；远程推送与部署由后续发布步骤完成'],
  archived: ['需求已归档', '在历史记录中查看执行和验收凭证']
};

function interventionRequestId(): string {
  if (typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  return 'intervention-' + Array.from(crypto.getRandomValues(new Uint8Array(16)), (value) => value.toString(16).padStart(2, '0')).join('');
}

function formatTime(value?: number): string {
  return value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '—';
}
export function canEditPlannedSteps(requirement: Requirement): boolean {
  return !requirement.workflow && !requirement.sessionId && !requirement.activeStageRunId && ['idea', 'ready'].includes(requirement.status);
}
export function missingExecutionEvidence(requirement: Requirement): number {
  return (requirement.steps || []).filter((step) => step.status !== 'done' || !step.outputSummary?.trim()).length;
}
export function hasExecutionEvidence(requirement: Requirement): boolean {
  return Boolean(requirement.sessionId && requirement.turnId && requirement.steps?.length && !missingExecutionEvidence(requirement));
}
// Keep the last recorded position for editing a legacy plan. It is not proof
// that a step is still executing after a pause, correction or acceptance.
function recordedStepIndex(requirement: Requirement): number {
  const index = requirement.currentStepIndex;
  const steps = requirement.steps || [];
  if (typeof index === 'number' && index >= 0 && index < steps.length) return index;
  return steps.findIndex((step) => step.status === 'running' || step.status === 'blocked');
}

export function executionStepIndex(requirement: Requirement): number {
  if (requirement.status !== 'running') return -1;
  // A new stage can inherit the previous cursor. It is not a live step report.
  const index = requirement.workflow ? requirement.currentStepIndex : recordedStepIndex(requirement);
  if (typeof index !== 'number') return -1;
  const step = requirement.steps?.[index];
  if (step?.status !== 'running' || (requirement.workflow && !currentDoReport(requirement, step))) return -1;
  return index;
}
function stepDuration(step: RequirementStep): string {
  if (!step.startedAt) return '尚未开始';
  if (!step.completedAt) return '开始于 ' + formatTime(step.startedAt);
  const seconds = Math.max(0, Math.round((step.completedAt - step.startedAt) / 1000));
  return seconds < 60 ? seconds + ' 秒' : Math.floor(seconds / 60) + ' 分 ' + seconds % 60 + ' 秒';
}

function InterventionMessage({ content }: { content: string }) {
  const characters = Array.from(content || '');
  if (characters.length <= 300) return <p>{content}</p>;
  return <>
    <p className={styles.interventionPreview}>{characters.slice(0, 300).join('')}…</p>
    <details className={styles.interventionMessage}>
      <summary>展开完整补充 · {characters.length} 字</summary>
      <pre className={styles.interventionFull} tabIndex={0}>{content}</pre>
    </details>
  </>;
}

interface Props {
  device: WebUiTransportTarget;
  requirement: Requirement;
  onChanged: (requirement: Requirement) => Promise<void>;
  onToggleStep: (index: number) => void;
}

export default function RequirementExecutionDetail({ device, requirement, onChanged, onToggleStep }: Props) {
  const { isCurrent } = useDeviceOperationScope(device);
  const [draft, setDraft] = useState<Requirement | null>(null);
  const stale = draft && (draft.id !== requirement.id || draft.updatedAt !== requirement.updatedAt);
  const [saving, setSaving] = useState(false);
  const requestRef = useRef<{ payload: string; id: string } | null>(null);
  const [form] = Form.useForm<{ type: RequirementInterventionType; message: string; targetStepIndex: number }>();
  const interventionType = Form.useWatch('type', form);
  const steps = requirement.steps || [];
  const activeIndex = executionStepIndex(requirement);
  const canIntervene = !requirement.workflow && (EDITABLE_STATES.includes(requirement.status) || (Boolean(requirement.sessionId) && ['idea', 'ready'].includes(requirement.status)));
  const held = outcomePending(requirement);
  const stageContext = held ? ['执行结果待核对', '请核对原 Work 会话及实际变更'] : needsHistoricalReview(requirement) ? ['历史记录尚待复核', '创建后续复核需求，重新检查改动与验证证据'] : STAGE_CONTEXT[requirement.status] || ['等待执行报告', '等待执行计划'];
  const nextStep = steps.find((step) => step.status === 'pending');
  function openIntervention(type: RequirementInterventionType, index = recordedStepIndex(requirement)) {
    requestRef.current = null;
    form.setFieldsValue({ type, targetStepIndex: type !== 'clarify' && index < 0 && steps.length ? 0 : index, message: '' });
    setDraft(requirement);
  }
  async function submitIntervention() {
    if (saving || !canIntervene || !draft || stale || !isCurrent()) return;
    try {
      setSaving(true);
      const values = await form.validateFields();
      if (!isCurrent()) return;
      const payload = JSON.stringify(values);
      const requestId = requestRef.current?.payload === payload ? requestRef.current.id : interventionRequestId();
      requestRef.current = { payload, id: requestId };
      const updated = await requirementsAPI.intervene(draft, { ...values, requestId }, device);
      if (!isCurrent()) return;
      await onChanged(updated);
      if (!isCurrent()) return;
      setDraft(null);
      message.success(values.type === 'clarify' ? '说明已保存，继续执行时会带入上下文' : '纠偏已记录，指定步骤及后续步骤需重新验收');
    } catch (error) {
      if (isCurrent() && error instanceof Error) message.error(error.message);
    } finally { setSaving(false); }
  }

  return (
    <div className={styles.execution}>
      {!requirement.workflow || requirement.activeStage === 'do' ? <section className={styles.current}>
        <div className={styles.sectionHead}><h3>{activeIndex < 0 ? '实施进度' : '当前执行'}</h3><Space size={6}><Tag>修订 {requirement.executionRevision || 1}</Tag>{requirement.sessionId && requirement.workspaceKind !== 'connector' ? <Button type="link" size="small" icon={<LinkOutlined />} href={`/ui/work?sessionId=${encodeURIComponent(requirement.sessionId)}&projectPath=${encodeURIComponent(requirement.workspacePath)}`}>在 Work 打开</Button> : null}</Space></div>
        <strong>{activeIndex >= 0 ? '步骤 ' + (activeIndex + 1) + '：' + steps[activeIndex].text : stageContext[0]}</strong>
        <p>{requirement.currentAction || requirement.progressNote || '尚无执行进展'}</p>
        <div className={styles.nextAction}><span>下一步</span><p>{requirement.nextAction || (['running', 'queued', 'ready'].includes(requirement.status) ? nextStep?.text : undefined) || stageContext[1]}</p></div>
        {canIntervene ? <Space wrap>
          <Button icon={<EditOutlined />} onClick={() => openIntervention('clarify')}>补充说明</Button>
          <Button icon={<ReloadOutlined />} onClick={() => openIntervention(requirement.status === 'review' || requirement.status === 'completed' ? 'rework' : 'correct')}>{requirement.status === 'review' || requirement.status === 'completed' ? '退回返工' : '从指定步骤纠偏'}</Button>
        </Space> : held ? null : requirement.workflow ? <small>补充、暂停和纠偏请使用上方当前阶段的控制。</small> : ['running', 'queued'].includes(requirement.status) ? <small>先暂停执行，即可补充说明或从指定步骤调整方向。</small> : null}
      </section> : null}

      <section>
        <div className={styles.sectionHead}><h3>{requirement.workflow ? 'Do 实施步骤' : '执行步骤'}</h3><span>{steps.filter((step) => step.status === 'done').length} / {steps.length} 已完成</span></div>
        {steps.length ? <ol className={styles.steps}>{steps.map((step, index) => (
          <li key={step.id || index} data-current={index === activeIndex} data-status={step.status}>
            <div className={styles.stepHead}><span className={styles.stepNumber}>{index + 1}</span><strong>{step.text}</strong>{stepStatusTag(requirement, step)}</div>
            <div className={styles.stepTime}>{stepDuration(step)}{step.completedAt ? ' · 完成于 ' + formatTime(step.completedAt) : ''}</div>
            {step.inputSummary ? <div className={styles.stepEvidence}><span>输入 / 约束</span><p>{step.inputSummary}</p></div> : null}
            {step.outputSummary ? <div className={styles.stepEvidence}><span>{step.status === 'done' ? '执行结果' : earlierReport(requirement, step) ? '此前进展' : '步骤进展'}</span><p>{step.outputSummary}</p></div> : null}
            {step.blockedReason ? <div className={styles.stepEvidence} data-error><span>{earlierReport(requirement, step) ? '此前阻塞原因' : '阻塞原因'}</span><p>{step.blockedReason}</p></div> : null}
            <Space size={6} wrap>
              {canIntervene ? <Button size="small" type="text" icon={<EditOutlined />} onClick={() => openIntervention(requirement.status === 'review' ? 'rework' : 'correct', index)}>从此步骤纠偏</Button> : null}
              {canEditPlannedSteps(requirement) ? <Button size="small" icon={<CheckCircleOutlined />} onClick={() => onToggleStep(index)}>{step.status === 'done' ? '标记待办' : '标记完成'}</Button> : null}
            </Space>
          </li>
        ))}</ol> : <p className={styles.muted}>还没有步骤。先拆解需求，再进入执行。</p>}
      </section>

      {requirement.interventions?.length ? <section aria-label="补充与纠偏记录">
        <h3>补充与纠偏记录</h3>
        <ol className={styles.interventions}>{requirement.interventions.map((item, index) => (
          <li key={item.id || index}>
            <div className={styles.sectionHead}><Tag color={item.type === 'clarify' ? 'blue' : 'orange'}>{requirement.workflow && item.type === 'rework' ? '阶段纠偏' : INTERVENTION_LABEL[item.type]}</Tag><span>{formatTime(item.createdAt || item.at)}</span></div>
            <strong>{item.targetStepIndex >= 0 ? (item.type === 'clarify' ? '补充步骤 ' + (item.targetStepIndex + 1) + ' 的上下文' : '从步骤 ' + (item.targetStepIndex + 1) + ' 起调整') : '补充整个需求的上下文'}</strong>
            <InterventionMessage content={item.message} />
            <small>版本 {item.fromRevision || 1} → {item.toRevision || item.revision || 1} · {item.status === 'applied' ? '已送入执行轮次' : '等待执行轮次接收'}</small>
            {item.previousSteps?.length ? <PreviousSteps steps={item.previousSteps} /> : null}
          </li>
        ))}</ol>
      </section> : null}

      <RequirementTimeline device={device} key={requirement.id} requirement={requirement} />

      <Modal open={Boolean(draft)} title="补充需求与执行纠偏" onCancel={() => { if (!saving) setDraft(null); }} okButtonProps={{ disabled: Boolean(stale) || !canIntervene }} onOk={() => void submitIntervention()} confirmLoading={saving} okText="保存指导" width={640} destroyOnClose>
        {stale ? <p role="status">需求已变化，请复制未保存的指导后重新打开核对。</p> : null}
        <Form form={form} layout="vertical">
          <Form.Item name="type" label="处理方式" rules={[{ required: true }]}><Select onChange={(type) => { if (type !== 'clarify' && form.getFieldValue('targetStepIndex') < 0 && steps.length) form.setFieldValue('targetStepIndex', 0); }} options={[{ label: '补充说明 · 保留已完成步骤', value: 'clarify' }, { label: '执行纠偏 · 从指定步骤重新推进', value: 'correct' }, { label: 'Review 返工 · 保留前序验收，重做后续', value: 'rework' }]} /></Form.Item>
          <Form.Item name="targetStepIndex" label="影响范围" rules={[{ required: true }]}><Select options={[...(interventionType === 'clarify' || !steps.length ? [{ label: steps.length ? '整个需求的上下文' : '尚未拆解步骤，重新确认整个需求', value: -1 }] : []), ...steps.map((step, index) => ({ label: '步骤 ' + (index + 1) + ' · ' + step.text, value: index }))]} /></Form.Item>
          <Form.Item name="message" label="补充内容 / 纠偏要求" rules={[{ required: true, whitespace: true, message: '请说明保留哪些结果、哪里不正确、下一步应如何推进' }]}><Input.TextArea rows={6} placeholder="例如：步骤 1 的认证方案保留。步骤 2 不再使用第三方控制平面；请改为自研设备注册，并从步骤 2 重新验证后续流程。" /></Form.Item>
          <p className={styles.muted}>记录会保留到时间线；保存不会自动继续。确认内容后，点击“继续”让原会话按最新指导推进。</p>
        </Form>
      </Modal>
    </div>
  );
}

import { useRef, useState } from 'react';
import { Button, Input, Modal, Select, Space, message } from 'antd';
import { PauseCircleOutlined, PlayCircleOutlined, ReloadOutlined, StopOutlined } from '@ant-design/icons';
import { requirementsAPI, type Requirement, type RequirementStep } from './requirements-api';
import { STAGE_NAME, STAGE_STATUS, stageError, stageRequestId, stageTime, type RequirementStage, type RequirementStageCatalog, type RequirementStageRun, type RequirementWorkflow, type StageAgentSpec } from './requirement-stage-types';
import RequirementStageConfig, { validateStageWorkflow } from './requirement-stage-config';
import styles from './requirement-stages.module.css';

interface Props {
  requirement: Requirement;
  run: RequirementStageRun;
  onChanged: (requirement: Requirement) => Promise<void>;
  onRefresh: () => Promise<void>;
}
interface DialogTarget {
  action: 'resume' | 'replan';
  id: string;
  revision: number;
  stage: RequirementStage;
  steps: RequirementStep[];
  workflow?: RequirementWorkflow;
  account: StageAgentSpec;
}

function completePrefix(steps: RequirementStep[]): number {
  const firstIncomplete = steps.findIndex((step) => step.status !== 'done' || !step.outputSummary?.trim() || (step.completedAt || 0) <= 0);
  return firstIncomplete < 0 ? steps.length : firstIncomplete;
}

export default function RequirementStageControls({ requirement, run, onChanged, onRefresh }: Props) {
  const [busy, setBusy] = useState('');
  const [failure, setFailure] = useState('');
  const [instruction, setInstruction] = useState('');
  const [targetStepIndex, setTargetStepIndex] = useState<number | undefined>();
  const [dialogTarget, setDialogTarget] = useState<DialogTarget | null>(null);
  const [nextWorkflow, setNextWorkflow] = useState<RequirementWorkflow | null>(null);
  const [nextCatalog, setNextCatalog] = useState<RequirementStageCatalog | null>(null);
  const requestRef = useRef<{ key: string; id: string } | null>(null);
  const active = requirement.activeStageRunId === run.id && (requirement.executionRevision || 1) === run.revision;
  const editable = active && !['done', 'archived'].includes(requirement.status);
  const canPause = editable && ['queued', 'running'].includes(run.status);
  const canResume = editable && run.status === 'paused';
  const canCancel = editable && ['queued', 'running', 'paused'].includes(run.status);
  const candidate = requirement.reviewSnapshot;
  const canRetryReview = editable && run.stage === 'review' && ['blocked', 'failed'].includes(run.status)
    && !run.verdict && candidate?.revision === run.revision && Boolean(candidate?.commitSha) && candidate?.commitSha === run.candidateSha;
  const canReplan = editable && (['paused', 'blocked', 'failed', 'cancelled'].includes(run.status) || (run.stage === 'review' && run.status === 'completed'));
  const prefixLength = completePrefix(dialogTarget?.steps || []);
  const staleTarget = Boolean(dialogTarget && (dialogTarget.id !== requirement.activeStageRunId || dialogTarget.revision !== (requirement.executionRevision || 1)));
  const isReplan = dialogTarget?.action === 'replan';
  const targetAllowed = targetStepIndex != null && Number.isInteger(targetStepIndex) && targetStepIndex >= 0
    && targetStepIndex < Math.max(1, dialogTarget?.steps.length || 0) && targetStepIndex <= prefixLength;
  const workflowChanged = Boolean(nextWorkflow && JSON.stringify(nextWorkflow) !== JSON.stringify(dialogTarget?.workflow));
  const workflowProblem = isReplan
    ? nextWorkflow ? validateStageWorkflow(nextWorkflow, nextCatalog, dialogTarget?.account.accountRef || '', '') : '当前阶段配置缺失，无法创建下一修订。'
    : undefined;

  function requestFor(action: string, target: { id: string; revision: number }, fields: Record<string, unknown> = {}): string {
    const key = JSON.stringify({ requirementId: requirement.id, runId: target.id, revision: target.revision, action, ...fields });
    if (requestRef.current?.key !== key) requestRef.current = { key, id: stageRequestId() };
    return requestRef.current.id;
  }

  async function control(action: 'pause' | 'cancel' | 'retry-review') {
    if (busy || !editable || (action === 'retry-review' && !canRetryReview)) return;
    const target = { id: run.id, revision: run.revision };
    setBusy(action); setFailure('');
    try {
      const result = action === 'retry-review'
        ? await requirementsAPI.retryReview(requirement.id, target.id, {
          expectedRevision: target.revision, expectedSnapshotSha: run.candidateSha!,
          requestId: requestFor(action, target, { expectedSnapshotSha: run.candidateSha })
        })
        : await requirementsAPI.controlStage(requirement.id, target.id, action, {
          expectedRevision: target.revision, requestId: requestFor(action, target)
        });
      await onChanged(result.requirement); await onRefresh();
      requestRef.current = null;
      if (action === 'retry-review') {
        message.info('固定候选的独立审核状态为“' + (STAGE_STATUS[result.run.status] || result.run.status) + '”');
      } else if (result.run.status === (action === 'pause' ? 'paused' : 'cancelled')) {
        message.success(action === 'pause' ? '此阶段已暂停' : '此阶段已取消，后续阶段不会自动启动');
      } else {
        message.info((action === 'pause' ? '暂停' : '取消') + '请求后，当前状态为“' + (STAGE_STATUS[result.run.status] || result.run.status) + '”，请查看阶段结果与原因。');
      }
    } catch (error) {
      const details = stageError(error);
      setFailure(details.message + (details.status === 409 ? ' 当前阶段已变化；未改控其他会话，请刷新需求后重新选择操作。' : ''));
    } finally { setBusy(''); }
  }

  function openDialog(action: 'resume' | 'replan') {
    const steps = (requirement.steps || []).map((step) => ({ ...step }));
    const workflow = requirement.workflow ? {
      plan: { ...requirement.workflow.plan }, do: { ...requirement.workflow.do }, review: { ...requirement.workflow.review }
    } : undefined;
    requestRef.current = null;
    setFailure(''); setInstruction('');
    setTargetStepIndex(completePrefix(steps) > 0 ? undefined : 0);
    setNextWorkflow(workflow || null); setNextCatalog(null);
    setDialogTarget({ action, id: run.id, revision: run.revision, stage: run.stage, steps, workflow, account: { ...run.requested } });
  }

  async function submitDialog() {
    if (!dialogTarget || busy || staleTarget) return;
    if (isReplan && (!instruction.trim() || !targetAllowed || workflowProblem)) return;
    setBusy(dialogTarget.action); setFailure('');
    try {
      const text = instruction.trim();
      const changes = isReplan && workflowChanged && nextWorkflow ? { workflow: nextWorkflow } : {};
      const fields = isReplan ? { instruction: text, targetStepIndex, ...changes } : text ? { instruction: text } : {};
      const requestId = requestFor(dialogTarget.action, dialogTarget, fields);
      const result = isReplan
        ? await requirementsAPI.replanStage(requirement.id, dialogTarget.id, {
          expectedRevision: dialogTarget.revision, requestId, instruction: text, targetStepIndex: targetStepIndex!, ...changes
        })
        : await requirementsAPI.controlStage(requirement.id, dialogTarget.id, 'resume', {
          expectedRevision: dialogTarget.revision, requestId, ...(text ? { instruction: text } : {})
        });
      await onChanged(result.requirement); await onRefresh();
      setDialogTarget(null); setInstruction(''); requestRef.current = null;
      message.success(isReplan
        ? '指导与保留范围已保存，新修订状态：' + (STAGE_STATUS[result.run.status] || result.run.status)
        : text ? '已保存补充约束并请求继续原阶段；开始执行以新轮次记录为准' : '已请求继续原阶段会话；开始执行以新轮次记录为准');
    } catch (error) {
      const details = stageError(error);
      setFailure(details.message + (details.status === 409 ? ' 原阶段或修订已变化，输入已保留；不会自动改为控制新的阶段。' : ' 请求内容已保留；相同目标与内容重试会复用请求标识。'));
    } finally { setBusy(''); }
  }

  if (!editable && !dialogTarget) return null;
  const steps = dialogTarget?.steps || [];
  return <div className={styles.controls}>
    <Space wrap>
      {canPause ? <Button size="small" icon={<PauseCircleOutlined />} loading={busy === 'pause'} disabled={Boolean(busy)} onClick={() => void control('pause')}>暂停此阶段</Button> : null}
      {canResume ? <Button size="small" type="primary" icon={<PlayCircleOutlined />} disabled={Boolean(busy)} onClick={() => openDialog('resume')}>继续并补充约束</Button> : null}
      {canRetryReview ? <Button size="small" type="primary" icon={<ReloadOutlined />} loading={busy === 'retry-review'} disabled={Boolean(busy)} onClick={() => void control('retry-review')}>重新审核同一候选</Button> : null}
      {canReplan ? <Button size="small" icon={<ReloadOutlined />} disabled={Boolean(busy)} onClick={() => openDialog('replan')}>纠偏并重新规划</Button> : null}
      {canCancel ? <Button size="small" danger icon={<StopOutlined />} loading={busy === 'cancel'} disabled={Boolean(busy)} onClick={() => void control('cancel')}>取消此阶段</Button> : null}
    </Space>
    {canPause ? <p className={styles.muted}>先暂停，可补充约束后继续原阶段；需要改变实施方向时，可选择保留正确步骤的范围再纠偏。</p> : null}
    {run.status === 'cancelled' ? <p className={styles.muted}>已取消的运行不会继续；重新规划会创建新的修订与运行记录。</p> : null}
    {failure && !dialogTarget ? <div role="alert" className={styles.error}>{failure}<Button type="link" size="small" onClick={() => void onRefresh()}>刷新阶段记录</Button></div> : null}
    <Modal open={Boolean(dialogTarget)} title={(isReplan ? '保留正确结果并纠偏 · ' : '继续原阶段 · ') + STAGE_NAME[dialogTarget?.stage || run.stage]}
      onCancel={() => { if (!busy) setDialogTarget(null); }} onOk={() => void submitDialog()}
      okText={isReplan ? '保存范围与指导，重新规划' : '继续原阶段'} confirmLoading={busy === dialogTarget?.action}
      okButtonProps={{ disabled: Boolean(busy) || staleTarget || (isReplan && (!instruction.trim() || !targetAllowed || Boolean(workflowProblem))) }}
      closable={!busy} keyboard={!busy} maskClosable={!busy} width={isReplan ? 820 : 600} style={{ top: 24 }}
      styles={{ body: { maxHeight: 'calc(100dvh - 220px)', overflowY: 'auto' } }} destroyOnClose>
      <p>目标运行：<code className={styles.code}>{dialogTarget?.id}</code> · 修订 {dialogTarget?.revision}</p>
      {staleTarget ? <div role="alert" className={styles.error}>原目标运行已变化。输入保留在此窗口；请核对当前阶段，本窗口不会改控新的运行。</div> : null}
      {isReplan ? <>
        <label className={styles.field}><span>从哪一步开始重新推进</span><Select autoFocus aria-label="纠偏起始步骤" value={targetStepIndex} placeholder="明确选择保留范围" onChange={setTargetStepIndex}
          options={steps.length ? steps.map((step, index) => ({
            value: index, disabled: index > prefixLength,
            label: (index === 0 ? '全部重新推进 · ' : '保留前 ' + index + ' 步，从第 ' + (index + 1) + ' 步继续 · ') + step.text + (index > prefixLength ? '（前序证据不完整，不能保留）' : '')
          })) : [{ value: 0, label: '尚无实施步骤，重新规划全部需求' }]} /></label>
        {targetStepIndex != null && targetStepIndex > 0 ? <details className={styles.instructions} open>
          <summary>将保留前 {targetStepIndex} 步及其真实完成证据</summary>
          <ol>{steps.slice(0, targetStepIndex).map((step, index) => <li key={step.id || index}><strong>{index + 1}. {step.text}</strong><small className={styles.muted}> · {stageTime(step.completedAt)}</small><pre>{step.outputSummary}</pre></li>)}</ol>
        </details> : targetStepIndex === 0 && prefixLength > 0 ? <p className={styles.validation}>你选择了全部重新推进。已完成步骤保留在历史中，本轮将重新执行；如需保留正确结果，请选择后面的起始步骤。</p> : null}
        <p className={styles.muted}>仅完整完成、具有输出与完成时间的连续前缀可保留；服务端会再次核对。选定步骤及后续步骤重新执行和验收。</p>
      </> : <p className={styles.muted}>继续同一阶段的原会话。可补充本轮约束，留空则按已保存的指导继续；不会改写历史步骤与输出。</p>}
      <label className={styles.field}><span>{isReplan ? '发现的问题、保留的结果与新的验收要求' : '继续前补充约束（可选）'}</span><Input.TextArea aria-label={isReplan ? '阶段纠偏指导' : '继续阶段的补充约束'} autoFocus={!isReplan} rows={6} value={instruction} onChange={(event) => setInstruction(event.target.value)} placeholder={isReplan ? '说明哪些结果可以保留、哪里需要改变，以及新的验收要求。' : '例如：保留已完成接口；继续时先核对超时与重试边界，并记录真实测试结果。'} /></label>
      {isReplan ? <details className={styles.instructions}>
        <summary>下一修订的 Agent 与模型{workflowChanged ? ' · 已调整' : ' · 沿用当前配置，可修改'}</summary>
        <p className={styles.muted}>此处只修改下一修订。旧运行的配置、模型证据和结果保持不变；账号固定为当前明确绑定的账号。</p>
        <RequirementStageConfig value={nextWorkflow} onChange={(value) => { if (value) setNextWorkflow(value); }} settings={dialogTarget?.account}
          unsupportedReason="" onCatalog={setNextCatalog} allowDisable={false} />
      </details> : null}
      {isReplan && workflowProblem ? <p role="status" className={styles.validation}>新修订配置尚未通过校验：{workflowProblem} 请展开“下一修订的 Agent 与模型”处理。</p> : null}
      {isReplan ? <p className={styles.muted}>保存后增加修订并排队新 Plan。保留范围和指导会持久记录；旧阶段与 Review 保留历史，不作为新候选的审批凭证。</p> : null}
      {failure ? <div role="alert" className={styles.error}>{failure}</div> : null}
    </Modal>
  </div>;
}

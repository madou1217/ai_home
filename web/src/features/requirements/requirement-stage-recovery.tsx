import { useRef, useState } from 'react';
import { Checkbox, Input, Modal, message } from 'antd';
import Button from '@/components/ui/AppButton';
import { AuditOutlined } from '@ant-design/icons';
import { isPluginTargetCurrent } from '@/services/plugin-control-client';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { requirementsAPI, type Requirement } from './requirements-api';
import { recoverySummary, stageError, stageRequestId, type RequirementStageRun, type StageFailurePreview } from './requirement-stage-types';
import styles from './requirement-stages.module.css';

interface Props {
  device: WebUiTransportTarget;
  requirement: Requirement;
  run: RequirementStageRun;
  onChanged: () => Promise<void>;
  onRefresh: () => Promise<void>;
}

function freshReadOnlyPlan(requirement: Requirement, run: RequirementStageRun) {
  const { observed } = run;
  return run.stage === 'plan' && run.generation === 1 && run.attempt === 1 && !run.outputSummary && !run.recovery
    && !run.boundarySha && !run.boundaryParent && !run.boundaryTurnId && !run.candidateSha && !run.controlIntent
    && run.sessionId && run.turnId && observed?.sandbox === 'readOnly' && observed.approvalPolicy === 'never' && observed.networkAccess === false
    && !requirement.sessionId && !requirement.turnId && !requirement.progress
    && (requirement.currentStepIndex === 0 || (run.revision === 1 && requirement.currentStepIndex === -1))
    && requirement.steps.length > 0 && requirement.steps.every((s) => s.status === 'pending' && !s.startedAt && !s.completedAt && !s.outputSummary);
}

// Keyed by device, requirement, stage, revision and held event. A read never
// grants permission to continue; external effects need an explicit decision.
export default function RequirementStageRecovery({ device, requirement, run, onChanged, onRefresh }: Props) {
  const [preview, setPreview] = useState<StageFailurePreview>();
  const [failure, setFailure] = useState('');
  const [instruction, setInstruction] = useState('');
  const [checked, setChecked] = useState(false);
  const [busy, setBusy] = useState(false);
  const request = useRef<{ key: string; id: string }>();
  // Before local acceptance even a rework Plan can have a Git parent but
  // no local acceptance yet. Only the server can verify the actual objects.
  const publishedInput = (run.revision === 1 || (run.stage === 'plan' && run.revision > 1 && run.parentRunId))
    && run.attempt === 1 && run.generation === 1
    && requirement.requirePublishedDependencies && requirement.dependsOn?.length;
  if (requirement.status !== 'waiting' || requirement.activeStageStatus !== 'outcome_unknown' || run.status !== 'outcome_unknown'
    || requirement.activeStage !== run.stage || (run.stage !== 'do' && !freshReadOnlyPlan(requirement, run))
    || (run.unconfirmed?.kind !== 'turn.failed' && run.unconfirmed?.kind !== 'turn.interrupted') || !run.unconfirmed.eventId || !run.nativeThreadId
    || run.nativeThreadId !== run.unconfirmed.nativeThreadId || !run.inputBoundarySha || (!run.inputBoundaryParent && !publishedInput) || run.subagents?.length) return null;

  const text = instruction.trim();
  const enabled = checked && text.length > 0 && Array.from(text).length <= 8000 && preview?.eventId === run.unconfirmed.eventId;
  async function inspect() {
    if (busy || !isPluginTargetCurrent(device)) return;
    setBusy(true); setFailure(''); setChecked(false);
    try {
      const result = await requirementsAPI.inspectStageFailure(requirement.id, run, stageRequestId(), device);
      if (isPluginTargetCurrent(device)) setPreview(result);
    } catch (error) { setFailure(stageError(error).message); }
    finally { setBusy(false); }
  }
  async function replan() {
    if (busy || !preview || !enabled || !isPluginTargetCurrent(device)) return;
    setBusy(true); setFailure('');
    try {
      const key = JSON.stringify([preview, text]);
      if (request.current?.key !== key) request.current = { key, id: stageRequestId() };
      const result = await requirementsAPI.replanStage(requirement.id, run.id, {
        expectedRevision: run.revision, requestId: request.current.id, instruction: text, targetStepIndex: 0,
        recovery: { expectedEventId: preview.eventId, expectedTreeSha: preview.treeSha, expectedProjectionDigest: preview.discardedPlan?.digest ?? preview.interactive?.digest ?? preview.mixedExit?.digest ?? preview.projection?.digest, effectsReviewed: true }
      }, device);
      if (!isPluginTargetCurrent(device)) return;
      setPreview(undefined);
      message.success(`已保留失败记录，修订 ${result.requirement.executionRevision} 已排队重新规划`);
      await onChanged();
      if (isPluginTargetCurrent(device)) await onRefresh();
    } catch (error) {
      setChecked(false);
      setPreview(undefined);
      setFailure(stageError(error).message + ' 请刷新原记录并重新核对现场，勿重复提交。');
    } finally { setBusy(false); }
  }
  return <div className={styles.controls}>
    <Button size="small" icon={<AuditOutlined />} loading={!preview && busy} onClick={inspect}>核对原生回执与现场</Button>
    {failure && !preview ? <p role="alert" className={styles.muted}>{failure}</p> : null}
    <Modal title={`核对失败现场 · 修订 ${run.revision}`} open={Boolean(preview)} confirmLoading={busy}
      okText="保留失败记录并从首步重新规划" okButtonProps={{ disabled: !enabled || busy }} cancelText="暂不处理"
      onOk={replan} onCancel={() => { if (!busy) { setPreview(undefined); setChecked(false); setFailure(''); } }}>
      <p>{preview && recoverySummary(preview)}原线程无后台活动。相比本轮输入，现场变更 {preview?.changedFiles} 个文件。</p>
      <p className={styles.muted}>现场树：{preview?.treeSha}<br />本轮输入：{run.inputBoundarySha}</p>
      {preview?.discardedPlan
        ? <p>请逐项核对原会话、文件、进程和检索的外部影响。只从原输入按原配置重新规划，不采纳旧计划，不重放命令，也不验收。</p>
        : <p>失败不代表没有外部影响。核对原会话、文件和外部进程后，才能按原配置交给新的 Plan。不会重放旧命令或直接验收。</p>}
      <label className={styles.field}><span>新修订指导（必填）</span><Input.TextArea rows={4} value={instruction} disabled={busy} maxLength={8000} onChange={(e) => setInstruction(e.target.value)} /></label>
      <Checkbox checked={checked} disabled={busy} onChange={(e) => setChecked(e.target.checked)}>已核对现场及外部影响，确认可以交接</Checkbox>
      {failure ? <p role="alert" className={styles.muted}>{failure}</p> : null}
    </Modal>
  </div>;
}

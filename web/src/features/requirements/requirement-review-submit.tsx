import { useRef, useState } from 'react';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { Form, Input, Modal, message } from 'antd';
import Button from '@/components/ui/AppButton';
import { requirementsAPI, type Requirement } from './requirements-api';
import { hasReviewedSubmission } from './requirement-review-status';
import { canPublishSource, hasPublishedSource } from './requirement-publication-details';
import RequirementReviewSnapshotPanel from './requirement-review-snapshot';
import useRequirementStageRuns from './use-requirement-stage-runs';
import styles from './requirement-execution.module.css';

interface ReviewValues {
  findings: string;
  validation: string;
  risks: string;
  message: string;
}
interface Props {
  requirement: Requirement;
  currentRequirement?: Requirement;
  device: WebUiTransportTarget;
  supported: boolean;
  onCancel: () => void;
  onSubmitted: (requirement: Requirement) => Promise<void>;
  onProceedToPublication?: (requirement: Requirement) => void;
}

export default function RequirementReviewSubmit({ requirement, currentRequirement, device, supported, onCancel, onSubmitted, onProceedToPublication }: Props) {
  const { isCurrent } = useDeviceOperationScope(device);
  const [form] = Form.useForm<ReviewValues>();
  const sending = useRef(false);
  const [busy, setBusy] = useState<'preparing' | 'submitting' | null>(null);
  const [failure, setFailure] = useState('');
  const [held, setHeld] = useState(false);
  const [completedItem, setCompletedItem] = useState<Requirement | null>(null);
  // A live refresh may invalidate the dialog, never advance the reviewer's
  // consent. Only an explicit preparation here can replace the pinned card.
  const [context, setContext] = useState(requirement);
  const revision = context.executionRevision;
  const workflow = Boolean(context.workflow);
  const accepted = hasReviewedSubmission(context);
  const recorded = Boolean(context.reviewedAt && context.reviewSummary);
  const snapshot = context.reviewSnapshot?.commitSha && context.reviewSnapshot.revision === revision
    && (!accepted || context.reviewSnapshot.commitSha === context.commitSha) ? context.reviewSnapshot : null;
  // The prepare response may arrive before SSE. Do not wait for a second
  // transport to deliver the same version, or accept any newer version here.
  const stale = !currentRequirement || currentRequirement.updatedAt > context.updatedAt
    || currentRequirement.updatedAt < requirement.updatedAt || currentRequirement.status !== context.status
    || currentRequirement.executionRevision !== revision || currentRequirement.activeStageRunId !== context.activeStageRunId;
  const isReview = supported && !held && !stale && context.status === 'review';
  const snapshotMessage = Form.useWatch('message', form) || '';
  const messageMatches = Boolean(snapshot && snapshot.message === snapshotMessage.trim());
  const { runs: stageRuns, loading: stagesLoading, failure: stagesFailure } = useRequirementStageRuns(context, device);
  const stageReview = stageRuns.find((run) => run.id === context.activeStageRunId && run.stage === 'review'
    && run.revision === revision && snapshot && run.candidateSha === snapshot.commitSha);
  const stageReviewReady = !workflow || Boolean(stageReview && stageReview.status === 'completed' && stageReview.verdict === 'approve'
    && !stagesFailure && !stagesLoading);
  const canReview = Boolean(isReview && snapshot && messageMatches && stageReviewReady && !busy);

  function failed(error: unknown) {
    if (!(error instanceof Error)) return; // Ant form validation displays its own errors.
    const invalid = (error as { status?: number }).status === 422;
    setHeld(!invalid);
    setFailure(error.message + (invalid ? '' : ' 输入已保留，请复制后返回原设备刷新核对。'));
  }

  async function prepareSnapshot() {
    if (!isReview || busy || workflow || recorded || sending.current) return;
    sending.current = true;
    setBusy('preparing');
    setFailure('');
    try {
      const values = await form.validateFields(['message']);
      if (!isCurrent()) return;
      const updated = await requirementsAPI.prepareReviewSnapshot(context, values.message.trim(), device);
      if (!isCurrent()) return;
      setContext(updated);
      form.setFieldsValue({ message: updated.reviewSnapshot?.message, findings: '', validation: '', risks: '' });
      message.success('待审快照已固定，请检查文件范围与实际差异后填写 Review');
    } catch (error) { failed(error); }
    finally { sending.current = false; setBusy(null); }
  }

  async function submit() {
    if (!snapshot || !canReview || sending.current) return;
    sending.current = true;
    setBusy('submitting');
    setFailure('');
    try {
      let reviewSummary = context.reviewSummary || '';
      if (!recorded) {
        const values = await form.validateFields();
        if (values.message.trim() !== snapshot.message) return;
        if ((values.findings + values.validation + values.risks).trim().length < 20) {
          message.warning('Review 内容至少 20 字，请记录实际检查和验证结果');
          return;
        }
        reviewSummary = [
          'Review 发现：\n' + values.findings.trim(),
          '验证命令与结果：\n' + values.validation.trim(),
          '遗留风险：\n' + values.risks.trim()
        ].join('\n\n');
      }
      if (!isCurrent()) return;
      const updated = await requirementsAPI.submit(context, reviewSummary, device);
      if (!isCurrent()) return;
      message.success('Review 已记录，验收快照已保存');
      if (onProceedToPublication && canPublishSource(updated) && !hasPublishedSource(updated)) {
        setCompletedItem(updated);
        setContext(updated);
        return;
      }
      await onSubmitted(updated);
    } catch (error) { failed(error); }
    finally { sending.current = false; setBusy(null); }
  }

  if (completedItem) {
    return (
      <Modal
        open
        title="验收已完成 · 源码分支交付"
        onCancel={() => void onSubmitted(completedItem)}
        footer={[
          <Button key="later" onClick={() => void onSubmitted(completedItem)}>暂不发布，关闭</Button>,
          <Button key="publish" type="primary" onClick={() => onProceedToPublication?.(completedItem)}>下一步：提交到源码分支</Button>
        ]}
        width={640}
        destroyOnClose
      >
        <p className={styles.publicationTitle}>{completedItem.title} · 修订 {completedItem.executionRevision}</p>
        <p className={styles.muted}>人工验收已记录并原子保存快照。如需同步到独立源码分支以解除下游依赖，请点击下一步核对交付计划；远程推送与部署仍需后续步骤确认。</p>
        <dl className={styles.snapshotMeta}>
          <div><dt>验收快照 SHA</dt><dd><code>{completedItem.commitSha}</code></dd></div>
          <div><dt>工作区</dt><dd><code>{completedItem.workspacePath}</code></dd></div>
        </dl>
      </Modal>
    );
  }

  return (
    <Modal open title={accepted ? '验收记录' : 'Review 验收与快照'} onCancel={() => { if (!sending.current) onCancel(); }} onOk={() => void submit()}
      footer={accepted ? <Button onClick={onCancel}>关闭</Button> : undefined}
      okText={recorded ? '按原结论完成验收' : '验收并保存快照'} okButtonProps={{ disabled: !canReview }} confirmLoading={busy === 'submitting'}
      cancelButtonProps={{ disabled: Boolean(busy) }} closable={!busy} keyboard={!busy} maskClosable={!busy} width={760} style={{ top: 24 }}
      styles={{ body: { maxHeight: 'calc(100dvh - 220px)', overflowY: 'auto', paddingRight: 4 } }} destroyOnClose>
      <p className={styles.publicationTitle}>{context.title} · 修订 {revision}</p>
      <p className={styles.muted} style={{ overflowWrap: 'anywhere' }}>设备：{device.isRemote ? device.serverId : '本地'} · {device.targetOrigin} · 工作区：{context.workspacePath}</p>
      {accepted ? <p className={styles.muted}>只读查看原验收结论和快照，不重新批准或发布。</p> : null}
      {!supported && !accepted ? <p role="status" className={styles.muted}>请先升级需求服务以支持原子验收。</p> : null}
      {stale && !busy ? <p role="alert" className={styles.reviewError}>需求记录已变化。请返回详情核对，本窗口不会批准其他版本。</p> : null}
      <Form form={form} layout="vertical" initialValues={{ message: snapshot?.message ?? context.title }}>
        <Form.Item name="message" label="快照说明" rules={[{ required: true, whitespace: true, message: '请填写快照说明' }]}>
          <Input disabled={!isReview || Boolean(busy) || workflow || recorded} />
        </Form.Item>
        {!workflow && !accepted && !recorded ? <div className={styles.snapshotActions}>
          <Button type={snapshot ? 'default' : 'primary'} loading={busy === 'preparing'} disabled={Boolean(busy) || !isReview} onClick={() => void prepareSnapshot()}>{snapshot ? '重新准备待审快照' : '准备待审快照'}</Button>
          {snapshot ? <span className={styles.muted}>重新准备成功后，需重新填写 Review 结论。</span> : null}
        </div> : null}
        {!accepted && snapshot && !messageMatches ? <p className={styles.reviewError}>快照说明已修改，请重新准备待审快照后再验收。</p> : null}
        {workflow ? <section aria-label="独立 AI Review">
          <h4>独立 AI Review</h4>
          {stagesFailure ? <p role="alert" className={styles.reviewError}>阶段记录读取失败：{stagesFailure}</p> : null}
          {stageReview ? <>
            <p className={styles.muted} style={{ overflowWrap: 'anywhere' }}>运行 {stageReview.id} · 修订 {stageReview.revision} · 会话 {stageReview.sessionId || '未记录'}</p>
            <p className={styles.muted} style={{ overflowWrap: 'anywhere' }}>审查 SHA：{stageReview.candidateSha || '未记录'}</p>
            <p>{stageReview.verdict === 'approve' ? (accepted ? 'AI 结论：通过' : 'AI 结论：通过，仍需人工独立核对。')
              : stageReview.verdict === 'changes_requested' ? 'AI 结论：需要修改，请先完成纠偏与新一轮审查。' : '尚未收到结构化 Review 结论。'}</p>
            {stageReview.outputSummary ? <pre style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', fontFamily: 'inherit' }}>{stageReview.outputSummary}</pre> : null}
          </> : <p className={styles.muted}>{stagesLoading ? '正在读取独立审查记录…' : '尚未找到匹配当前修订和快照的独立审查记录。'}</p>}
          {!stageReviewReady && !accepted ? <p className={styles.reviewError}>只有当前修订、当前候选 SHA 的独立 Review 完成并通过后，才能填写最终人工验收。</p> : null}
        </section> : null}
        {failure ? <p role="alert" className={styles.reviewError}>{failure}</p> : null}
        <RequirementReviewSnapshotPanel snapshot={snapshot} accepted={accepted} />
        {recorded || accepted ? <section aria-label="原人工验收结论">
          <h4>人工验收结论</h4>
          <pre style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', fontFamily: 'inherit' }}>{context.reviewSummary || '未记录'}</pre>
        </section> : <>
          <Form.Item name="findings" label="Review 发现" rules={[{ required: true, whitespace: true, message: '请说明检查了哪些改动、是否满足需求及验收标准' }]}>
            <Input.TextArea disabled={!canReview} rows={3} placeholder="检查了哪些文件和行为？需求及验收标准是否满足？" />
          </Form.Item>
          <Form.Item name="validation" label="验证命令与结果" rules={[{ required: true, whitespace: true, message: '请填写实际执行的验证或人工检查及结果' }]}>
            <Input.TextArea disabled={!canReview} rows={3} placeholder="填写实际运行的命令、关键结果，或实际页面/API 操作与观察。未执行的验证请明确说明。" />
          </Form.Item>
          <Form.Item name="risks" label="遗留风险与验证范围" rules={[{ required: true, whitespace: true, message: '请说明遗留风险、未覆盖场景；无已知风险也请说明验证范围' }]}>
            <Input.TextArea disabled={!canReview} rows={2} placeholder="还有哪些未覆盖场景或后续依赖？没有已知风险也请说明验证范围。" />
          </Form.Item>
        </>}
      </Form>
    </Modal>
  );
}

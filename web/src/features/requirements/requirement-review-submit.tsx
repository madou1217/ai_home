import { useEffect, useState } from 'react';
import { Button, Form, Input, Modal, message } from 'antd';
import { requirementsAPI, type Requirement, type RequirementReviewSnapshot } from './requirements-api';
import RequirementReviewSnapshotPanel from './requirement-review-snapshot';
import styles from './requirement-execution.module.css';

interface ReviewValues {
  findings: string;
  validation: string;
  risks: string;
  message: string;
}
interface Props {
  requirement: Requirement | null;
  onCancel: () => void;
  onSubmitted: (requirement: Requirement) => Promise<void>;
}

function errorDetails(error: unknown) {
  const apiError = error as { response?: { status?: number; data?: { error?: string; message?: string } }; status?: number };
  return {
    status: apiError?.response?.status || apiError?.status,
    text: apiError?.response?.data?.error || apiError?.response?.data?.message || (error instanceof Error ? error.message : '请求失败，请稍后重试')
  };
}

export default function RequirementReviewSubmit({ requirement, onCancel, onSubmitted }: Props) {
  const [form] = Form.useForm<ReviewValues>();
  const [busy, setBusy] = useState<'preparing' | 'submitting' | null>(null);
  const [snapshot, setSnapshot] = useState<RequirementReviewSnapshot | null>(null);
  const [snapshotStale, setSnapshotStale] = useState(false);
  const [failure, setFailure] = useState('');
  const [reviewRequirement, setReviewRequirement] = useState<Requirement | null>(null);
  const snapshotMessage = Form.useWatch('message', form) || '';
  const revision = reviewRequirement?.executionRevision || requirement?.executionRevision || 1;
  const isReview = (reviewRequirement || requirement)?.status === 'review';
  const messageMatches = Boolean(snapshot && snapshot.message === snapshotMessage.trim());
  const snapshotReady = Boolean(snapshot?.commitSha && snapshot.revision === revision && messageMatches && !snapshotStale);
  const canReview = snapshotReady && isReview && !busy;

  useEffect(() => {
    const candidate = requirement?.reviewSnapshot;
    const existing = candidate?.commitSha && candidate.revision === (requirement?.executionRevision || 1) ? candidate : null;
    setSnapshot(existing);
    setSnapshotStale(false);
    setFailure('');
    setReviewRequirement(requirement);
    if (requirement) form.setFieldsValue({ findings: '', validation: '', risks: '', message: existing?.message ?? requirement.title });
  }, [form, requirement]);

  async function refreshReviewContext() {
    if (!requirement) return;
    try {
      const latest = (await requirementsAPI.load()).requirements.find((item) => item.id === requirement.id);
      if (latest) setReviewRequirement(latest);
    } catch { /* Keep the existing inputs and require another explicit preparation. */ }
  }

  async function prepareSnapshot() {
    if (!requirement || !isReview || busy) return;
    try {
      const values = await form.validateFields(['message']);
      setBusy('preparing');
      setFailure('');
      const updated = await requirementsAPI.prepareReviewSnapshot(requirement.id, { expectedRevision: revision, message: values.message.trim() });
      const prepared = updated.reviewSnapshot;
      if (!prepared?.commitSha || prepared.revision !== revision) throw new Error('返回的待审快照与当前修订不一致，请刷新需求后重新准备');
      setSnapshot(prepared);
      setReviewRequirement(updated);
      setSnapshotStale(false);
      form.setFieldsValue({ message: prepared.message, findings: '', validation: '', risks: '' });
      message.success('待审快照已固定，请检查文件范围与实际差异后填写 Review');
    } catch (error) {
      if (error instanceof Error) {
        const details = errorDetails(error);
        if (details.status === 409) { setSnapshotStale(true); await refreshReviewContext(); }
        setFailure(details.text);
      }
    } finally { setBusy(null); }
  }

  async function submit() {
    if (!requirement || !snapshot || !snapshotReady || !isReview || busy) return;
    try {
      const values = await form.validateFields();
      const reviewSummary = [
        'Review 发现：\n' + values.findings.trim(),
        '验证命令与结果：\n' + values.validation.trim(),
        '遗留风险：\n' + values.risks.trim()
      ].join('\n\n');
      if ((values.findings + values.validation + values.risks).trim().length < 20) {
        message.warning('Review 内容至少 20 字，请记录实际检查和验证结果');
        return;
      }
      setBusy('submitting');
      setFailure('');
      const updated = await requirementsAPI.submit(requirement.id, {
        message: snapshot.message,
        reviewSummary,
        expectedRevision: revision,
        expectedSnapshotSha: snapshot.commitSha
      });
      await onSubmitted(updated);
      message.success('Review 已记录，验收快照已保存');
    } catch (error) {
      if (error instanceof Error) {
        const details = errorDetails(error);
        if (details.status === 409) { setSnapshotStale(true); await refreshReviewContext(); }
        setFailure(details.text + (details.status === 409 ? ' Review 输入已保留，请核对当前修订并重新准备待审快照。' : ' Review 输入已保留，请核对需求状态后重试。'));
      }
    } finally { setBusy(null); }
  }

  return (
    <Modal open={Boolean(requirement)} title="Review 验收与快照" onCancel={() => { if (!busy) onCancel(); }} onOk={() => void submit()} okText="验收并保存快照" okButtonProps={{ disabled: !canReview }} confirmLoading={busy === 'submitting'} cancelButtonProps={{ disabled: Boolean(busy) }} closable={!busy} keyboard={!busy} maskClosable={!busy} width={760} style={{ top: 24 }} styles={{ body: { maxHeight: 'calc(100dvh - 220px)', overflowY: 'auto', paddingRight: 4 } }} destroyOnClose>
      <p className={styles.muted}>检查第 {revision} 轮执行的步骤输出、实际文件差异和验证结果。快照固定本轮验收结果；验收后可提交到独立源码分支，远程推送与部署由后续发布步骤完成。</p>
      <Form form={form} layout="vertical">
        <Form.Item name="message" label="快照说明" rules={[{ required: true, whitespace: true, message: '请填写快照说明' }]}>
          <Input disabled={Boolean(busy)} />
        </Form.Item>
        <div className={styles.snapshotActions}>
          <Button type={snapshot ? 'default' : 'primary'} loading={busy === 'preparing'} disabled={Boolean(busy) || !isReview} onClick={() => void prepareSnapshot()}>{snapshot ? '重新准备待审快照' : '准备待审快照'}</Button>
          {snapshot ? <span className={styles.muted}>重新准备成功后，需重新填写 Review 结论。</span> : null}
        </div>
        {snapshot && !messageMatches ? <p className={styles.reviewError}>快照说明已修改，请重新准备待审快照后再验收。</p> : null}
        {!isReview ? <p className={styles.reviewError}>需求已离开 Review，请返回详情查看最新状态。</p> : null}
        {failure ? <p role="alert" className={styles.reviewError}>{failure}</p> : null}
        <RequirementReviewSnapshotPanel snapshot={snapshot} />
        <Form.Item name="findings" label="Review 发现" rules={[{ required: true, whitespace: true, message: '请说明检查了哪些改动、是否满足需求及验收标准' }]}>
          <Input.TextArea disabled={!canReview} rows={3} placeholder="检查了哪些文件和行为？需求及验收标准是否满足？" />
        </Form.Item>
        <Form.Item name="validation" label="验证命令与结果" rules={[{ required: true, whitespace: true, message: '请填写实际执行的验证或人工检查及结果' }]}>
          <Input.TextArea disabled={!canReview} rows={3} placeholder="填写实际运行的命令、关键结果，或实际页面/API 操作与观察。未执行的验证请明确说明。" />
        </Form.Item>
        <Form.Item name="risks" label="遗留风险与验证范围" rules={[{ required: true, whitespace: true, message: '请说明遗留风险、未覆盖场景；无已知风险也请说明验证范围' }]}>
          <Input.TextArea disabled={!canReview} rows={2} placeholder="还有哪些未覆盖场景或后续依赖？没有已知风险也请说明验证范围。" />
        </Form.Item>
      </Form>
    </Modal>
  );
}

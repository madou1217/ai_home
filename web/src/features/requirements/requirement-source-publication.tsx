import { useCallback, useEffect, useRef, useState } from 'react';
import { Button, Modal, Tag, message } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { requirementsAPI, type Requirement, type SourcePublication } from './requirements-api';
import { canPublishSource, hasPublishedSource, publicationMatches, SOURCE_PUBLICATION_SCOPE, SourcePublicationFields } from './requirement-publication-details';
import styles from './requirement-execution.module.css';

interface Props {
  requirement: Requirement | null;
  onCancel: () => void;
  onPublished: (requirement: Requirement) => Promise<void>;
}

function publicationError(error: unknown): string {
  const apiError = error as { response?: { data?: { error?: string; message?: string } } };
  return apiError?.response?.data?.error || apiError?.response?.data?.message || (error instanceof Error ? error.message : '无法确认源码分支交付结果');
}

export default function RequirementSourcePublication({ requirement, onCancel, onPublished }: Props) {
  const [plan, setPlan] = useState<SourcePublication | null>(null);
  const [existing, setExisting] = useState(false);
  const [publicationStored, setPublicationStored] = useState(false);
  const [loading, setLoading] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const [failure, setFailure] = useState('');
  const readSequence = useRef(0);
  const recovering = existing && !publicationStored;
  const matches = Boolean(requirement && publicationMatches(requirement, plan));
  const canConfirm = canPublishSource(requirement) && matches && !publicationStored && !loading && !publishing && !failure;

  const loadPlan = useCallback(async (item: Requirement) => {
    if (!canPublishSource(item)) return;
    const sequence = ++readSequence.current;
    setLoading(true);
    setFailure('');
    try {
      const result = await requirementsAPI.getPublication(item.id);
      if (sequence !== readSequence.current) return;
      setPlan(result.publication);
      setExisting(result.existing);
      const receipt = item.publication;
      const stored = hasPublishedSource(item);
      const storedMatches = Boolean(stored && receipt && result.publication
        && receipt.sourceRef === result.publication.sourceRef && receipt.sourceCommit === result.publication.sourceCommit
        && receipt.sourceTree === result.publication.sourceTree);
      setPublicationStored(storedMatches);
      if (stored && !storedMatches) setFailure('已保存的源码交付回执与当前计划不一致，请核对分支记录。');
      if (!publicationMatches(item, result.publication)) setFailure('源码分支计划与当前验收版本不一致，请刷新需求并重新核对。');
    } catch (error) {
      if (sequence === readSequence.current) setFailure(publicationError(error));
    } finally { if (sequence === readSequence.current) setLoading(false); }
  }, []);

  useEffect(() => {
    setPlan(null);
    setExisting(false);
    setPublicationStored(false);
    setFailure('');
    if (requirement && canPublishSource(requirement)) void loadPlan(requirement);
    else if (requirement) setFailure('只有已通过 Review 且凭证一致的完成需求可以提交源码分支。');
    return () => { readSequence.current++; };
  }, [requirement, loadPlan]);

  async function publish() {
    if (!requirement || !plan || !canConfirm) return;
    setPublishing(true);
    setFailure('');
    try {
      const updated = await requirementsAPI.publishSource(requirement.id, {
        expectedRevision: requirement.executionRevision || 1,
        expectedSnapshotSha: requirement.commitSha
      });
      const receipt = updated.publication;
      if (!receipt || !hasPublishedSource(updated) || receipt.sourceRef !== plan.sourceRef
        || receipt.sourceCommit !== plan.sourceCommit || receipt.sourceTree !== plan.sourceTree) {
        throw new Error('返回的源码分支凭证与已确认计划不一致，请重新检查交付记录。');
      }
      setPlan(receipt);
      setExisting(true);
      setPublicationStored(true);
      await onPublished(updated);
      message.success(recovering ? '源码交付回执已同步' : '已审版本已提交到独立源码分支');
    } catch (error) {
      setFailure(publicationError(error) + ' 请先重新检查计划确认结果。');
    } finally { setPublishing(false); }
  }

  const close = () => { if (!publishing) onCancel(); };
  return <Modal open={Boolean(requirement)} title="源码分支交付计划" onCancel={close} onOk={() => void publish()}
    okText={recovering ? '同步源码回执' : '确认提交到源码分支'} okButtonProps={{ disabled: !canConfirm }} confirmLoading={publishing}
    cancelButtonProps={{ disabled: publishing }} closable={!publishing} keyboard={!publishing} maskClosable={!publishing}
    footer={publicationStored && matches ? <Button onClick={close}>关闭</Button> : undefined}
    width={760} style={{ top: 24 }} styles={{ body: { maxHeight: 'calc(100dvh - 220px)', overflowY: 'auto', paddingRight: 4 } }} destroyOnClose>
    <p className={styles.publicationTitle}>{requirement?.title}</p>
    <p className={styles.muted}>{recovering ? '同步此已审版本的既有源码交付回执，沿用已有源码分支。当前分支与工作区保持原样，远程推送与部署由后续发布步骤完成。' : publicationStored ? '本轮已审版本已保存在独立源码分支。远程推送与部署由后续发布步骤完成。' : SOURCE_PUBLICATION_SCOPE}</p>
    <div className={styles.snapshotActions}>
      <Button icon={<ReloadOutlined />} loading={loading} disabled={publishing || !canPublishSource(requirement)} onClick={() => { if (requirement) void loadPlan(requirement); }}>重新检查计划</Button>
      {plan ? <Tag color={publicationStored && matches ? 'success' : 'default'}>{publicationStored && matches ? '源码分支已提交' : recovering ? '源码分支已存在，回执待同步' : '尚未创建源码分支'} · 第 {plan.revision} 轮</Tag> : null}
    </div>
    {loading ? <p className={styles.muted} role="status">正在读取准确的源码分支计划…</p> : null}
    {failure ? <p role="alert" className={styles.reviewError}>{failure}</p> : null}
    {plan ? <section className={styles.publicationRecord} aria-label="源码分支计划明细"><SourcePublicationFields publication={plan} planned={!publicationStored && !existing} /></section> : null}
    {recovering ? <p className={styles.muted}>确认后同步同一操作的回执，并在需求详情记录源码分支信息。</p> : null}
  </Modal>;
}

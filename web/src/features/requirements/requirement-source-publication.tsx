import { useCallback, useEffect, useRef, useState } from 'react';
import { Modal, Tag, message } from 'antd';
import Button from '@/components/ui/AppButton';
import { ReloadOutlined } from '@ant-design/icons';
import { requirementsAPI, type Requirement, type SourcePublication } from './requirements-api';
import { canPublishSource, hasPublishedSource, publicationMatches, SOURCE_PUBLICATION_SCOPE, SourcePublicationFields } from './requirement-publication-details';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { samePlan } from './requirement-delivery-request';
import styles from './requirement-execution.module.css';

interface Props {
  requirement: Requirement;
  currentRequirement?: Requirement;
  device: WebUiTransportTarget;
  supported: boolean;
  onCancel: () => void;
  onPublished: (requirement: Requirement) => Promise<void>;
}

function publicationError(error: unknown): string {
  const apiError = error as { response?: { data?: { error?: string; message?: string } } };
  return apiError?.response?.data?.message || apiError?.response?.data?.error || (error instanceof Error ? error.message : '无法确认源码分支交付结果');
}

export default function RequirementSourcePublication({ requirement, currentRequirement, device, supported, onCancel, onPublished }: Props) {
  const { isCurrent } = useDeviceOperationScope(device);
  const sending = useRef(false);
  const stale = !currentRequirement || currentRequirement.updatedAt !== requirement.updatedAt;
  const [plan, setPlan] = useState<SourcePublication | null>(null);
  const [existing, setExisting] = useState(false);
  const [publicationStored, setPublicationStored] = useState(false);
  const [loading, setLoading] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const [failure, setFailure] = useState('');
  const readSequence = useRef(0);
  const recovering = existing && !publicationStored;
  const matches = Boolean(requirement && publicationMatches(requirement, plan));
  const canConfirm = supported && !stale && canPublishSource(requirement) && matches && !publicationStored && !loading && !publishing && !failure;

  const loadPlan = useCallback(async (item: Requirement) => {
    if (!canPublishSource(item) || !isCurrent() || sending.current) return;
    const sequence = ++readSequence.current;
    setPlan(null);
    setExisting(false);
    setPublicationStored(false);
    setLoading(true);
    setFailure('');
    try {
      const result = await requirementsAPI.getPublication(item, device);
      if (sequence !== readSequence.current || !isCurrent()) return;
      const receipt = item.publication;
      if (!publicationMatches(item, result.publication)) throw new Error('源码分支计划与当前验收版本不一致，请刷新需求并重新核对。');
      if (receipt && (!result.existing || !hasPublishedSource(item) || !samePlan(receipt, result.publication))) {
        throw new Error('已保存的源码交付回执与当前计划不一致，请核对分支记录。');
      }
      setPlan(result.publication);
      setExisting(result.existing);
      setPublicationStored(Boolean(receipt));
    } catch (error) {
      if (sequence === readSequence.current) setFailure(publicationError(error));
    } finally { if (sequence === readSequence.current) setLoading(false); }
  }, [device, isCurrent]);

  useEffect(() => {
    void loadPlan(requirement);
    return () => { readSequence.current++; };
  }, [requirement, loadPlan]);

  async function publish() {
    if (!plan || !canConfirm || !isCurrent() || sending.current) return;
    sending.current = true;
    setPublishing(true);
    setFailure('');
    try {
      const updated = await requirementsAPI.publishSource(requirement, plan, device);
      if (!isCurrent()) return;
      const receipt = updated.publication;
      if (!receipt || !hasPublishedSource(updated)) throw new Error('未取得一致的源码分支凭证，请重新检查交付记录。');
      setPlan(receipt);
      setExisting(true);
      setPublicationStored(true);
      message.success(recovering ? '源码交付回执已同步' : '已审版本已提交到独立源码分支');
      await onPublished(updated);
    } catch (error) {
      // A lost response may follow a successful Git write. Discard the preflight state.
      setPlan(null);
      setExisting(false);
      setPublicationStored(false);
      setFailure('交付结果待核对。' + publicationError(error) + ' 请先重新检查计划确认结果。');
    } finally { sending.current = false; setPublishing(false); }
  }

  const close = () => { if (!sending.current) onCancel(); };
  return <Modal open title="源码分支交付计划" onCancel={close} onOk={() => void publish()}
    okText={recovering ? '同步源码回执' : '确认提交到源码分支'} okButtonProps={{ disabled: !canConfirm }} confirmLoading={publishing}
    cancelButtonProps={{ disabled: publishing }} closable={!publishing} keyboard={!publishing} maskClosable={!publishing}
    footer={publicationStored && matches ? <Button onClick={close}>关闭</Button> : undefined}
    width={760} style={{ top: 24 }} styles={{ body: { maxHeight: 'calc(100dvh - 220px)', overflowY: 'auto', paddingRight: 4 } }} destroyOnClose>
    <p className={styles.publicationTitle}>{requirement.title}</p>
    <p className={styles.muted} style={{ overflowWrap: 'anywhere' }}>设备：{device.isRemote ? device.serverId : '本地'} · {device.targetOrigin} · 工作区：{requirement.workspacePath}</p>
    {!supported && !publicationStored ? <p role="status" className={styles.muted}>请升级需求服务以支持交付计划核对。</p> : null}
    {stale && !publishing ? <p role="alert" className={styles.reviewError}>需求记录已变化，请关闭并重新打开交付计划。</p> : null}
    <p className={styles.muted}>{recovering ? '同步此已审版本的既有源码交付回执，沿用已有源码分支。当前分支与工作区保持原样，远程推送与部署由后续发布步骤完成。' : publicationStored ? '本轮已审版本已保存在独立源码分支。远程推送与部署由后续发布步骤完成。' : SOURCE_PUBLICATION_SCOPE}</p>
    <div className={styles.snapshotActions}>
      <Button icon={<ReloadOutlined />} loading={loading} disabled={stale || publishing || !canPublishSource(requirement)} onClick={() => void loadPlan(requirement)}>重新检查计划</Button>
      {plan && !publishing && !stale ? <Tag color={publicationStored && matches ? 'success' : 'default'}>{publicationStored && matches ? '源码分支已提交' : recovering ? '源码分支已存在，回执待同步' : '尚未创建源码分支'} · 第 {plan.revision} 轮</Tag> : null}
    </div>
    {loading ? <p className={styles.muted} role="status">正在读取准确的源码分支计划…</p> : null}
    {failure ? <p role="alert" className={styles.reviewError}>{failure}</p> : null}
    {plan ? <section className={styles.publicationRecord} aria-label="源码分支计划明细"><SourcePublicationFields publication={plan} planned={!publicationStored && !existing} /></section> : null}
    {recovering && !publishing && !stale ? <p className={styles.muted}>确认后同步同一操作的回执，并在需求详情记录源码分支信息。</p> : null}
  </Modal>;
}

import { Tag } from 'antd';
import type { Requirement, SourcePublication } from './requirements-api';
import { hasReviewedSubmission } from './requirement-review-status';
import styles from './requirement-execution.module.css';

export const SOURCE_PUBLICATION_SCOPE = '为此已审版本新建独立源码分支，当前分支与工作区保持原样。远程推送与部署由后续发布步骤完成。';

export function canPublishSource(requirement?: Requirement | null): boolean {
  return Boolean(requirement && hasReviewedSubmission(requirement));
}

export function publicationMatches(requirement: Requirement, publication?: SourcePublication | null): boolean {
  const snapshot = requirement.reviewSnapshot;
  const scope = publication?.receiptRef?.match(/^refs\/aih\/publications\/([a-f0-9]{64})\/([a-f0-9]{64})$/);
  return Boolean(publication && scope && scope[2] === publication.operationId && publication.sourceTree
    && requirement.commitSha && publication.sourceRef === `refs/heads/aih/requirements/${scope[1]}/${requirement.id}-r${publication.revision}-${requirement.commitSha.slice(0, 12)}`
    && requirement.submittedAt > 0 && snapshot && snapshot.treeSha === publication.sourceTree
    && snapshot.commitSha === requirement.commitSha && snapshot.revision === publication.revision
    && publication.sourceCommit === requirement.commitSha && publication.candidateSha === requirement.commitSha
    && publication.revision === requirement.executionRevision);
}

export function hasPublishedSource(requirement: Requirement): boolean {
  return Boolean(hasReviewedSubmission(requirement) && publicationMatches(requirement, requirement.publication) && (requirement.publication?.publishedAt || 0) > 0);
}

export function SourcePublicationFields({ publication, planned = false }: { publication: SourcePublication; planned?: boolean }) {
  return <dl className={styles.snapshotMeta}>
    <div><dt>{planned ? '拟创建源码分支' : '源码分支'}</dt><dd><code>{publication.sourceRef}</code></dd></div>
    <div><dt>源码提交 SHA</dt><dd><code>{publication.sourceCommit}</code></dd></div>
    <div><dt>源码内容树 SHA</dt><dd><code>{publication.sourceTree}</code></dd></div>
    <div><dt>对应验收快照</dt><dd><code>{publication.candidateSha}</code></dd></div>
    {publication.publishedAt > 0 ? <div><dt>源码分支创建时间</dt><dd>{new Date(publication.publishedAt).toLocaleString('zh-CN', { hour12: false })}</dd></div> : null}
  </dl>;
}

export function SourcePublicationReceipt({ requirement }: { requirement: Requirement }) {
  if (!canPublishSource(requirement) && !requirement.publication) return null;
  const publication = requirement.publication;
  const published = hasPublishedSource(requirement);
  return <section className={styles.publicationRecord} aria-label="源码分支交付记录">
    <div className={styles.sectionHead}><h3>源码分支</h3><Tag color={published ? 'success' : 'default'}>{published ? '已提交源码分支' : publication ? '记录待核对' : '待提交'}</Tag></div>
    {publication ? <>
      <SourcePublicationFields publication={publication} />
      {!published ? <p className={styles.reviewError}>此分支记录尚未匹配当前验收凭证，请核对版本和交付记录。</p> : null}
      {publication.operationId || publication.receiptRef ? <details className={styles.publicationAudit}>
        <summary>查看交付凭证</summary>
        <dl className={styles.snapshotMeta}>
          {publication.operationId ? <div><dt>操作编号</dt><dd><code>{publication.operationId}</code></dd></div> : null}
          {publication.receiptRef ? <div><dt>凭证引用</dt><dd><code>{publication.receiptRef}</code></dd></div> : null}
        </dl>
      </details> : null}
    </> : <p className={styles.muted}>验收快照已固定，可通过“提交到源码分支”查看本轮源码交付计划。</p>}
    <p className={styles.muted}>远程推送与部署由后续发布步骤完成。</p>
  </section>;
}

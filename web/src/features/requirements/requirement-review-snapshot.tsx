import { Tag } from 'antd';
import type { RequirementReviewSnapshot } from './requirements-api';
import styles from './requirement-execution.module.css';

const FILE_STATUS: Record<string, string> = { A: '新增', M: '修改', D: '删除', R: '重命名', C: '复制', T: '类型变化' };

export default function RequirementReviewSnapshotPanel({ snapshot, accepted = false }: { snapshot: RequirementReviewSnapshot | null; accepted?: boolean }) {
  if (!snapshot) return <p className={styles.muted}>{accepted ? '未取得匹配的验收快照，请核对原始记录。' : '先准备待审快照，固定本轮要检查的内容，再填写 Review 结论。'}</p>;
  const title = accepted ? '已验收快照' : '待审快照';
  return (
    <section className={styles.reviewSnapshot} aria-label={title}>
      <div className={styles.sectionHead}><h3>{title}</h3><Tag>第 {snapshot.revision} 轮</Tag></div>
      <dl className={styles.snapshotMeta}>
        <div><dt>{title} SHA</dt><dd><code>{snapshot.commitSha}</code></dd></div>
        <div><dt>准备时间</dt><dd>{snapshot.createdAt ? new Date(snapshot.createdAt).toLocaleString() : '—'}</dd></div>
        <div><dt>比较基线</dt><dd><code>{snapshot.baseSha || '初始仓库'}</code></dd></div>
      </dl>
      {!accepted ? <p className={styles.muted}>本轮批准以此 SHA 固定的内容为准。验收范围发生变化时，请重新准备快照并重新 Review。</p> : null}
      <div className={styles.sectionHead}><h3>{accepted ? '已验收文件范围' : '待审文件范围'}</h3><span>{snapshot.totalFiles || 0} 个文件</span></div>
      {snapshot.files?.length ? <ul className={styles.snapshotFiles} tabIndex={0} aria-label={accepted ? '已验收文件范围' : '待审文件范围'}>
        {snapshot.files.map((file, index) => <li key={file.path + ':' + index}>
          <span>{FILE_STATUS[file.status?.[0] || ''] || file.status || '变更'}</span><code>{file.path}</code>
        </li>)}
      </ul> : <p className={styles.muted}>没有相对基线的文件差异。</p>}
      {snapshot.filesTruncated ? <p className={styles.reviewError}>这里只展示前 {snapshot.files?.length || 0} 个文件，共 {snapshot.totalFiles || 0} 个。请核对完整差异。</p> : null}
    </section>
  );
}

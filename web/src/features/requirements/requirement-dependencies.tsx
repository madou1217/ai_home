import { Button, Tag } from 'antd';
import { LinkOutlined } from '@ant-design/icons';
import type { Requirement } from './requirements-api';
import styles from './requirement-execution.module.css';

export function hasReviewedSubmission(requirement?: Requirement): boolean {
  return Boolean(requirement && ['done', 'archived'].includes(requirement.status)
    && requirement.commitSha && requirement.reviewedCommitSha === requirement.commitSha
    && requirement.reviewedAt && requirement.reviewedRevision === (requirement.executionRevision || 1));
}
export function needsHistoricalReview(requirement: Requirement): boolean {
  return ['done', 'archived'].includes(requirement.status) && !hasReviewedSubmission(requirement);
}
export function unmetDependencies(requirement: Requirement, requirements: Requirement[]): string[] {
  const byId = new Map(requirements.map((item) => [item.id, item]));
  return (requirement.dependsOn || []).filter((id) => !hasReviewedSubmission(byId.get(id)));
}

interface Props {
  requirement: Requirement;
  requirements: Requirement[];
  onOpen: (requirement: Requirement) => void;
}

export default function RequirementDependencies({ requirement, requirements, onOpen }: Props) {
  const dependencyIds = requirement.dependsOn || [];
  if (!dependencyIds.length) return null;
  const byId = new Map(requirements.map((item) => [item.id, item]));
  const remaining = unmetDependencies(requirement, requirements).length;
  return (
    <section className={styles.dependencies}>
      <div className={styles.sectionHead}><h3>前置需求</h3><Tag color={remaining ? 'orange' : 'green'}>{remaining ? '等待 ' + remaining + ' 项验收快照' : '依赖已全部满足'}</Tag></div>
      <p className={styles.muted}>前置需求经过 Review 并保存验收快照后，才能执行此需求。</p>
      <ul>{dependencyIds.map((id) => {
        const dependency = byId.get(id);
        return <li key={id}>
          {dependency ? <Button type="link" icon={<LinkOutlined />} onClick={() => onOpen(dependency)}>{dependency.title}</Button> : <span>未找到前置需求 · {id}</span>}
          <Tag color={hasReviewedSubmission(dependency) ? 'success' : 'orange'}>{hasReviewedSubmission(dependency) ? '已验收快照' : dependency ? needsHistoricalReview(dependency) ? '历史记录 · 待复核' : '等待完成' : '依赖缺失'}</Tag>
        </li>;
      })}</ul>
    </section>
  );
}

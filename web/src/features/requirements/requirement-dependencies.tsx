import { Button, Tag } from 'antd';
import { LinkOutlined } from '@ant-design/icons';
import type { Requirement } from './requirements-api';
import styles from './requirement-execution.module.css';

import { hasReviewedSubmission } from './requirement-review-status';
import { hasPublishedSource } from './requirement-publication-details';
export { hasReviewedSubmission } from './requirement-review-status';

export function needsHistoricalReview(requirement: Requirement): boolean {
  return ['done', 'archived'].includes(requirement.status) && !hasReviewedSubmission(requirement);
}
export function unmetDependencies(requirement: Requirement, requirements: Requirement[]): string[] {
  const byId = new Map(requirements.map((item) => [item.id, item]));
  return (requirement.dependsOn || []).filter((id) => {
    const dep = byId.get(id);
    return !dep || !(requirement.requirePublishedDependencies ? hasPublishedSource(dep) : hasReviewedSubmission(dep));
  });
}

function dependencyLabel(dependency: Requirement | undefined, needsSource: boolean) {
  if (!dependency) return '依赖缺失';
  if (!hasReviewedSubmission(dependency)) return needsHistoricalReview(dependency) ? '历史记录 · 待复核' : '等待完成';
  if (!needsSource) return '已验收快照';
  if (!dependency.publication) return '已验收 · 待提交源码分支';
  return hasPublishedSource(dependency) ? `源码回执 · ${dependency.commitSha.slice(0, 8)}` : '源码回执不匹配';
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
  const pending = unmetDependencies(requirement, requirements);
  const needsSource = Boolean(requirement.requirePublishedDependencies);
  const summary = pending.length ? `等待 ${pending.length} 项${needsSource ? '源码回执' : '验收快照'}` : needsSource ? '源码回执已齐' : '依赖已全部满足';
  return (
    <section className={styles.dependencies}>
      <div className={styles.sectionHead}><h3>前置需求</h3><Tag color={pending.length ? 'orange' : 'green'}>{summary}</Tag></div>
      <p className={styles.muted}>{needsSource ? '启动前将核对以下源码分支与 Git 回执。点击前置需求可查看或提交源码分支，不涉及远程推送。' : '前置需求经过 Review 并保存验收快照后，才能执行此需求。'}</p>
      <ul>{dependencyIds.map((id) => {
        const dependency = byId.get(id);
        return <li key={id}>
          {dependency ? <Button type="link" icon={<LinkOutlined />} onClick={() => onOpen(dependency)}>{dependency.title}</Button> : <span>未找到前置需求 · {id}</span>}
          <Tag color={pending.includes(id) ? 'orange' : 'success'}>{dependencyLabel(dependency, needsSource)}</Tag>
        </li>;
      })}</ul>
    </section>
  );
}

import type { TaskRequirement } from './markdown-tasks';

const statuses: Record<TaskRequirement['status'], string> = {
  idea: '想法', ready: '待排期', queued: '已领取', running: '执行中', waiting: '等待输入',
  paused: '已暂停', completed: '执行完成 · 待验收', review: '等待验收', done: '已验收', blocked: '受阻', archived: '已归档',
};
export function taskRequirementStatus(link: TaskRequirement) {
  return link.status === 'done' && !link.done ? '历史记录 · 待复核' : statuses[link.status];
}

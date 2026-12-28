import { Dropdown, Tooltip } from 'antd';
import Button from '@/components/ui/AppButton';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { DeleteOutlined, InboxOutlined, MoreOutlined } from '@ant-design/icons';
import type { Requirement } from './requirements-api';
import { outcomePending } from './requirement-stage-types';

export function canArchiveRequirement(requirement: Requirement): boolean {
  if (requirement.activeStageRunId) return ['blocked', 'done'].includes(requirement.status);
  if (requirement.workflow && ['queued', 'running', 'paused'].includes(requirement.activeStageStatus || '')) return false;
  return ['idea', 'ready', 'completed', 'review', 'blocked', 'done'].includes(requirement.status);
}

export function requirementDeletionBlock(requirement: Requirement, requirements: Requirement[]): string {
  if (outcomePending(requirement)) return '阶段结果待核对，工作区和执行记录已保留。';
  if (['queued', 'running', 'waiting', 'paused'].includes(requirement.status)) return '任务处于活动状态，请先取消执行。';
  if (requirement.activeStageRunId || requirement.sessionId || requirement.startedAt || requirement.assignedAt || requirement.commitSha
    || requirement.reviewedAt || requirement.reviewSnapshot || requirement.publication) return '已有执行、验收或源码交付记录，请归档保留。';
  if (requirements.some((item) => item.id !== requirement.id && item.dependsOn?.includes(requirement.id))) return '被其他需求作为前置依赖，请先调整依赖。';
  return '';
}

interface Props {
  requirement: Requirement;
  requirements: Requirement[];
  busy?: boolean;
  onArchive: () => void | Promise<void>;
  onDelete: () => void | Promise<void>;
}

export default function RequirementManagementActions({ requirement, requirements, busy = false, onArchive, onDelete }: Props) {
  const { confirm } = useDeviceOperationScope();
  const archive = canArchiveRequirement(requirement);
  const deletionBlock = requirementDeletionBlock(requirement, requirements);
  if (!archive && deletionBlock) return null;
  return <Dropdown trigger={['click']} menu={{
    items: [
      ...(archive ? [{ key: 'archive', icon: <InboxOutlined />, label: '归档需求', disabled: busy }] : []),
      { key: 'delete', icon: <DeleteOutlined />, danger: true, disabled: busy || Boolean(deletionBlock),
        label: deletionBlock ? <Tooltip title={deletionBlock}><span>删除（受保护）</span></Tooltip> : '删除需求' }
    ],
    onClick: ({ key, domEvent }) => {
      domEvent.stopPropagation();
      if (busy) return;
      if (key === 'archive' && archive) void onArchive();
      if (key === 'delete' && !deletionBlock) confirm({
        title: '删除这张需求？', content: requirement.title, okText: '删除', okButtonProps: { danger: true }, cancelText: '取消',
        onOk: () => onDelete()
      });
    }
  }}>
    <Button size="small" disableDebounce aria-label="需求更多操作" title="更多操作" icon={<MoreOutlined />} onClick={(event) => event.stopPropagation()} />
  </Dropdown>;
}

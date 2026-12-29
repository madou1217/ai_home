import { memo } from 'react';
import { getTaskStatusLabel, type StructuredTaskItem, type StructuredTaskStatus } from './message-structure';
import styles from './StepNodeStrip.module.css';

interface Props {
  readonly items: readonly StructuredTaskItem[];
  readonly className?: string;
}

const STATUS_GLYPH: Record<StructuredTaskStatus, string> = {
  completed: '✓',
  in_progress: '◐',
  blocked: '!',
  failed: '!',
  cancelled: '—',
  skipped: '—',
  pending: ''
};

// 横向步骤节点条：纯展示现有结构化步骤/待办状态，只借鉴连线与节点视觉，不引入任何流水线业务。
function StepNodeStrip({ items, className }: Props) {
  if (!items.length) return null;

  return (
    <div
      className={[styles.strip, className].filter(Boolean).join(' ')}
      role="list"
      aria-label="步骤进度节点"
      data-step-count={items.length}
    >
      {items.map((item, index) => {
        const statusLabel = getTaskStatusLabel(item.status);
        const glyph = STATUS_GLYPH[item.status] ?? '';
        return (
          <div
            key={`${index}-${item.content}`}
            role="listitem"
            className={styles.node}
            data-status={item.status}
            aria-label={`第 ${index + 1} 步：${item.content}（${statusLabel}）`}
          >
            <div className={styles.rail} aria-hidden="true">
              <span className={styles.badge}>{glyph || index + 1}</span>
              {index < items.length - 1 ? (
                <span
                  className={styles.connector}
                  data-lit={item.status === 'completed' ? 'true' : 'false'}
                />
              ) : null}
            </div>
            <span className={styles.label} title={item.content} aria-hidden="true">
              {item.content}
            </span>
            <span className={styles.stateLabel} aria-hidden="true">
              {statusLabel}
            </span>
          </div>
        );
      })}
    </div>
  );
}

export default memo(StepNodeStrip);

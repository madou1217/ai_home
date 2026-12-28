import { CheckSquareOutlined, FileMarkdownOutlined } from '@ant-design/icons';
import { useLiquidThumb } from '@/hooks/use-liquid-thumb';
import { handleSegmentedArrowKey } from '@/utils/spring-motion';
import styles from './MarkdownEditorPanel.module.css';

export type MarkdownSurface = 'document' | 'tasks';
export default function MarkdownSurfaceSwitch({ value, select, compact = false }: {
  value: MarkdownSurface; select: (surface: MarkdownSurface) => void; compact?: boolean;
}) {
  const activeIndex = value === 'tasks' ? 1 : 0;
  const { containerRef, thumbRef } = useLiquidThumb<HTMLElement>(activeIndex, compact);
  return <nav ref={containerRef} className={compact ? styles.compactSwitch : styles.surfaceSwitch}
    aria-label="工作区视图" data-tasks={value === 'tasks' || undefined}
    onKeyDown={(event) => handleSegmentedArrowKey(event)}>
    <span ref={thumbRef} className={styles.surfaceThumb} aria-hidden="true" />
    <button type="button" data-liquid-item="" aria-label="文档模式" title="文档" aria-pressed={value === 'document'} onClick={() => select('document')}>
      <FileMarkdownOutlined /><span>文档</span></button>
    <button type="button" data-liquid-item="" aria-label="待办模式" title="待办" aria-pressed={value === 'tasks'} onClick={() => select('tasks')}>
      <CheckSquareOutlined /><span>待办</span></button>
  </nav>;
}

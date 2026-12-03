import { CheckSquareOutlined, FileMarkdownOutlined } from '@ant-design/icons';
import styles from './MarkdownEditorPanel.module.css';

export type MarkdownSurface = 'document' | 'tasks';
export default function MarkdownSurfaceSwitch({ value, select, compact = false }: {
  value: MarkdownSurface; select: (surface: MarkdownSurface) => void; compact?: boolean;
}) {
  return <nav className={compact ? styles.compactSwitch : styles.surfaceSwitch} aria-label="工作区视图" data-tasks={value === 'tasks' || undefined}>
    <button type="button" aria-label="文档模式" title="文档" aria-pressed={value === 'document'} onClick={() => select('document')}>
      <FileMarkdownOutlined /><span>文档</span></button>
    <button type="button" aria-label="待办模式" title="待办" aria-pressed={value === 'tasks'} onClick={() => select('tasks')}>
      <CheckSquareOutlined /><span>待办</span></button>
  </nav>;
}

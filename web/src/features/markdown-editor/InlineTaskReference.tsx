import { createContext, useContext } from 'react';
import { CheckCircleFilled, CheckSquareOutlined } from '@ant-design/icons';
import type { MarkdownTask } from './markdown-task-types';
import { message } from 'antd';
import { openTaskWindow } from './markdown-task-navigation';
import styles from './MarkdownEditorPanel.module.css';

export const InlineTasksContext = createContext<ReadonlyMap<string, MarkdownTask>>(new Map());
export const OpenTaskContext = createContext<(id: string) => void>(() => {});
export default function InlineTaskReference({ id, workspace, href, label }: { id: string; workspace: string; href: string; label: string }) {
  const open = useContext(OpenTaskContext);
  const task = useContext(InlineTasksContext).get(id);
  return <a href={href} className={styles.inlineTask} data-done={task?.done || undefined}
    aria-label={'打开待办 ' + (task?.title || label)} title={task ? (task.done ? '已完成 · ' : '待处理 · ') + task.title : '打开待办'}
    onClick={event => {
      event.preventDefault();
      if (event.metaKey || event.ctrlKey || event.shiftKey) {
        void openTaskWindow(id, workspace).catch(e => message.error(String(e)));
      } else open(id);
    }}>
    {task?.done ? <CheckCircleFilled /> : <CheckSquareOutlined />}{label}</a>;
}

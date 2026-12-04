import { CloseOutlined } from '@ant-design/icons';
import brand from './markdown-app-icon.svg';
import styles from './MarkdownEditorPanel.module.css';

import type { MarkdownFrameProps, MarkdownLayout } from './markdown-layout';

function MarkdownAppFrame({ workspace, surfaces, library, children, railOpen, compact, closeDrawer, drawerClose }: MarkdownFrameProps) {
  return <div className={styles.shell}>
    {railOpen && compact && <button className={styles.scrim} type="button" tabIndex={-1} aria-label="关闭侧栏遮罩" onClick={closeDrawer} />}
    <aside className={styles.sidebar} aria-label="工作区侧栏" aria-hidden={!railOpen} ref={el => { if (el) el.inert = !railOpen; }}>
      <div className={styles.trafficArea} data-tauri-drag-region="" />
      <div className={styles.brand} data-tauri-drag-region="">
        <img src={brand} width="42" height="42" alt="" draggable={false} />
        <div><small>AI HOME</small><strong>Markdown</strong></div>
        {compact && <button className={styles.drawerClose} type="button" aria-label="关闭侧栏" title="关闭侧栏"
          ref={drawerClose} onClick={closeDrawer}><CloseOutlined /></button>}
      </div>
      {workspace}{surfaces}{library}
    </aside>
    <div className={styles.main} ref={el => { if (el) el.inert = compact && railOpen; }}>{children}</div>
  </div>;
}

export const markdownAppLayout: MarkdownLayout = { Frame: MarkdownAppFrame, appearance: 'app' };

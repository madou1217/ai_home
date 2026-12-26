import { CloseOutlined, FileMarkdownOutlined } from '@ant-design/icons';
import MarkdownEditorPanel from './MarkdownEditorPanel';
import type { MarkdownFrameProps, MarkdownLayout } from './markdown-layout';
import styles from './MarkdownStudio.module.css';

function StudioFrame({ workspace, surfaces, library, children, sidebarToggle, railOpen, compact, closeDrawer, drawerClose }: MarkdownFrameProps) {
  return <div className={styles.studio}>
    <header className={styles.toolbar}>
      {sidebarToggle}
      <div className={styles.toolbarHeading}>
        <span className={styles.toolbarTag}>SYS // STUDIO</span>
        <h1><FileMarkdownOutlined />Markdown</h1>
      </div>
      {surfaces}
      <div className={styles.workspacePicker}>{workspace}</div>
    </header>
    <div className={styles.body}>
      {compact && railOpen && <button className={styles.scrim} type="button" tabIndex={-1} aria-label="关闭侧栏遮罩" onClick={closeDrawer} />}
      <aside className={styles.library} aria-label="工作区侧栏" aria-hidden={!railOpen} ref={el => { if (el) el.inert = !railOpen; }}>
        {compact && <button className={styles.close} type="button" aria-label="关闭侧栏" ref={drawerClose} onClick={closeDrawer}><CloseOutlined /></button>}
        {library}
      </aside>
      <div className={styles.editor} ref={el => { if (el) el.inert = compact && railOpen; }}>{children}</div>
    </div>
  </div>;
}
const hudLayout: MarkdownLayout = { Frame: StudioFrame, appearance: 'hud', className: styles.hud };
export default function MarkdownStudio() {
  return <MarkdownEditorPanel layout={hudLayout} />;
}

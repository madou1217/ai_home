import { useEffect, useRef } from 'react';
import { CloseOutlined, CopyOutlined, LinkOutlined } from '@ant-design/icons';
import styles from './MarkdownSaveAsDialog.module.css';
export default function MarkdownSaveAsDialog({ choose, close }: { choose: (mode: 'copy' | 'link') => void; close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => { const dialog = ref.current; dialog?.showModal(); return () => dialog?.close(); }, []);
  return <dialog ref={ref} className={styles.dialog} aria-label="另存为" onCancel={close}>
    <header><h2>另存为</h2><button type="button" title="关闭" aria-label="关闭" onClick={close}><CloseOutlined /></button></header>
    <button type="button" onClick={() => choose('copy')}><CopyOutlined /><span><strong>独立副本</strong><small>复制到新位置，之后各自编辑。</small></span></button>
    <button type="button" onClick={() => choose('link')}><LinkOutlined /><span><strong>共享文件链接</strong><small>两个位置打开同一份内容，只保留一份正文。</small></span></button>
  </dialog>;
}

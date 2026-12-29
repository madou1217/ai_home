import { writeClipboardText } from '@/utils/clipboard';
import { useEffect, useMemo, useRef, useState } from 'react';
import LiquidSegmented from '@/components/ui/LiquidSegmented';
import { useContentMorph } from '@/hooks/use-content-morph';
import { useSpringPop } from '@/hooks/use-spring-pop';
import { CheckOutlined, CodeOutlined, CopyOutlined, DesktopOutlined, ExpandOutlined, EyeOutlined, MobileOutlined } from '@ant-design/icons';
import { message, Modal } from 'antd';
import CodeBlock from './CodeBlock';
import { normalizeHtmlPreviewDocument } from './file-preview-utils';
import { openHtmlPreviewWindow } from './html-preview-window';
import styles from './message-bubble.module.css';

const HTML_PREVIEW_SANDBOX = 'allow-scripts allow-forms allow-modals allow-popups allow-downloads';

interface Props {
  code: string;
  language?: string;
}

export default function HtmlCodeBlock({ code }: Props) {
  const [viewMode, setViewMode] = useState<'code' | 'preview'>('preview');
  const [copied, setCopied] = useState(false);
  const [previewOpen, setPreviewOpen] = useState(false);
  const bodyRef = useRef<HTMLDivElement | null>(null);
  const copyBtnRef = useRef<HTMLButtonElement | null>(null);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  useContentMorph(bodyRef, viewMode);
  useSpringPop(copyBtnRef, copied);

  useEffect(() => () => {
    if (copyTimerRef.current !== null) clearTimeout(copyTimerRef.current);
  }, []);

  const previewDoc = useMemo(() => normalizeHtmlPreviewDocument(code), [code]);
  const handleCopy = () => {
    if (copied) return;
    writeClipboardText(code).then(() => {
      setCopied(true);
      if (copyTimerRef.current !== null) clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopied(false), 1500);
    }).catch(() => message.error('复制失败，请手动选择代码'));
  };

  const handleOpenWindow = (device: 'desktop' | 'mobile') => {
    const popup = openHtmlPreviewWindow(previewDoc, {
      device,
      title: 'HTML 页面预览'
    });
    if (!popup) message.error('预览窗口被浏览器拦截，请允许弹窗后重试');
  };

  return (
    <div className={styles.htmlBlockContainer}>
      <div className={styles.htmlBlockHeader}>
        <div className={styles.htmlBlockTabs}>
          <LiquidSegmented
            options={[
              { value: 'preview', label: '预览', icon: <EyeOutlined /> },
              { value: 'code', label: '代码', icon: <CodeOutlined /> },
            ]}
            value={viewMode}
            onChange={setViewMode}
            ariaLabel="HTML 视图切换"
          />
        </div>

        <div className={styles.htmlBlockActions}>
          {viewMode === 'preview' && (
            <>
              <button
                type="button"
                className={styles.htmlBlockIconBtn}
                title="内嵌放大预览"
                aria-label="放大预览 HTML"
                onClick={() => setPreviewOpen(true)}
              >
                <ExpandOutlined />
              </button>
              <button
                type="button"
                className={styles.htmlBlockIconBtn}
                title="在 PC 窗口中预览"
                aria-label="在 PC 窗口中预览"
                onClick={() => handleOpenWindow('desktop')}
              >
                <DesktopOutlined />
              </button>
              <button
                type="button"
                className={styles.htmlBlockIconBtn}
                title="在手机窗口中预览"
                aria-label="在手机窗口中预览"
                onClick={() => handleOpenWindow('mobile')}
              >
                <MobileOutlined />
              </button>
            </>
          )}
          <button
            ref={copyBtnRef}
            type="button"
            className={copied ? styles.htmlBlockIconBtn + ' ' + styles.htmlBlockIconBtnCopied : styles.htmlBlockIconBtn}
            title={copied ? '已复制' : '复制代码'}
            aria-label={copied ? '已复制' : '复制代码'}
            onClick={handleCopy}
          >
            {copied ? <CheckOutlined /> : <CopyOutlined />}
          </button>
        </div>
      </div>

      <div ref={bodyRef} className={styles.htmlBlockBody}>
        {viewMode === 'preview' ? (
          <div className={styles.htmlPreviewStage}>
            <iframe
              className={styles.htmlPreviewFrame}
              title="HTML Preview"
              sandbox={HTML_PREVIEW_SANDBOX}
              srcDoc={previewDoc}
            />
          </div>
        ) : (
          <CodeBlock code={code} language="html" className={styles.embeddedCodeBlock} />
        )}
      </div>

      <Modal
        open={previewOpen}
        onCancel={() => setPreviewOpen(false)}
        footer={null}
        width="min(1280px, 94vw)"
        title="HTML 页面预览"
        destroyOnClose
      >
        <div className={styles.htmlModalStage}>
          <iframe
            className={styles.htmlPreviewFrame}
            title="HTML Preview Expanded"
            sandbox={HTML_PREVIEW_SANDBOX}
            srcDoc={previewDoc}
          />
        </div>
      </Modal>
    </div>
  );
}

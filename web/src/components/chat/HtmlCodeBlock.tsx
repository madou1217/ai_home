import { writeClipboardText } from '@/utils/clipboard';
import { useMemo, useRef, useState } from 'react';
import LiquidSegmented from '@/components/ui/LiquidSegmented';
import { useContentMorph } from '@/hooks/use-content-morph';
import { useSpringPop } from '@/hooks/use-spring-pop';
import { CodeOutlined, DesktopOutlined, EyeOutlined, MobileOutlined } from '@ant-design/icons';
import { message } from 'antd';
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
  const bodyRef = useRef<HTMLDivElement | null>(null);
  const copyBtnRef = useRef<HTMLButtonElement | null>(null);
  useContentMorph(bodyRef, viewMode);
  useSpringPop(copyBtnRef, copied);

  const previewDoc = useMemo(() => normalizeHtmlPreviewDocument(code), [code]);
  const handleCopy = () => {
    if (copied) return;
    writeClipboardText(code).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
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
                className={styles.htmlBlockActionBtn}
                title="在 PC 窗口中预览"
                onClick={() => handleOpenWindow('desktop')}
              >
                <DesktopOutlined /> PC 弹窗
              </button>
              <button
                type="button"
                className={styles.htmlBlockActionBtn}
                title="在手机窗口中预览"
                onClick={() => handleOpenWindow('mobile')}
              >
                <MobileOutlined /> 手机弹窗
              </button>
            </>
          )}
          <button
            ref={copyBtnRef}
            type="button"
            className={styles.htmlBlockActionBtn}
            onClick={handleCopy}
          >
            {copied ? '已复制' : '复制代码'}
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
    </div>
  );
}

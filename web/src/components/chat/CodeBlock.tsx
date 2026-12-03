import { memo, useState, useCallback, useMemo, type ReactNode } from 'react';
import { CopyOutlined, CheckOutlined } from '@ant-design/icons';
import { message } from 'antd';
import styles from './message-bubble.module.css';
import { writeClipboardText } from '@/utils/clipboard';

interface Props {
  code: string;
  language?: string;
  className?: string;
  children?: ReactNode;
}

export const CodeBlock = memo(function CodeBlock({
  code,
  language = '',
  className = '',
  children,
}: Props) {
  const [copied, setCopied] = useState(false);
  const cleanCode = useMemo(() => String(code || '').trimEnd(), [code]);

  const onCopy = useCallback(() => {
    if (copied || !cleanCode) return;
    writeClipboardText(cleanCode).then(() => {
      setCopied(true);
      message.success('代码已复制', 1);
      window.setTimeout(() => setCopied(false), 2000);
    }).catch(() => {
      message.error('复制失败，请手动选择代码');
    });
  }, [cleanCode, copied]);

  const displayLang = useMemo(() => {
    const raw = String(language || '').toLowerCase().trim();
    if (!raw) return 'text';
    return raw;
  }, [language]);

  return (
    <div className={`${styles.codeBlockWrapper} ${className}`}>
      <div className={styles.codeBlockHeader}>
        <span className={styles.codeBlockLanguage}>{displayLang}</span>
        <button
          type="button"
          className={styles.codeBlockCopyBtn}
          onClick={onCopy}
          aria-label="复制代码"
          title="复制代码"
        >
          {copied ? (
            <>
              <CheckOutlined className={`${styles.codeBlockCopyIcon} ${styles.codeBlockCopyIconDone}`} />
              <span>已复制</span>
            </>
          ) : (
            <>
              <CopyOutlined className={styles.codeBlockCopyIcon} />
              <span>复制</span>
            </>
          )}
        </button>
      </div>
      <pre className={styles.codeBlockContent}>
        <code>{children ?? cleanCode}</code>
      </pre>
    </div>
  );
});

export default CodeBlock;

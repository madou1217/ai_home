import { lazy, memo, Suspense, useState, useCallback, useMemo, type ReactNode } from 'react';
import { CopyOutlined, CheckOutlined } from '@ant-design/icons';
import { message } from 'antd';
import styles from './message-bubble.module.css';
import { writeClipboardText } from '@/utils/clipboard';

const HighlightedCode = lazy(() => import('@/components/code/HighlightedCode'));

interface Props {
  code: string;
  language?: string;
  className?: string;
  variant?: 'hud' | 'document';
  children?: ReactNode;
}

// 围栏语言标签用可读名称；未收录的保持原样（CSS 统一大写显示）。
const languageLabels: Record<string, string> = {
  ts: 'TypeScript', tsx: 'TypeScript', js: 'JavaScript', jsx: 'JavaScript',
  py: 'Python', rb: 'Ruby', rs: 'Rust', go: 'Go', sh: 'Shell', bash: 'Bash',
  zsh: 'Zsh', yml: 'YAML', yaml: 'YAML', json: 'JSON', jsonc: 'JSONC',
  md: 'Markdown', html: 'HTML', css: 'CSS', scss: 'SCSS', sql: 'SQL',
  cpp: 'C++', c: 'C', cs: 'C#', java: 'Java', kt: 'Kotlin', swift: 'Swift',
  php: 'PHP', ps1: 'PowerShell', dockerfile: 'Dockerfile', makefile: 'Makefile',
  toml: 'TOML', ini: 'INI', diff: 'Diff', http: 'HTTP', graphql: 'GraphQL',
  vue: 'Vue', svelte: 'Svelte', tex: 'LaTeX', proto: 'Protobuf', text: 'Text'
};

export const CodeBlock = memo(function CodeBlock({
  code,
  language = '',
  className = '',
  variant = 'hud',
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
    return languageLabels[raw] || raw;
  }, [language]);

  return (
    <div className={`${styles.codeBlockWrapper} ${className}`} data-variant={variant}>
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
        <code>
          {children ?? (
            <Suspense fallback={cleanCode}>
              <HighlightedCode body={cleanCode} language={language} skin={variant} />
            </Suspense>
          )}
        </code>
      </pre>
    </div>
  );
});

export default CodeBlock;

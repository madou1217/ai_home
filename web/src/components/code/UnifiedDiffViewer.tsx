import { memo, useEffect, useMemo, useState } from 'react';
import type { HLJSApi } from 'highlight.js';
import { getPreviewLanguage } from '@/components/chat/file-preview-utils';
import { escapeHtml, highlightSingleLineHtml, loadHighlighter, normalizeLanguage } from './highlight-engine';
import type { SyntaxSkin } from './HighlightedCode';
import './syntax-skins.css';
import styles from './code-viewers.module.css';

interface Props {
  diff: string;
  filePath?: string;
  softWrap?: boolean;
  skin?: SyntaxSkin;
  showHeader?: boolean;
  emptyText?: string;
}

type DiffRow =
  | { kind: 'meta'; text: string }
  | { kind: 'hunk'; text: string }
  | { kind: 'add'; oldNo: ''; newNo: number; text: string }
  | { kind: 'del'; oldNo: number; newNo: ''; text: string }
  | { kind: 'ctx'; oldNo: number; newNo: number; text: string };

interface ParsedDiff {
  rows: DiffRow[];
  additions: number;
  deletions: number;
  hunks: number;
}

function parseUnifiedDiff(raw: string): ParsedDiff {
  const normalized = String(raw || '').replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  if (!normalized.trim()) return { rows: [], additions: 0, deletions: 0, hunks: 0 };

  const lines = normalized.split('\n');
  const rows: DiffRow[] = [];
  let oldLine = 0;
  let newLine = 0;
  let inHunk = false;
  let additions = 0;
  let deletions = 0;
  let hunks = 0;

  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i];
    if (i === lines.length - 1 && line === '') continue;

    if (line.startsWith('@@')) {
      const match = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
      if (match) {
        oldLine = Number(match[1]);
        newLine = Number(match[2]);
      }
      inHunk = true;
      hunks += 1;
      rows.push({ kind: 'hunk', text: line });
      continue;
    }

    if (
      !inHunk
      || line.startsWith('diff --git ')
      || line.startsWith('index ')
      || line.startsWith('new file mode')
      || line.startsWith('deleted file mode')
      || line.startsWith('--- ')
      || line.startsWith('+++ ')
      || line.startsWith('rename ')
      || line.startsWith('similarity ')
      || line.startsWith('Binary files ')
      || line.startsWith('\\ No newline')
    ) {
      if (line.startsWith('\\ No newline')) {
        rows.push({ kind: 'meta', text: line });
        continue;
      }
      if (line.startsWith('diff --git ')) {
        inHunk = false;
      }
      rows.push({ kind: 'meta', text: line });
      continue;
    }

    if (line.startsWith('+')) {
      additions += 1;
      rows.push({ kind: 'add', oldNo: '', newNo: newLine, text: line.slice(1) });
      newLine += 1;
    } else if (line.startsWith('-')) {
      deletions += 1;
      rows.push({ kind: 'del', oldNo: oldLine, newNo: '', text: line.slice(1) });
      oldLine += 1;
    } else {
      const text = line.startsWith(' ') ? line.slice(1) : line;
      rows.push({ kind: 'ctx', oldNo: oldLine, newNo: newLine, text });
      oldLine += 1;
      newLine += 1;
    }
  }

  return { rows, additions, deletions, hunks };
}

/** 统一 Diff 查看器：双栏行号 + +/- 着色 + 按文件路径复用 highlight-engine 语法高亮。 */
export default memo(function UnifiedDiffViewer({
  diff,
  filePath = '',
  softWrap = false,
  skin = 'hud',
  showHeader = true,
  emptyText = '无差异内容',
}: Props) {
  const [hljs, setHljs] = useState<HLJSApi | null>(null);
  const language = useMemo(() => (filePath ? getPreviewLanguage(filePath) : 'text'), [filePath]);
  const parsed = useMemo(() => parseUnifiedDiff(diff), [diff]);
  const shouldColorTokens = normalizeLanguage(language) !== 'text' && parsed.rows.length > 0 && parsed.rows.length <= 2500;

  useEffect(() => {
    if (!shouldColorTokens) return;
    let live = true;
    loadHighlighter()
      .then((api) => {
        if (live) setHljs(api);
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [shouldColorTokens]);

  if (!parsed.rows.length) {
    return <div className={styles.diffNotice}>{emptyText}</div>;
  }

  const renderCode = (text: string) => {
    if (!hljs || !shouldColorTokens) return escapeHtml(text);
    return highlightSingleLineHtml(hljs, text, language);
  };

  return (
    <div
      className={`${styles.diffViewer} aih-syntax ${softWrap ? styles.softWrap : styles.noWrap}`}
      data-syntax-skin={skin}
    >
      {showHeader ? (
        <div className={styles.viewerHeader}>
          <div className={styles.viewerStats}>
            {parsed.additions > 0 ? <span className={`${styles.statBadge} ${styles.statAdd}`}>+{parsed.additions}</span> : null}
            {parsed.deletions > 0 ? <span className={`${styles.statBadge} ${styles.statDel}`}>-{parsed.deletions}</span> : null}
            <span className={styles.statBadge}>{parsed.hunks} HUNK</span>
            {language && language !== 'text' ? <span className={styles.statBadge}>{language}</span> : null}
          </div>
        </div>
      ) : null}
      <div className={styles.viewerScroller}>
        <table className={styles.codeTable} role="presentation">
          <tbody>
            {parsed.rows.map((row, index) => {
              if (row.kind === 'hunk') {
                return (
                  <tr key={index} className={styles.diffHunkRow}>
                    <td colSpan={4}>{row.text}</td>
                  </tr>
                );
              }
              if (row.kind === 'meta') {
                return (
                  <tr key={index} className={styles.diffMetaRow}>
                    <td colSpan={4}>{row.text}</td>
                  </tr>
                );
              }
              const rowClass = row.kind === 'add'
                ? styles.diffRowAdd
                : row.kind === 'del'
                  ? styles.diffRowDel
                  : styles.diffRowCtx;
              const sign = row.kind === 'add' ? '+' : row.kind === 'del' ? '-' : ' ';
              return (
                <tr key={index} className={rowClass}>
                  <td className={styles.diffLineNo}>{row.oldNo}</td>
                  <td className={styles.diffLineNo}>{row.newNo}</td>
                  <td className={styles.diffSign}>{sign}</td>
                  <td
                    className={styles.diffText}
                    dangerouslySetInnerHTML={{ __html: renderCode(row.text) || ' ' }}
                  />
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
});

import { memo, useEffect, useMemo, useState } from 'react';
import type { HLJSApi } from 'highlight.js';
import {
  escapeHtml,
  highlightCodeLines,
  loadHighlighter,
  shouldHighlight,
} from './highlight-engine';
import type { SyntaxSkin } from './HighlightedCode';
import './syntax-skins.css';
import styles from './code-viewers.module.css';

interface Props {
  content: string;
  language: string;
  softWrap?: boolean;
  skin?: SyntaxSkin;
  showLineNumbers?: boolean;
}

/** 统一源码查看器：带行号 + 跨行 balanced HTML 语法着色 + HUD/Document 皮肤。 */
export default memo(function CodeSourceViewer({
  content,
  language,
  softWrap = true,
  skin = 'hud',
  showLineNumbers = true,
}: Props) {
  const [hljs, setHljs] = useState<HLJSApi | null>(null);
  const normalized = useMemo(() => String(content ?? '').replace(/\r\n/g, '\n').replace(/\r/g, '\n'), [content]);
  const needsHighlight = shouldHighlight(normalized, language);

  useEffect(() => {
    if (!needsHighlight) return;
    let live = true;
    loadHighlighter()
      .then((api) => {
        if (live) setHljs(api);
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [needsHighlight]);

  const lines = useMemo(() => {
    if (hljs && needsHighlight) {
      return highlightCodeLines(hljs, normalized, language);
    }
    return normalized.split('\n').map(escapeHtml);
  }, [hljs, needsHighlight, normalized, language]);

  return (
    <div
      className={`${styles.sourceViewer} aih-syntax ${softWrap ? styles.softWrap : styles.noWrap}`}
      data-syntax-skin={skin}
    >
      <div className={styles.viewerScroller}>
        <table className={styles.codeTable} role="presentation">
          <tbody>
            {lines.map((lineHtml, index) => (
              <tr key={index} className={styles.codeRow}>
                {showLineNumbers ? <td className={styles.lineNo}>{index + 1}</td> : null}
                <td
                  className={styles.codeLine}
                  dangerouslySetInnerHTML={{ __html: lineHtml || ' ' }}
                />
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
});

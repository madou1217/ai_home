import { memo, useMemo, type CSSProperties, type ReactNode } from 'react';
import { ExportOutlined, FileTextOutlined, ReadOutlined } from '@ant-design/icons';
import { basenameLike } from './file-reference-utils';
import EventBlock from './EventBlock';
import styles from './MemoryCitationBlock.module.css';

interface MemoryCitation {
  path: string;
  lines: string;
  note: string;
}

interface Props {
  value: string;
  onOpenFile?: (path: string, options?: { source?: string }) => void;
}

const CITATION_ENTRY_PATTERN = /^(.+):(\d+(?:-\d+)?)\|note=\[(.*)\]$/;

function decodeCitationEntities(value: string) {
  let current = String(value || '');
  for (let index = 0; index < 2; index += 1) {
    const next = current
      .replace(/&lt;/g, '<')
      .replace(/&gt;/g, '>')
      .replace(/&amp;/g, '&');
    if (next === current) break;
    current = next;
  }
  return current;
}

function isOpenCitationEntriesTag(line: string) {
  return /^<citation_entries(?:\s+[^>]*)?>$/i.test(line.trim());
}

function isCloseCitationEntriesTag(line: string) {
  return /^<\/citation_entries>$/i.test(line.trim());
}

function pushCitationLine(citations: MemoryCitation[], line: string) {
  const match = line.trim().match(CITATION_ENTRY_PATTERN);
  if (!match) return;
  citations.push({ path: match[1].trim(), lines: match[2], note: match[3].trim() });
}

// 解析 Codex 记忆引用协议，只消费 citation_entries，忽略 rollout_ids 等非展示字段。
function parseMemoryCitations(value: string): MemoryCitation[] {
  const citations: MemoryCitation[] = [];
  const lines = decodeCitationEntities(value).split('\n');
  let inEntries = false;
  let sawEntriesSection = false;

  for (const line of lines) {
    if (isOpenCitationEntriesTag(line)) {
      inEntries = true;
      sawEntriesSection = true;
      continue;
    }
    if (isCloseCitationEntriesTag(line)) {
      inEntries = false;
      continue;
    }
    if (!inEntries || !line.trim()) continue;
    pushCitationLine(citations, line);
  }

  if (citations.length > 0 || sawEntriesSection) return citations;

  for (const line of lines) {
    pushCitationLine(citations, line);
  }

  return citations;
}

// 后端按 codex-memory source 解析 memories 根目录，相对路径不能提前拼成当前项目路径。
function normalizeMemoryCitationPath(citationPath: string) {
  const text = String(citationPath || '').trim();
  if (!text) return '';
  if (text.startsWith('/') || text.startsWith('~')) return text;

  const parts = text
    .replace(/\\/g, '/')
    .replace(/^\.\//, '')
    .split('/')
    .filter(Boolean);

  if (parts.length < 1 || parts.some((part) => part === '.' || part === '..')) return text;
  return parts.join('/');
}

// 仅从路径本身推导来源目录徽章（不虚构来源类别），多来源计数按完整父目录区分。
function sourceDirectory(citationPath: string) {
  const normalized = normalizeMemoryCitationPath(citationPath).replace(/\\/g, '/');
  const parts = normalized.split('/').filter(Boolean);
  if (parts.length >= 2) {
    const parent = parts[parts.length - 2];
    return { label: parent, key: parts.slice(0, -1).join('/'), title: parts.slice(0, -1).join('/') };
  }
  return { label: '根目录', key: '.', title: normalized || '根目录' };
}

function MemoryCitationBlock({ value, onOpenFile }: Props) {
  const citations = useMemo(() => parseMemoryCitations(value), [value]);
  const hasParseFallback = citations.length === 0 && String(value || '').trim().length > 0;
  const title = hasParseFallback ? '记忆引用原文' : '记忆引用';

  const { sourceCount, preview } = useMemo(() => {
    if (hasParseFallback) {
      const firstLine = String(value || '').split('\n').find((line) => line.trim()) || '';
      return {
        sourceCount: 0,
        preview: <span className={styles.previewFallback}>{firstLine.trim()}</span>
      };
    }
    const dirKeys = new Set(citations.map((item) => sourceDirectory(item.path).key));
    const shown = citations.slice(0, 2);
    const chips: ReactNode[] = shown.map((item, index) => {
      const name = basenameLike(item.path) || item.path;
      return (
        <span key={`${item.path}-${index}`} className={styles.previewChip} title={item.path}>
          <FileTextOutlined aria-hidden="true" />
          <span className={styles.previewChipText}>{name}</span>
        </span>
      );
    });
    if (citations.length > shown.length) {
      chips.push(
        <span key="more" className={styles.previewMore}>+{citations.length - shown.length}</span>
      );
    }
    return { sourceCount: dirKeys.size, preview: <span className={styles.previewWrap}>{chips}</span> };
  }, [citations, hasParseFallback, value]);

  const meta = hasParseFallback
    ? undefined
    : (
      <span className={styles.metaText}>
        {citations.length} 条引用{sourceCount > 1 ? ` · ${sourceCount} 个来源` : ''}
      </span>
    );

  return (
    <EventBlock
      tone="memory"
      icon={<ReadOutlined />}
      title={title}
      preview={preview}
      meta={meta}
      aria-label="记忆引用"
    >
      {hasParseFallback ? (
        <div className={styles.rawCard}><pre className={styles.raw}>{value}</pre></div>
      ) : (
        <div className={styles.list}>
          {citations.map((citation, index) => {
            const memoryPath = normalizeMemoryCitationPath(citation.path);
            const fileName = basenameLike(citation.path) || citation.path;
            const source = sourceDirectory(citation.path);

            return (
              <div
                key={`${citation.path}:${citation.lines}:${index}`}
                className={styles.item}
                style={{ '--item-delay': `${Math.min(index, 6) * 24}ms` } as CSSProperties}
              >
                <div className={styles.itemHead}>
                  {onOpenFile ? (
                    <button
                      type="button"
                      className={styles.fileBtn}
                      title={`打开 ${memoryPath}`}
                      onClick={() => onOpenFile(memoryPath, { source: 'codex-memory' })}
                    >
                      <span className={styles.fileIcon} aria-hidden="true"><FileTextOutlined /></span>
                      <span className={styles.fileName}>{fileName}</span>
                      <ExportOutlined className={styles.openIcon} aria-hidden="true" />
                    </button>
                  ) : (
                    <span className={styles.fileStatic}>
                      <span className={styles.fileIcon} aria-hidden="true"><FileTextOutlined /></span>
                      <span className={styles.fileName}>{fileName}</span>
                    </span>
                  )}
                  <span className={styles.badges}>
                    <span className={styles.sourceBadge} title={source.title}>{source.label}</span>
                    <span className={styles.lineBadge}>L{citation.lines}</span>
                  </span>
                </div>
                {citation.note ? <div className={styles.note}>{citation.note}</div> : null}
              </div>
            );
          })}
        </div>
      )}
    </EventBlock>
  );
}

export default memo(MemoryCitationBlock);

import { memo, useCallback, useState } from 'react';
import {
  CheckOutlined,
  CodeOutlined,
  CopyOutlined,
  FileSearchOutlined
} from '@ant-design/icons';
import { message as toast } from 'antd';
import Reveal from '@/components/ui/Reveal';
import { StatusBadge } from './EventBlock';
import CodeBlock from './CodeBlock';
import MessageMarkdown from './MessageMarkdown';
import type { StructuredJsonSummary } from './structured-json';
import { writeClipboardText } from '@/utils/clipboard';
import styles from './StructuredJsonBlock.module.css';

interface Props {
  payload: StructuredJsonSummary;
  mdComponents?: any;
  mobile?: boolean;
}

function StructuredJsonBlock({ payload, mdComponents, mobile = false }: Props) {
  const [showRaw, setShowRaw] = useState(!payload.isSemanticReport);
  const [copiedJson, setCopiedJson] = useState(false);
  const [copiedChipKey, setCopiedChipKey] = useState<string | null>(null);

  const handleCopyJson = useCallback(() => {
    if (copiedJson) return;
    writeClipboardText(payload.formattedJson).then(() => {
      setCopiedJson(true);
      toast.success('JSON 已复制', 1);
      window.setTimeout(() => setCopiedJson(false), 1800);
    }).catch(() => {
      toast.error('复制失败');
    });
  }, [copiedJson, payload.formattedJson]);

  const handleCopyChip = useCallback((key: string, value: string) => {
    writeClipboardText(value).then(() => {
      setCopiedChipKey(key);
      toast.success(`已复制 ${key}`, 1);
      window.setTimeout(() => setCopiedChipKey((cur) => (cur === key ? null : cur)), 1600);
    }).catch(() => {
      toast.error('复制失败');
    });
  }, []);

  if (!payload.isSemanticReport) {
    const label = payload.kind === 'array' ? `JSON · ${payload.count} 项` : `JSON · ${payload.count} 个字段`;
    return (
      <section className={`${styles.card}${mobile ? ` ${styles.dense}` : ''}`} aria-label={label}>
        <header className={styles.header}>
          <span className={styles.icon} aria-hidden="true"><CodeOutlined /></span>
          <span className={styles.title}>{label}</span>
          <span className={styles.spacer} />
          <div className={styles.headerActions}>
            <button type="button" className={styles.actionBtn} onClick={handleCopyJson}>
              {copiedJson ? <CheckOutlined /> : <CopyOutlined />}
              <span>{copiedJson ? '已复制' : '复制 JSON'}</span>
            </button>
          </div>
        </header>
        <div className={styles.rawWrapStandalone}>
          <CodeBlock code={payload.formattedJson} language="json" />
        </div>
      </section>
    );
  }

  const cardTitle = payload.verdict ? '评审结论' : '结构化结果';

  return (
    <section className={`${styles.card}${mobile ? ` ${styles.dense}` : ''}`} aria-label={cardTitle}>
      <header className={styles.header}>
        <span className={styles.icon} aria-hidden="true"><FileSearchOutlined /></span>
        <span className={styles.title}>{cardTitle}</span>
        {payload.verdict ? (
          <span title={`${payload.verdict.key}: ${payload.verdict.rawValue}`}>
            <StatusBadge label={payload.verdict.label} tone={payload.verdict.tone} />
          </span>
        ) : null}
        <span className={styles.spacer} />
        <div className={styles.headerActions}>
          <button
            type="button"
            className={styles.actionBtn}
            data-active={showRaw ? 'true' : 'false'}
            aria-expanded={showRaw}
            onClick={() => setShowRaw((prev) => !prev)}
          >
            <CodeOutlined />
            <span>{showRaw ? '隐藏 JSON' : '原始 JSON'}</span>
          </button>
          <button type="button" className={styles.actionBtn} onClick={handleCopyJson}>
            {copiedJson ? <CheckOutlined /> : <CopyOutlined />}
            <span>{copiedJson ? '已复制' : '复制'}</span>
          </button>
        </div>
      </header>

      {payload.metaChips.length > 0 ? (
        <div className={styles.metaRow}>
          {payload.metaChips.map((chip) => {
            const isCopied = copiedChipKey === chip.key;
            if (chip.copyable) {
              return (
                <button
                  key={chip.key}
                  type="button"
                  className={`${styles.metaChip} ${styles.metaChipCopy}`}
                  title={`${chip.key}: ${chip.value}（点击复制）`}
                  onClick={() => handleCopyChip(chip.key, chip.value)}
                >
                  <span className={styles.metaKey}>{chip.key}</span>
                  <span className={styles.metaVal}>{chip.displayValue}</span>
                  {isCopied ? <CheckOutlined /> : <CopyOutlined />}
                </button>
              );
            }
            return (
              <span key={chip.key} className={styles.metaChip} title={`${chip.key}: ${chip.value}`}>
                <span className={styles.metaKey}>{chip.key}</span>
                <span className={styles.metaVal}>{chip.displayValue}</span>
              </span>
            );
          })}
        </div>
      ) : null}

      {payload.proseFields.length > 0 || payload.listFields.length > 0 ? (
        <div className={styles.body}>
          {payload.proseFields.map((field) => (
            <div key={field.key}>
              {payload.proseFields.length > 1 ? <div className={styles.sectionLabel}>{field.label}</div> : null}
              <div className={styles.prose}>
                <MessageMarkdown value={field.value} components={mdComponents} forceMarkdown />
              </div>
            </div>
          ))}
          {payload.listFields.map((field) => (
            <div key={field.key}>
              <div className={styles.sectionLabel}>{field.label}</div>
              <ul className={styles.list}>
                {field.items.map((item, idx) => (
                  <li key={`${field.key}-${idx}`}>{item}</li>
                ))}
              </ul>
            </div>
          ))}
        </div>
      ) : null}

      <Reveal open={showRaw} keepMounted={false}>
        <div className={styles.rawWrap}>
          <CodeBlock code={payload.formattedJson} language="json" />
        </div>
      </Reveal>
    </section>
  );
}

export default memo(StructuredJsonBlock);

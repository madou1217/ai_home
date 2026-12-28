import { memo, useEffect, useMemo, useRef, type ReactNode } from 'react';
import { BulbOutlined } from '@ant-design/icons';
import MessageMarkdown from './MessageMarkdown';
import EventBlock from './EventBlock';
import { useThrottledVisualUpdate } from './use-throttled-visual-update';
import evt from './EventBlock.module.css';
import styles from './ThinkingBlock.module.css';

interface Props {
  value: string;
  mobile?: boolean;
  components?: any;
  running?: boolean;
  meta?: ReactNode;
}

function firstLine(text: string): string {
  const newline = text.indexOf('\n');
  return newline === -1 ? text : text.slice(0, newline);
}

function latestLine(text: string): string {
  const visible = text.trimEnd();
  const newline = visible.lastIndexOf('\n');
  return newline === -1 ? visible : visible.slice(newline + 1);
}

function ThinkingBlock({ value, mobile = false, components, running = false, meta }: Props) {
  const summaryRef = useRef<HTMLSpanElement>(null);
  const bodyScrollRef = useRef<HTMLDivElement>(null);
  const raw = String(value || '');
  const hasContent = Boolean(raw.trim());

  // 流式运行状态显示最新一行，并向右平滑滚动跟随；结束后显示首行概括
  const summary = useMemo(() => {
    if (!hasContent) return '正在深度思考…';
    return running ? latestLine(raw) : firstLine(raw);
  }, [hasContent, raw, running]);

  const scheduleSummaryScroll = useThrottledVisualUpdate(() => {
    const element = summaryRef.current;
    if (element) {
      element.scrollLeft = running ? element.scrollWidth - element.clientWidth : 0;
    }
    const body = bodyScrollRef.current;
    if (body && running) {
      const distanceFromBottom = body.scrollHeight - body.scrollTop - body.clientHeight;
      if (distanceFromBottom <= 48) {
        body.scrollTop = body.scrollHeight;
      }
    }
  });

  useEffect(() => {
    scheduleSummaryScroll();
  }, [raw, running, scheduleSummaryScroll, summary]);

  const previewNode = (
    <span
      ref={summaryRef}
      className={`${styles.previewText}${running ? ` ${styles.previewTextRunning}` : ''}`}
      style={{ textOverflow: running ? 'clip' : 'ellipsis' }}
    >
      {summary}
    </span>
  );

  return (
    <EventBlock
      tone="thinking"
      icon={<BulbOutlined />}
      title="思考"
      preview={previewNode}
      dense={mobile}
      meta={meta}
      running={running}
      collapsible={hasContent}
      status={running ? { label: '思考中', tone: 'running', dot: true } : undefined}
      aria-label="思考过程"
    >
      {hasContent ? (
        <div ref={bodyScrollRef} className={`${evt.prose} ${evt.scroll}`}>
          <MessageMarkdown value={value} components={components} forceMarkdown />
          {running ? <span className={styles.caret} aria-hidden="true" /> : null}
        </div>
      ) : running ? (
        <div className={styles.emptyThinkingBody}>
          <span className={styles.wave} aria-hidden="true">
            <i />
            <i />
            <i />
          </span>
          <span>正在组织推理链…</span>
        </div>
      ) : null}
    </EventBlock>
  );
}

export default memo(ThinkingBlock);

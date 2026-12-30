import { memo, useMemo, useRef, useState } from 'react';
import { Tooltip, Popover } from 'antd';
import { DashboardOutlined, CompressOutlined } from '@ant-design/icons';
import type { ChatMessage } from '@/types';
import { useSpringPop } from '@/hooks/use-spring-pop';
import {
  computeContextStats,
  CONTEXT_CRITICAL_THRESHOLD_PERCENT,
  DEFAULT_CONTEXT_MAX_TOKENS,
  formatCompactTokens,
} from './context-meter-stats';
import styles from './composer/composer.module.css';

interface Props {
  messages: ChatMessage[];
  maxTokens?: number; // 默认 128k / 200k
  usedTokens?: number;
  onCompactSuggest?: () => void;
  showLabel?: boolean;
  unknown?: boolean;
  stale?: boolean;
  compacting?: boolean;
}

const RADIUS = 6;
const CIRCUMFERENCE = 2 * Math.PI * RADIUS;

export const ContextMeter = memo(function ContextMeter({
  messages,
  maxTokens = DEFAULT_CONTEXT_MAX_TOKENS,
  usedTokens,
  onCompactSuggest,
  showLabel = false,
  unknown = false,
  stale = false,
  compacting = false,
}: Props) {
  const [open, setOpen] = useState(false);
  const triggerRef = useRef<HTMLButtonElement>(null);
  useSpringPop(triggerRef, open);

  const stats = useMemo(() => computeContextStats(messages, maxTokens, usedTokens), [maxTokens, messages, usedTokens]);
  const approximate = usedTokens === undefined ? '~' : '';

  if (stats.usedTokens <= 0 && !unknown && !stale && !compacting && !onCompactSuggest) return null;

  const strokeColor = stats.isCritical
    ? 'var(--color-danger)'
    : stats.isWarning
    ? 'var(--color-warning)'
    : 'var(--color-accent)';

  const content = (
    <div className={styles.contextMeterPopover}>
      <div className={styles.contextMeterHeader}>
        <span className={styles.contextMeterTitle}>
          <DashboardOutlined /> 上下文占用
        </span>
        <span className={styles.contextMeterHeaderMeta}>
          <span
            className={styles.contextMeterPercent}
            data-level={compacting || stale || unknown ? undefined : stats.isCritical ? 'danger' : stats.isWarning ? 'warning' : 'ok'}
          >
            {compacting ? '…' : stale || unknown ? '—' : `${stats.percent}%`}
          </span>
        </span>
      </div>

      {!unknown && !stale ? (
        <>
          <div className={styles.contextMeterBarBg} role="img" aria-label={`上下文分段占比 ${approximate}${stats.percent}%`}>
            <div className={styles.contextMeterSegments}>
              {stats.breakdownSegments.map((seg) => (
                <span
                  key={seg.key}
                  className={styles.contextMeterSegment}
                  style={{
                    width: `${Math.max(0.6, seg.percent)}%`,
                    background: seg.color,
                  }}
                />
              ))}
            </div>
            <span
              className={styles.contextMeterThresholdTick}
              style={{ left: `${CONTEXT_CRITICAL_THRESHOLD_PERCENT}%` }}
              title={`高水位压缩参考线 ${CONTEXT_CRITICAL_THRESHOLD_PERCENT}%`}
              aria-hidden="true"
            />
          </div>
          <div className={styles.contextMeterNumbers}>
            <span>已用 {approximate}{formatCompactTokens(stats.usedTokens)} tok</span>
            <span>总量 {formatCompactTokens(stats.contextWindow)} tok</span>
          </div>
          {stats.segments.length > 0 ? (
            <ul className={styles.contextMeterLegend} aria-label="上下文构成明细">
              {stats.segments.map((seg) => (
                <li key={seg.key} className={styles.contextMeterLegendRow}>
                  <span className={styles.contextMeterLegendLabel}>
                    <i
                      className={styles.contextMeterDot}
                      style={{ background: seg.color }}
                      aria-hidden="true"
                    />
                    <span>{seg.label}</span>
                  </span>
                  <span className={styles.contextMeterLegendValue}>
                    {seg.key === 'free' ? '' : approximate}{formatCompactTokens(seg.tokens)}
                    <small>{Math.round(seg.percent)}%</small>
                  </span>
                </li>
              ))}
            </ul>
          ) : null}
        </>
      ) : null}

      {compacting ? <div className={styles.contextMeterNumbers}>正在压缩当前上下文…</div>
        : stale ? <div className={styles.contextMeterNumbers}>上下文已压缩，下一轮收到用量后更新占用</div>
        : unknown ? <div className={styles.contextMeterNumbers}>运行环境尚未返回上下文用量</div> : null}

      {onCompactSuggest ? (
        <div className={styles.contextMeterWarning} data-warning={stats.isWarning || undefined}>
          {stats.isWarning ? <span>占用已达 {stats.percent}% 高水位</span> : null}
          <button
            type="button"
            className={styles.contextCompactBtn}
            onClick={() => {
              setOpen(false);
              onCompactSuggest();
            }}
          >
            <CompressOutlined /> 压缩当前上下文
          </button>
        </div>
      ) : null}
    </div>
  );

  return (
    <Popover
      content={content}
      trigger="click"
      open={open}
      onOpenChange={setOpen}
      placement="topRight"
      overlayClassName={styles.contextMeterOverlay}
    >
      <Tooltip open={open ? false : undefined}
        title={compacting ? '正在压缩上下文' : stale ? '上下文已压缩，用量待更新'
        : unknown ? '上下文用量待统计' : `上下文占用 ${approximate}${stats.percent}%`}
        placement="top" mouseEnterDelay={0.3}>
        <button
          ref={triggerRef}
          type="button"
          className={styles.contextMeterTrigger}
          aria-label={compacting ? '正在压缩上下文' : stale ? '上下文已压缩，用量待更新'
            : unknown ? '上下文用量待统计' : `上下文占用 ${stats.percent}%`}
          data-labeled={showLabel || undefined}
        >
          {compacting || stale || unknown ? (
            <CompressOutlined aria-hidden="true" />
          ) : <svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true">
            <circle
              cx="8"
              cy="8"
              r={RADIUS}
              fill="none"
              style={{ stroke: 'var(--color-border)' }}
              strokeWidth="2"
            />
            <circle
              cx="8"
              cy="8"
              r={RADIUS}
              fill="none"
              className={styles.contextMeterRingProgress}
              style={{ stroke: strokeColor }}
              strokeWidth="2"
              strokeDasharray={`${(CIRCUMFERENCE * stats.percent) / 100} ${CIRCUMFERENCE}`}
              strokeLinecap="round"
              transform="rotate(-90 8 8)"
            />
          </svg>}
          {showLabel ? <span>{compacting ? '正在压缩' : stale ? '上下文已压缩'
            : unknown ? '上下文待统计' : `上下文 ${approximate}${stats.percent}%`}</span> : null}
        </button>
      </Tooltip>
    </Popover>
  );
});

export default ContextMeter;

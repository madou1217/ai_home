import type { ReactNode } from 'react';
import { useLiquidThumb } from '@/hooks/use-liquid-thumb';
import { handleSegmentedArrowKey } from '@/utils/spring-motion';
import styles from './LiquidSegmented.module.css';

export interface LiquidSegmentOption<T extends string = string> {
  value: T;
  label: ReactNode;
  icon?: ReactNode;
  ariaLabel?: string;
  title?: string;
}

export interface LiquidSegmentedProps<T extends string = string> {
  options: LiquidSegmentOption<T>[];
  value: T;
  onChange: (value: T) => void;
  ariaLabel: string;
  size?: 'md' | 'sm' | 'xs';
  className?: string;
}

/**
 * 带液态头尾分离滑块的分段开关：复用自研弹簧/Hermite 数学与方向键漫游，
 * 配色完全走 HUD token（--color-accent / --color-surface-*），支持 md / sm / xs 三档尺寸。
 */
export default function LiquidSegmented<T extends string = string>({
  options,
  value,
  onChange,
  ariaLabel,
  size = 'sm',
  className,
}: LiquidSegmentedProps<T>) {
  const activeIndex = Math.max(0, options.findIndex((opt) => opt.value === value));
  const { containerRef, thumbRef } = useLiquidThumb(activeIndex, options.length);
  const sizeClass = size === 'xs' ? styles.xs : size === 'md' ? styles.md : styles.sm;
  const rootClass = [styles.seg, sizeClass, className].filter(Boolean).join(' ');

  return (
    <div
      ref={containerRef}
      className={rootClass}
      role="group"
      aria-label={ariaLabel}
      onKeyDown={(event) => handleSegmentedArrowKey(event)}
    >
      <span ref={thumbRef} className={styles.thumb} aria-hidden="true" />
      {options.map((opt) => {
        const pressed = value === opt.value;
        return (
          <button
            key={opt.value}
            type="button"
            data-liquid-item=""
            className={styles.btn}
            aria-pressed={pressed}
            aria-label={opt.ariaLabel || (typeof opt.label === 'string' ? opt.label : undefined)}
            title={opt.title}
            onClick={() => onChange(opt.value)}
          >
            {opt.icon}
            {opt.label !== undefined && opt.label !== '' ? <span>{opt.label}</span> : null}
          </button>
        );
      })}
    </div>
  );
}

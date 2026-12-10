import { useState } from 'react';
import styles from './MarkdownEditorPanel.module.css';

function pad(value: number) {
  return String(value).padStart(2, '0');
}

// 默认只显示日期（当年省略年份），点一下展开到秒；再点回到日期。
export default function SmartTime({ value, label, className }: {
  value?: number | string | null;
  label?: string;
  className?: string;
}) {
  const [full, setFull] = useState(false);
  const date = typeof value === 'string' ? new Date(value) : typeof value === 'number' ? new Date(value) : undefined;
  if (!date || Number.isNaN(date.getTime())) return null;
  const now = new Date();
  const sameYear = date.getFullYear() === now.getFullYear();
  const day = `${sameYear ? '' : date.getFullYear() + '-'}${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
  const exact = `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
  return <button type="button" className={`${styles.smartTime} ${className || ''}`}
    title={`${label || '时间'}：${exact}`} aria-label={`${label || '时间'} ${exact}`}
    onClick={(event) => { event.stopPropagation(); setFull((value) => !value); }}>
    {label ? label + ' ' : ''}{full ? exact : day}
  </button>;
}

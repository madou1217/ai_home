import { memo, type CSSProperties, type ReactNode } from 'react';
import { Popover } from 'antd';
import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  ExclamationCircleOutlined,
  InfoCircleOutlined
} from '@ant-design/icons';
import './InlineNote.css';

export type InlineNoteTone = 'info' | 'success' | 'warning' | 'error';

export interface InlineNoteProps {
  tone?: InlineNoteTone;
  /** 主文案（13px）。 */
  children: ReactNode;
  /** 可选的补充说明，紧跟主文案之后换行显示（12px muted）。 */
  description?: ReactNode;
  /** 可选的技术诊断详情（如错误码），默认收纳在行内「详情」Popover 中，不污染主文案。 */
  detail?: ReactNode;
  /** 行尾操作（例如关闭 / 重试的文字按钮）。 */
  action?: ReactNode;
  icon?: ReactNode;
  className?: string;
  style?: CSSProperties;
}

const TONE_ICON: Record<InlineNoteTone, ReactNode> = {
  info: <InfoCircleOutlined />,
  success: <CheckCircleOutlined />,
  warning: <ExclamationCircleOutlined />,
  error: <CloseCircleOutlined />
};

/**
 * 行内提示：原生融入 HUD 玻璃语言（AGENTS.md「UI Visual Constraints」/ DESIGN.md §6）。
 * 采用抬升玻璃底 + 1px 顶部语义微光 + 圆形语义徽章，主文案保持正文高对比度，
 * 原始错误码可通过 detail 收纳进轻量 Popover。保留 role 语义供读屏器识别。
 */
export const InlineNote = memo(function InlineNote({
  tone = 'info',
  children,
  description,
  detail,
  action,
  icon,
  className,
  style
}: InlineNoteProps) {
  const role = tone === 'error' || tone === 'warning' ? 'alert' : 'note';
  const normalizedTitle = typeof children === 'string' ? children.trim() : null;
  const normalizedDesc = typeof description === 'string' ? description.trim() : null;
  const showDescription = Boolean(description) && (!normalizedTitle || !normalizedDesc || normalizedDesc !== normalizedTitle);
  return (
    <div
      className={`hos-inline-note hos-inline-note--${tone}${className ? ` ${className}` : ''}`}
      role={role}
      style={style}
    >
      <span className="hos-inline-note-badge" aria-hidden="true">{icon ?? TONE_ICON[tone]}</span>
      <div className="hos-inline-note-body">
        <span className="hos-inline-note-row">
          <span className="hos-inline-note-text">{children}</span>
          {detail ? (
            <Popover
              trigger="click"
              placement="topLeft"
              content={<div className="hos-inline-note-detail-popover">{detail}</div>}
            >
              <button type="button" className="hos-inline-note-detail-btn" aria-label="查看技术详情">
                详情
              </button>
            </Popover>
          ) : null}
        </span>
        {showDescription ? <span className="hos-inline-note-desc">{description}</span> : null}
      </div>
      {action ? <span className="hos-inline-note-action">{action}</span> : null}
    </div>
  );
});

export default InlineNote;

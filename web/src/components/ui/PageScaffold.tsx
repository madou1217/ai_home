import type { ReactNode } from 'react';
import { PageContainer } from '@ant-design/pro-components';
import { resolvePageScaffoldVisual, type PageReticleKind } from './page-scaffold-visuals';
import '../../styles/unified.css';
import './PageScaffold.css';

export interface PageScaffoldProps {
  /** 页面主标题 */
  title: ReactNode;
  /** 副标题（一句话说明，信息密度参考模型用量页） */
  subTitle?: ReactNode;
  /** 右上角操作区：所有页面级 action 只允许放这里，禁止在列表上方堆 Statistic */
  extra?: ReactNode;
  /** 紧凑的健康/状态条（Descriptions 风格），取代各页散落的 stat 卡片 */
  headerContent?: ReactNode;
  /** 主体内容，通常是若干 <SectionCard> / <ListTable> */
  children?: ReactNode;
  className?: string;
  ghost?: boolean;
  /**
   * 全屏铺满模式（如 AI 会话页）：隐藏页面标题头、去掉内容区内距、children 撑满高度，
   * 由页面自身的全高布局接管。普通文档页不要用。
   */
  fullBleed?: boolean;
  /**
   * 可选的 HUD 页面代号（与侧栏导航代号一致，如 `CONFIG` / `MODELS`），
   * 在标题上方渲染一行小号青色等宽代号 `SYS // <code>`。纯展示，不影响标题语义。
   */
  code?: string;
  /**
   * 页头空间视觉横幅模式：
   * - `auto`（默认）：有 `code` 时展示 3D 光学玻璃背景 + 领域几何准星
   * - `subtle`：保留玻璃命令栏与准星，但隐藏背景图（适合紧邻视觉 Hero 卡的页面，如仪表盘）
   * - `none`：仅使用基础页头排版
   */
  heroArt?: 'auto' | 'subtle' | 'none';
}

function PageDomainReticle({ kind }: { kind: PageReticleKind }) {
  return (
    <span className="hos-page-reticle" aria-hidden="true">
      <svg viewBox="0 0 40 40" width="38" height="38" fill="none">
        <circle cx="20" cy="20" r="17" className="hos-reticle-ring" />
        {kind === 'network' && (
          <>
            <path d="M12 16 20 11l8 5v8l-8 5-8-5v-8Z" stroke="currentColor" strokeWidth="1.2" opacity="0.7" />
            <circle cx="20" cy="11" r="1.8" fill="currentColor" />
            <circle cx="28" cy="16" r="1.6" fill="currentColor" />
            <circle cx="12" cy="16" r="1.6" fill="currentColor" />
            <circle cx="20" cy="20" r="2.2" fill="currentColor" />
            <path d="M20 11v9M12 16l8 4M28 16l-8 4M20 20v9" stroke="currentColor" strokeWidth="1" opacity="0.6" />
          </>
        )}
        {kind === 'prism' && (
          <>
            <path d="M20 9 30 27H10L20 9Z" stroke="currentColor" strokeWidth="1.35" strokeLinejoin="round" />
            <path d="M20 9v18M10 27l10-6 10 6" stroke="currentColor" strokeWidth="1" opacity="0.62" />
            <circle cx="20" cy="21" r="2" fill="currentColor" />
          </>
        )}
        {kind === 'orbit' && (
          <>
            <ellipse cx="20" cy="20" rx="11" ry="5" transform="rotate(-28 20 20)" stroke="currentColor" strokeWidth="1.15" opacity="0.8" />
            <ellipse cx="20" cy="20" rx="11" ry="5" transform="rotate(28 20 20)" stroke="currentColor" strokeWidth="1.15" opacity="0.58" />
            <circle cx="20" cy="20" r="3" fill="currentColor" />
          </>
        )}
        {kind === 'aperture' && (
          <>
            <polygon points="20,10 28,15 28,25 20,30 12,25 12,15" stroke="currentColor" strokeWidth="1.2" opacity="0.82" />
            <circle cx="20" cy="20" r="4.5" stroke="currentColor" strokeWidth="1.25" />
            <circle cx="20" cy="20" r="1.5" fill="currentColor" />
          </>
        )}
        {kind === 'gyro' && (
          <>
            <circle cx="20" cy="20" r="10.5" stroke="currentColor" strokeWidth="1.1" strokeDasharray="6 4" opacity="0.8" />
            <path d="M20 8v5M20 27v5M8 20h5M27 20h5" stroke="currentColor" strokeWidth="1.3" />
            <rect x="16.5" y="16.5" width="7" height="7" transform="rotate(45 20 20)" stroke="currentColor" strokeWidth="1.25" />
            <circle cx="20" cy="20" r="1.4" fill="currentColor" />
          </>
        )}
      </svg>
    </span>
  );
}

/**
 * 统一页面脚手架 —— 全站唯一的 PageContainer 包装。
 *
 * 标准模式采用与 Settings 相同的布局结构：
 *  - PageContainer 只渲染页头（不包裹 children）
 *  - children 作为页头的兄弟元素渲染在 .unified-page-content wrapper 内
 *  - 外层 .unified-page-wrapper 提供统一的横向内距（桌面 24px / 移动 16px）
 *  - 页头升级为切角空间玻璃命令栏（含 3D 光学玻璃背景 + 领域准星）
 */
export default function PageScaffold({
  title,
  subTitle,
  extra,
  headerContent,
  children,
  className = '',
  ghost,
  fullBleed,
  code,
  heroArt = 'auto',
}: PageScaffoldProps) {
  if (fullBleed) {
    return (
      <PageContainer
        className={['unified-page-scaffold', 'unified-page-scaffold--fullbleed', className]
          .filter(Boolean)
          .join(' ')}
        ghost
        header={{ title: '', breadcrumb: {} }}
      >
        {children}
      </PageContainer>
    );
  }
  const normalizedTitle = typeof title === 'string' ? title.trim() : null;
  const normalizedSubTitle = typeof subTitle === 'string' ? subTitle.trim() : null;
  const resolvedSubTitle =
    normalizedTitle && normalizedSubTitle && normalizedSubTitle === normalizedTitle
      ? undefined
      : subTitle;
  const useBanner = Boolean(code) && heroArt !== 'none';
  const visual = useBanner ? resolvePageScaffoldVisual(code) : null;

  const headerNode = (
    <PageContainer
      className="unified-page-scaffold"
      title={
        code ? (
          <span className={useBanner ? 'hos-page-title-row' : 'hos-page-title'}>
            {visual ? <PageDomainReticle kind={visual.reticle} /> : null}
            <span className="hos-page-title">
              <span className="hos-page-code" aria-hidden="true">SYS // {code}</span>
              <span className="hos-page-title-text">{title}</span>
            </span>
          </span>
        ) : (
          title
        )
      }
      subTitle={resolvedSubTitle}
      extra={extra}
      content={headerContent}
      ghost={ghost}
    />
  );

  return (
    <div
      className={['unified-page-wrapper', code ? 'unified-page-wrapper--coded' : '', className]
        .filter(Boolean)
        .join(' ')}
    >
      {useBanner && visual ? (
        <div
          className="hos-page-banner"
          data-banner-accent={visual.accent}
          data-banner-art={heroArt}
        >
          {heroArt === 'auto' ? (
            <div className="hos-page-banner-art" aria-hidden="true">
              <img src={visual.cover} alt="" draggable={false} />
            </div>
          ) : null}
          <span className="hos-page-banner-sweep" aria-hidden="true" />
          {headerNode}
        </div>
      ) : (
        headerNode
      )}
      <div className="unified-page-content">
        {children}
      </div>
    </div>
  );
}
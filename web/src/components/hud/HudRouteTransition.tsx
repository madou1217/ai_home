import { memo } from 'react';
import HudCube from './HudCube';
import styles from './HudRouteTransition.module.css';

interface RouteTransitionMeta {
  code: string;
  title: string;
  hint: string;
}

const ROUTE_TRANSITION_META: Record<string, RouteTransitionMeta> = {
  '/dashboard': { code: '01 · DASHBOARD', title: '智枢总台 · 仪表盘', hint: '正在同步网关健康与实时指标…' },
  '/accounts': { code: '02 · ACCOUNTS', title: '账号池管理', hint: '正在读取全量账号额度与运行态…' },
  '/chat': { code: '03.01 · CHAT', title: 'AI 会话 · Chat', hint: '正在载入对话工作区…' },
  '/work': { code: '03.02 · WORK', title: 'AI 会话 · Work', hint: '正在载入工程工作流会话…' },
  '/projects/windows': { code: '04.01 · WINDOWS', title: '会话窗口', hint: '正在同步受管终端与窗口状态…' },
  '/projects/requirements': { code: '04.02 · REQUIRE', title: '需求管理', hint: '正在加载需求看板与进度…' },
  '/usage': { code: '05 · USAGE', title: '模型用量分析', hint: '正在汇总 Token 趋势与成本分布…' },
  '/models': { code: '06 · MODELS', title: '模型目录', hint: '正在读取上游模型矩阵与能力…' },
  '/scheduled-tasks': { code: '07 · SCHEDULE', title: '计划任务', hint: '正在读取定时任务与执行日志…' },
  '/toolkit': { code: '08 · TOOLKIT', title: '开发工具与网络看台', hint: '正在同步应用看台、出口池与实时流量…' },
  '/plugins': { code: '09 · PLUGINS', title: '插件管理', hint: '正在检查插件宿主与运行状态…' },
  '/remote-desktop': { code: '10 · REMOTE', title: '远程桌面', hint: '正在建立远程桌面工作区…' },
  '/clipboard': { code: '11 · LUMEN', title: '剪贴板 Lumen', hint: '正在同步跨设备加密剪贴板历史…' },
  '/studio/image': { code: '12.01 · IMAGE', title: '灵感工坊 · AI 生图', hint: '正在载入图像创作工作台…' },
  '/studio/translation': { code: '12.02 · TRANSLATE', title: '灵感工坊 · AI 翻译', hint: '正在载入实时翻译工作台…' },
  '/studio/markdown-editor': { code: '12.03 · MD', title: 'Markdown 编辑器与待办', hint: '正在同步文档库与实时待办清单…' },
  '/servers': { code: '13 · SERVER', title: 'Server 集群', hint: '正在读取控制面连接状态…' },
  '/ssh-hosts': { code: '14 · SSH', title: 'SSH 开发机', hint: '正在加载主机拓扑与连接配置…' },
  '/browser-sessions': { code: '15 · BROWSER', title: '指纹浏览器', hint: '正在查询独立会话实例…' },
  '/settings': { code: '16 · CONFIG', title: '系统设置', hint: '正在读取运行时配置与安全策略…' },
};

export function normalizeTransitionPath(raw: string | undefined): string {
  const clean = String(raw || '/').split(/[?#]/, 1)[0].trim() || '/';
  let p = clean.startsWith('/') ? clean : `/${clean}`;
  if (p === '/ui') return '/';
  if (p.startsWith('/ui/')) p = p.slice(3);
  if (p.length > 1 && p.endsWith('/')) p = p.slice(0, -1);
  return p || '/';
}

export function resolveRouteTransitionMeta(pathname: string | undefined): RouteTransitionMeta {
  const path = normalizeTransitionPath(pathname);
  if (ROUTE_TRANSITION_META[path]) return ROUTE_TRANSITION_META[path];
  if (path.startsWith('/accounts/')) {
    return { code: '02 · ACCOUNT', title: '账号详情与额度', hint: '正在读取账号模型与配额明细…' };
  }
  if (path.startsWith('/toolkit/')) {
    return ROUTE_TRANSITION_META['/toolkit'];
  }
  return { code: 'SYS // WORKSPACE', title: 'AI HOME 工作区', hint: '正在切换视图与同步实时数据…' };
}

export interface HudPageTransitionVeilProps {
  /** 'overlay' 用于已缓存路由的丝滑过渡幕布；'chunk' 用于 Umi 懒加载模块时的占位舞台 */
  mode: 'overlay' | 'chunk';
  pathname?: string;
  exiting?: boolean;
}

/**
 * AI_HOME 页面级流光过渡舞台：
 * - 顶部 2px 流光进度激光 + 居中毛玻璃 3D 魔方与流光扫影 AI_HOME 标识 + 青瓷流云光轨
 * - 零大块 Alert、零左侧粗竖条、零布局抖动，明暗双主题自适应。
 */
export const HudPageTransitionVeil = memo(function HudPageTransitionVeil({
  mode,
  pathname,
  exiting = false,
}: HudPageTransitionVeilProps) {
  const meta = resolveRouteTransitionMeta(pathname);
  const isChunk = mode === 'chunk';

  return (
    <>
      <div
        className={[styles.topLaser, exiting ? styles.topLaserExiting : ''].filter(Boolean).join(' ')}
        aria-hidden="true"
      >
        <span
          className={[styles.topLaserBeam, isChunk ? styles.topLaserIndeterminate : ''].filter(Boolean).join(' ')}
        />
      </div>
      <div
        className={[
          isChunk ? styles.veilChunk : styles.veilOverlay,
          exiting ? styles.veilExiting : '',
        ].filter(Boolean).join(' ')}
        data-route-loading={isChunk ? 'true' : undefined}
        data-route-transition={isChunk ? undefined : (exiting ? 'exiting' : 'active')}
        role="status"
        aria-live="polite"
        aria-label={`正在切换至 ${meta.title}`}
      >
        <div className={styles.card}>
          <div className={styles.cubeStage}>
            <svg className={styles.halo} viewBox="0 0 96 96" aria-hidden="true">
              <circle cx="48" cy="48" r="42" className={styles.haloOuter} />
              <circle cx="48" cy="48" r="34" className={styles.haloInner} />
            </svg>
            <HudCube size={42} mode="loading" tone="cyan" interactive={false} />
          </div>
          <div className={styles.wordmark} aria-hidden="true">AI_HOME</div>
          <div className={styles.ribbonWrap} aria-hidden="true">
            <span className={styles.ornament}>◇</span>
            <span className={styles.ribbonTrack}>
              <span className={styles.ribbonComet} />
            </span>
            <span className={styles.ornament}>◇</span>
          </div>
          <div className={styles.routeRow}>
            <span className={styles.routeCode}>{meta.code}</span>
            <span className={styles.routeTitle}>{meta.title}</span>
          </div>
          <div className={styles.hint}>{meta.hint}</div>
        </div>
      </div>
    </>
  );
});

export default HudPageTransitionVeil;

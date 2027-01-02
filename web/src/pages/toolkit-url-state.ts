// Toolkit 二级菜单的 URL 状态。
//
// 只用一个查询参数 `panel`：面板 id 全局唯一，能反推出所属一级分组。
// 用 replaceState 而不是 pushState，避免切换菜单时污染浏览器返回历史；
// 刷新 / 直接分享链接都能回到同一面板。

export const TOOLKIT_PANEL_QUERY_KEY = 'panel';

/**
 * 已并入其它面板的旧面板 id → 现在的面板 id。
 *
 * 旧的 CLI 升级面板已经移除。旧链接、浏览器书签和别处引用的
 * `?panel=cli-upgrade` 仍落到应用管理，而不是打开一个空面板。
 */
const RETIRED_PANEL_ALIASES: Readonly<Record<string, string>> = Object.freeze({
  'cli-upgrade': 'apps',
  // AIH 能力插件已并入「插件与资源」的同类资源页。
  'aih-plugins': 'native-resources',
  'plugins': 'native-resources',
  'remote-desktop': 'native-resources'
});

/** 把历史面板 id 归一到当前面板 id；未知 id 原样返回。 */
export function resolveToolkitPanelAlias(panel: string): string {
  const key = String(panel || '').trim();
  if (!key) return '';
  return RETIRED_PANEL_ALIASES[key] || key;
}

export function readToolkitPanel(search?: string): string {
  if (typeof window === 'undefined') return '';
  const source = typeof search === 'string' ? search : window.location.search;
  try {
    return new URLSearchParams(source).get(TOOLKIT_PANEL_QUERY_KEY) || '';
  } catch (_error) {
    return '';
  }
}

const TRANSIENT_PANEL_PARAMS = [
  'inspect',
  'node',
  'tab',
  'search',
  'requestId',
  'accountRef',
  'provider',
  'category',
  'egressMode'
];

export function writeToolkitPanel(panel: string): void {
  if (typeof window === 'undefined') return;
  try {
    const url = new URL(window.location.href);
    const prevPanel = url.searchParams.get(TOOLKIT_PANEL_QUERY_KEY) || '';
    if (panel) {
      url.searchParams.set(TOOLKIT_PANEL_QUERY_KEY, panel);
    } else {
      url.searchParams.delete(TOOLKIT_PANEL_QUERY_KEY);
    }
    if (prevPanel !== panel) {
      for (const key of TRANSIENT_PANEL_PARAMS) {
        url.searchParams.delete(key);
      }
    }
    window.history.replaceState(
      window.history.state,
      '',
      `${url.pathname}${url.search}${url.hash}`
    );
  } catch (_error) {
    // URL 不可写时保持页面状态可用，不影响菜单切换。
  }
}

export function subscribeToolkitPanel(listener: (panel: string) => void): () => void {
  if (typeof window === 'undefined') return () => {};
  const handler = () => listener(readToolkitPanel());
  window.addEventListener('popstate', handler);
  return () => window.removeEventListener('popstate', handler);
}

// 运行环境面板的执行目标：`target=local`（缺省）或 `target=ssh:<连接 ID>`。
// 「SSH 开发机」连接卡片的「环境与工具」直接带上它跳转过来。
export const TOOLKIT_TARGET_QUERY_KEY = 'target';

export function readToolkitTarget(search?: string): string {
  if (typeof window === 'undefined') return 'local';
  const source = typeof search === 'string' ? search : window.location.search;
  try {
    const targets = new URLSearchParams(source).getAll(TOOLKIT_TARGET_QUERY_KEY);
    if (!targets.length) return 'local';
    const [value] = targets;
    return targets.length === 1 && /^(local|ssh:conn_[a-f0-9]{16})$/.test(value) ? value : 'invalid';
  } catch {
    return 'invalid';
  }
}

export function writeToolkitTarget(target: string): void {
  if (typeof window === 'undefined') return;
  try {
    const url = new URL(window.location.href);
    if (target && target !== 'local') url.searchParams.set(TOOLKIT_TARGET_QUERY_KEY, target);
    else url.searchParams.delete(TOOLKIT_TARGET_QUERY_KEY);
    window.history.replaceState(window.history.state, '', `${url.pathname}${url.search}${url.hash}`);
  } catch (_error) {
    // URL 不可写时保持页面状态可用。
  }
}

export function toolkitInstallGuideRoute(target: string) {
  return `/toolkit/install-guide?${new URLSearchParams({ target })}`;
}

export function buildToolkitEnvironmentHref(target: string): string {
  const params = new URLSearchParams({ [TOOLKIT_PANEL_QUERY_KEY]: 'environment' });
  if (target && target !== 'local') params.set(TOOLKIT_TARGET_QUERY_KEY, target);
  return `/toolkit?${params.toString()}`;
}

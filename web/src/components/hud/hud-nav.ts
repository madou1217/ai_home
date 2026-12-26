// 侧栏导航的 HUD 编号与英文代号。
// 核心机制：由 indexHudMenuData(menuData) 按真实可见菜单树动态分配连续序号（01..NN 与 NN.01..NN.0M），
// 并写入稳定的 key / hudNav 元数据与模块级兜底索引表；resolveHudMenuItemCode 对任意渲染项保证返回
// 有效编号与代号，不再因新增路由（如 /remote-desktop）或菜单树重组而丢失序号或闪烁。

export interface HudNavCode {
  /** 可见菜单序号：一级菜单为 01..NN，二级子菜单为 NN.01..NN.0M */
  no: string;
  /** 右侧 HUD 英文代号 */
  code: string;
  /** 二级菜单所属父路径（用于层级标记与对齐） */
  parentPath?: string;
  /** 单调递增的导航拓扑序，供路由与面板切换判定前后方向 */
  order: number;
}

export interface HudMenuNodeLike {
  key?: string;
  path?: string;
  name?: string;
  hideInMenu?: boolean;
  hidden?: boolean;
  isUrl?: boolean;
  target?: string;
  children?: unknown[];
  routes?: unknown[];
  hudNav?: HudNavCode;
}

const NAV_CODE_LABELS: Record<string, string> = {
  '/dashboard': 'DASHBOARD',
  '/accounts': 'ACCOUNTS',
  '/chat': 'CHAT',
  '/work': 'WORK',
  '/chat/work': 'WORK',
  '/projects': 'PROJECT',
  '/projects/windows': 'WINDOWS',
  '/projects/requirements': 'REQUIRE',
  '/projects/office': 'WINDOWS',
  '/terminals': 'WINDOWS',
  '/usage': 'USAGE',
  '/models': 'MODELS',
  '/scheduled-tasks': 'SCHEDULE',
  '/toolkit': 'TOOLKIT',
  '/plugins': 'PLUGINS',
  '/remote-desktop': 'REMOTE',
  '/clipboard': 'LUMEN',
  '/studio': 'STUDIO',
  '/studio/image': 'IMAGE',
  '/studio/translation': 'TRANSLATE',
  '/studio/markdown-editor': 'MD',
  '/servers': 'SERVER',
  '/ssh-hosts': 'SSH',
  '/browser-sessions': 'BROWSER',
  '/settings': 'CONFIG',
};

const SUBMENU_GROUP_LABELS_BY_CHILD: Record<string, string> = {
  '/chat': 'SESSIONS',
  '/projects/windows': 'PROJECT',
  '/studio/image': 'STUDIO',
};

const SUBMENU_GROUP_LABELS_BY_NAME: Record<string, string> = {
  'AI 会话': 'SESSIONS',
  项目管理: 'PROJECT',
  灵感工坊: 'STUDIO',
};

// 静态兜底表（仅在动态 menuData 尚未索引前或脱离菜单树的路由顺序查询时使用）。
const NAV_CODES: Record<string, HudNavCode> = {
  '/dashboard': { no: '01', code: 'DASHBOARD', order: 1 },
  '/accounts': { no: '02', code: 'ACCOUNTS', order: 2 },
  '/chat': { no: '03.01', code: 'CHAT', parentPath: '/chat', order: 3.01 },
  '/work': { no: '03.02', code: 'WORK', parentPath: '/chat', order: 3.02 },
  '/chat/work': { no: '03.02', code: 'WORK', parentPath: '/chat', order: 3.02 },
  '/projects': { no: '04', code: 'PROJECT', order: 4 },
  '/projects/windows': { no: '04.01', code: 'WINDOWS', parentPath: '/projects', order: 4.01 },
  '/projects/requirements': { no: '04.02', code: 'REQUIRE', parentPath: '/projects', order: 4.02 },
  '/projects/office': { no: '04.01', code: 'WINDOWS', parentPath: '/projects', order: 4.01 },
  '/terminals': { no: '04.01', code: 'WINDOWS', parentPath: '/projects', order: 4.01 },
  '/usage': { no: '05', code: 'USAGE', order: 5 },
  '/models': { no: '06', code: 'MODELS', order: 6 },
  '/scheduled-tasks': { no: '07', code: 'SCHEDULE', order: 7 },
  '/toolkit': { no: '08', code: 'TOOLKIT', order: 8 },
  '/plugins': { no: '09', code: 'PLUGINS', order: 9 },
  '/remote-desktop': { no: '10', code: 'REMOTE', order: 10 },
  '/clipboard': { no: '11', code: 'LUMEN', order: 11 },
  '/studio': { no: '12', code: 'STUDIO', order: 12 },
  '/studio/image': { no: '12.01', code: 'IMAGE', parentPath: '/studio', order: 12.01 },
  '/studio/translation': { no: '12.02', code: 'TRANSLATE', parentPath: '/studio', order: 12.02 },
  '/studio/markdown-editor': { no: '12.03', code: 'MD', parentPath: '/studio', order: 12.03 },
  '/servers': { no: '13', code: 'SERVER', order: 13 },
  '/ssh-hosts': { no: '14', code: 'SSH', order: 14 },
  '/browser-sessions': { no: '15', code: 'BROWSER', order: 15 },
  '/settings': { no: '16', code: 'CONFIG', order: 16 },
};

const SUBMENU_PARENT_CODES: Record<string, HudNavCode> = {
  '/chat': { no: '03', code: 'SESSIONS', order: 3 },
  '/projects/windows': { no: '04', code: 'PROJECT', order: 4 },
  '/studio/image': { no: '12', code: 'STUDIO', order: 12 },
};

const indexedMenuCache = new WeakMap<object, unknown[]>();
const liveByKey = new Map<string, HudNavCode>();
const liveByPath = new Map<string, HudNavCode>();
const liveByFirstChildPath = new Map<string, HudNavCode>();
const liveByName = new Map<string, HudNavCode>();
const liveOrderByPath = new Map<string, number>();

function normalizeNavPath(path: string | undefined): string {
  if (!path) return '';
  const withoutQuery = path.split(/[?#]/, 1)[0].trim();
  if (!withoutQuery) return '';
  let normalized = withoutQuery.startsWith('/') ? withoutQuery : `/${withoutQuery}`;
  normalized = normalized.replace(/\/{2,}/g, '/');
  if (normalized === '/ui') {
    normalized = '/';
  } else if (normalized.startsWith('/ui/')) {
    normalized = normalized.slice(3);
  }
  if (normalized.length > 1 && normalized.endsWith('/')) {
    normalized = normalized.slice(0, -1);
  }
  return normalized;
}

function getRawChildren(item: unknown): unknown[] | undefined {
  if (!item || typeof item !== 'object') return undefined;
  const candidate = item as { children?: unknown; routes?: unknown };
  if (Array.isArray(candidate.children)) return candidate.children;
  if (Array.isArray(candidate.routes)) return candidate.routes;
  return undefined;
}

function isVisibleMenuNode(item: unknown): item is Record<string, any> {
  if (!item || typeof item !== 'object') return false;
  const node = item as Record<string, any>;
  if (node.hideInMenu === true || node.hidden === true) return false;
  const rawChildren = getRawChildren(node);
  const hasVisibleChildren = Boolean(rawChildren?.some(isVisibleMenuNode));
  const hasName = typeof node.name === 'string' && node.name.trim().length > 0;
  return hasName || hasVisibleChildren;
}

function findFirstChildPath(children: unknown[] | undefined): string {
  if (!Array.isArray(children)) return '';
  for (const child of children) {
    if (!child || typeof child !== 'object') continue;
    const rawPath = (child as { path?: unknown }).path;
    const normalized = normalizeNavPath(typeof rawPath === 'string' ? rawPath : undefined);
    if (normalized) return normalized;
  }
  return '';
}

function deriveFallbackHudCode(path?: string, name?: string): string {
  const normalized = normalizeNavPath(path);
  const segments = normalized.split('/').filter(Boolean);
  const lastSegment = segments[segments.length - 1] || '';
  const cleanedPath = lastSegment.replace(/[^a-zA-Z0-9]+/g, '_').replace(/^_+|_+$/g, '').toUpperCase();
  if (cleanedPath) return cleanedPath.slice(0, 9);
  const asciiName = String(name || '').replace(/[^a-zA-Z0-9]+/g, '_').replace(/^_+|_+$/g, '').toUpperCase();
  if (asciiName) return asciiName.slice(0, 9);
  return 'NODE';
}

function resolveGroupCodeLabel(normPath: string, firstChildPath: string, name?: string): string {
  if (normPath && NAV_CODE_LABELS[normPath]) return NAV_CODE_LABELS[normPath];
  if (firstChildPath && SUBMENU_GROUP_LABELS_BY_CHILD[firstChildPath]) {
    return SUBMENU_GROUP_LABELS_BY_CHILD[firstChildPath];
  }
  const trimmedName = typeof name === 'string' ? name.trim() : '';
  if (trimmedName && SUBMENU_GROUP_LABELS_BY_NAME[trimmedName]) {
    return SUBMENU_GROUP_LABELS_BY_NAME[trimmedName];
  }
  return deriveFallbackHudCode(normPath || firstChildPath, trimmedName);
}

function resolveLeafCodeLabel(normPath: string, name?: string): string {
  if (normPath && NAV_CODE_LABELS[normPath]) return NAV_CODE_LABELS[normPath];
  return deriveFallbackHudCode(normPath, name);
}

function formatTopIndex(index: number): string {
  return String(index).padStart(2, '0');
}

function formatChildIndex(topNo: string, childIndex: number): string {
  return `${topNo}.${String(childIndex).padStart(2, '0')}`;
}

/**
 * 对 ProLayout 的 menuData 做引用稳定的动态编号与稳定 key 注入：
 * - 严格按真实可见菜单树分配连续编号 01..NN 与子项 NN.01..NN.0M，避免新增路由丢序号或出现 08.1 等跳号。
 * - 使用 WeakMap 按输入数组引用缓存结果，防止无关重渲染导致 AntD Menu 重复 reconcile 与闪烁。
 */
export function indexHudMenuData<T extends Record<string, any>>(menuData: T[]): T[] {
  if (!Array.isArray(menuData)) return menuData;
  const cached = indexedMenuCache.get(menuData);
  if (cached) return cached as T[];

  liveByKey.clear();
  liveByPath.clear();
  liveByFirstChildPath.clear();
  liveByName.clear();
  liveOrderByPath.clear();

  let topIndex = 0;

  const indexList = (items: any[], parentNo?: string, parentPath?: string): any[] => (
    items.map((item) => {
      if (!item || typeof item !== 'object') return item;
      const visible = isVisibleMenuNode(item);
      if (!visible) return item;

      const rawChildren = getRawChildren(item);
      const hasVisibleChildren = Boolean(rawChildren?.some(isVisibleMenuNode));
      const normPath = normalizeNavPath(typeof item.path === 'string' ? item.path : undefined);
      const firstChildPath = findFirstChildPath(rawChildren?.filter(isVisibleMenuNode));
      const itemName = typeof item.name === 'string' ? item.name.trim() : '';

      let hudNav: HudNavCode;
      let stableKey: string | undefined;

      if (!parentNo) {
        topIndex += 1;
        const no = formatTopIndex(topIndex);
        stableKey = item.key || item.path || (firstChildPath ? `${firstChildPath}::group` : `group-${no}`);
        hudNav = {
          no,
          code: hasVisibleChildren
            ? resolveGroupCodeLabel(normPath, firstChildPath, itemName)
            : resolveLeafCodeLabel(normPath, itemName),
          order: topIndex,
        };
      } else {
        // 二级子项由外层计数器传入，保证只对可见子项连续编号。
        stableKey = item.key || item.path || `${parentPath || 'group'}::${itemName || 'item'}`;
        hudNav = {
          no: parentNo,
          code: resolveLeafCodeLabel(normPath, itemName),
          parentPath: parentPath || firstChildPath || normPath,
          order: Number(parentNo),
        };
      }

      if (stableKey) liveByKey.set(String(stableKey), hudNav);
      if (normPath) {
        liveByPath.set(normPath, hudNav);
        liveOrderByPath.set(normPath, hudNav.order);
      }
      if (!parentNo && hasVisibleChildren && firstChildPath) {
        liveByFirstChildPath.set(firstChildPath, hudNav);
      }
      if (itemName) liveByName.set(itemName, hudNav);

      let nextChildren: any[] | undefined;
      if (Array.isArray(item.children)) {
        if (!parentNo) {
          let childCounter = 0;
          nextChildren = item.children.map((child: any) => {
            if (!isVisibleMenuNode(child)) return child;
            childCounter += 1;
            const childNo = formatChildIndex(hudNav.no, childCounter);
            const groupAnchor = normPath || firstChildPath;
            return indexList([child], childNo, groupAnchor)[0];
          });
        } else {
          nextChildren = indexList(item.children, parentNo, parentPath);
        }
      }

      return {
        ...item,
        ...(nextChildren !== undefined ? { children: nextChildren } : {}),
        ...(stableKey ? { key: stableKey } : {}),
        hudNav,
      };
    })
  );

  const indexed = indexList(menuData) as T[];
  // 旧深链与别名同步跟随最新菜单顺序，保证路由切页过渡方向准确。
  if (liveOrderByPath.has('/work')) {
    liveOrderByPath.set('/chat/work', liveOrderByPath.get('/work')!);
  }
  if (liveOrderByPath.has('/projects/windows')) {
    const winOrder = liveOrderByPath.get('/projects/windows')!;
    liveOrderByPath.set('/projects/office', winOrder);
    liveOrderByPath.set('/terminals', winOrder);
  }
  indexedMenuCache.set(menuData, indexed);
  return indexed;
}

export function resolveHudNavCode(path: string | undefined): HudNavCode | null {
  const normalized = normalizeNavPath(path);
  if (!normalized) return null;
  return liveByPath.get(normalized) || NAV_CODES[normalized] || null;
}

export function resolveHudSubmenuParentCode(children: unknown[] | undefined): HudNavCode | null {
  if (!Array.isArray(children)) return null;
  for (const child of children) {
    if (!child || typeof child !== 'object') continue;
    const rawPath = (child as { path?: unknown }).path;
    const normalized = normalizeNavPath(typeof rawPath === 'string' ? rawPath : undefined);
    if (!normalized) continue;
    const code = liveByFirstChildPath.get(normalized) || SUBMENU_PARENT_CODES[normalized];
    if (code) return code;
  }
  return null;
}

/**
 * 解析菜单渲染项的 HUD 编号与英文代号（永不返回 null，保证渲染出的每一项都有稳定序号与代号）。
 */
export function resolveHudMenuItemCode(item: HudMenuNodeLike): HudNavCode {
  if (item.hudNav && item.hudNav.no && item.hudNav.code) return item.hudNav;
  if (item.key && liveByKey.has(String(item.key))) return liveByKey.get(String(item.key))!;
  const byPath = resolveHudNavCode(item.path);
  if (byPath) return byPath;
  const byParent = resolveHudSubmenuParentCode(item.children || item.routes);
  if (byParent) return byParent;
  const itemName = typeof item.name === 'string' ? item.name.trim() : '';
  if (itemName && liveByName.has(itemName)) return liveByName.get(itemName)!;
  return {
    no: '··',
    code: deriveFallbackHudCode(item.path, itemName),
    order: 99,
  };
}

/**
 * 解析任意应用路由对应的导航拓扑序（含不占菜单序号的二级详情页与重定向），
 * 用于主工作区切页时判定前进 / 后退过渡方向；独立无壳窗口（如 /chat/quick）返回 null。
 */
export function resolveHudRouteOrder(pathname: string | undefined): number | null {
  const normalized = normalizeNavPath(pathname);
  if (!normalized || normalized === '/chat/quick') return null;
  if (normalized === '/') return liveOrderByPath.get('/dashboard') ?? NAV_CODES['/dashboard'].order;
  if (normalized === '/studio') return liveOrderByPath.get('/studio/image') ?? NAV_CODES['/studio/image'].order;
  if (normalized === '/translation') return liveOrderByPath.get('/studio/translation') ?? NAV_CODES['/studio/translation'].order;

  const liveOrder = liveOrderByPath.get(normalized);
  if (liveOrder !== undefined) return liveOrder;

  const direct = NAV_CODES[normalized];
  if (direct) return direct.order;

  const accountsOrder = liveOrderByPath.get('/accounts') ?? NAV_CODES['/accounts'].order;
  const toolkitOrder = liveOrderByPath.get('/toolkit') ?? NAV_CODES['/toolkit'].order;
  const browserOrder = liveOrderByPath.get('/browser-sessions') ?? NAV_CODES['/browser-sessions'].order;
  const serversOrder = liveOrderByPath.get('/servers') ?? NAV_CODES['/servers'].order;

  if (/^\/accounts\/[^/]+\/[^/]+\/models$/.test(normalized)) return accountsOrder + 0.01;
  if (/^\/accounts\/[^/]+\/[^/]+\/quota$/.test(normalized)) return accountsOrder + 0.02;
  if (normalized === '/toolkit/install-guide') return toolkitOrder + 0.01;
  if (normalized === '/browser') return browserOrder + 0.01;
  if (normalized === '/server-setup') return serversOrder + 0.01;
  return null;
}

const nodeRoutes = [
  {
    path: "/",
    redirect: "/dashboard",
  },
  {
    name: "仪表盘",
    path: "/dashboard",
    component: "./Dashboard",
    icon: "dashboard",
  },
  {
    name: "账号管理",
    path: "/accounts",
    component: "./Accounts",
    icon: "team",
  },
  {
    name: "AI 会话",
    icon: "message",
    routes: [
      {
        name: "Chat",
        path: "/chat",
        component: "./Chat",
      },
      {
        // Work 用独立顶级路径：ProLayout 用 getMatchMenu(pathname, menuData, true) 生成
        // selectedKeys，它会用 pathToRegexp('/chat/(.*)') 匹配 '/chat/work'，导致 Chat 与 Work
        // 同时高亮。离开 /chat 前缀后，/work 只命中自己。
        name: "Work",
        path: "/work",
        component: "./Chat",
      },
    ],
  },
  {
    // 历史链接 /chat/work → /work：仍留在 /chat 前缀下，但组件自行带 query 跳转，
    // 且 hideInMenu 让它不参与菜单匹配（不会出现双选中）。
    path: "/chat/work",
    component: "./ChatWorkRedirect",
    hideInMenu: true,
  },
  {
    // 快捷唤起（桌面原生小窗 / 一键打开）：同一个 Chat 页，参数见 pages/chat-quick-launch.ts。
    path: "/chat/quick",
    component: "./QuickChat",
    hideInMenu: true,
    // 独立外壳：不套 ProLayout（顶栏/侧栏）与移动端 HUD 外壳，见 pages/QuickChat.tsx。
    layout: false,
  },
  {
    name: "项目管理",
    path: "/projects",
    icon: "project",
    routes: [
      {
        path: "/projects",
        redirect: "/projects/windows",
      },
      {
        name: "会话窗口",
        path: "/projects/windows",
        component: "./TerminalSessions",
        icon: "desktop",
      },
      {
        name: "需求管理",
        path: "/projects/requirements",
        component: "./Requirements",
        icon: "unorderedList",
      },
    ],
  },
  {
    // 旧入口也渲染同一页，保留设备与会话查询参数。
    path: "/projects/office",
    component: "./TerminalSessions",
    hideInMenu: true,
  },
  {
    path: "/terminals",
    component: "./TerminalSessions",
    hideInMenu: true,
  },
  {
    name: "模型用量",
    path: "/usage",
    component: "./ModelUsage",
    icon: "barChart",
  },
  {
    name: "模型目录",
    path: "/models",
    component: "./Models",
    icon: "database",
  },
  {
    name: "计划任务",
    path: "/scheduled-tasks",
    component: "./ScheduledTasks",
    icon: "schedule",
  },
  {
    path: "/toolkit/install-guide",
    component: "./ToolkitInstallGuide",
    hideInMenu: true,
  },
  {
    name: "开发工具",
    path: "/toolkit",
    component: "./Toolkit",
    icon: "tool",
  },
  {
    name: "插件管理",
    path: "/plugins",
    component: "./Plugins",
    icon: "appstore",
  },
  {
    // 独立入口：插件页的插件报告一旦加载失败，远程桌面面板就不可达。
    // 这条路由只依赖 remote-desktop 自身接口。
    name: "远程桌面",
    path: "/remote-desktop",
    component: "./RemoteDesktop",
    icon: "desktop",
  },
  {
    name: "剪贴板 Lumen",
    path: "/clipboard",
    component: "./Clipboard",
    icon: "snippets",
  },
  {
    name: "灵感工坊",
    path: "/studio",
    icon: "experiment",
    routes: [
      {
        path: "/studio",
        redirect: "/studio/image",
      },
      {
        name: "AI 生图",
        path: "/studio/image",
        component: "./StudioImage",
        icon: "picture",
      },
      {
        name: "AI 翻译",
        path: "/studio/translation",
        component: "./Translation",
        icon: "translation",
      },
      {
        name: "Markdown 编辑器",
        path: "/studio/markdown-editor",
        component: "./StudioMarkdown",
        icon: "fileMarkdown",
      },
    ]
  },
  {
    name: "Server",
    path: "/servers",
    component: "./Servers",
    icon: "cluster",
  },
  {
    name: "SSH 开发机",
    path: "/ssh-hosts",
    component: "./SshHosts",
    icon: "desktop",
  },
  {
    // Session window page: list, create and open isolated fingerprint browsers.
    name: "指纹浏览器",
    path: "/browser-sessions",
    component: "./BrowserSessions",
    icon: "global",
  },
  {
    // The live surface; opened from a session card, auth flow or a float.
    name: "指纹浏览器",
    path: "/browser",
    component: "./AccountBrowser",
    hideInMenu: true,
  },
  {
    // Detached OS window for the same surface; the in-app float opens this.
    path: "/browser-window",
    component: "./BrowserWindow",
    layout: false,
    hideInMenu: true,
  },
  {
    name: "设置",
    path: "/settings",
    component: "./Settings",
    icon: "setting",
  },
  {
    path: "/server-setup",
    component: "./ServerSetup",
    hideInMenu: true,
  },
  {
    path: "/translation",
    redirect: "/studio/translation",
    hideInMenu: true,
  },
  {
    path: "/accounts/:provider/:accountRef/models",
    component: "./Models",
    hideInMenu: true,
  },
  {
    // 账号额度统计：按窗口期（5h / 7天 / 30天）看额度消耗与用量。
    path: "/accounts/:provider/:accountRef/quota",
    component: "./AccountQuota",
    hideInMenu: true,
  },
  {
    path: "*",
    redirect: "/dashboard",
  }
];

// Go 账号页只在独立 preview Web 进程中暴露，正式 Web 路由始终使用 Node 页面。
const goAccountsPreviewRoutes = [
  {
    path: "/",
    redirect: "/accounts",
    layout: false,
  },
  {
    name: "Go 账号预览",
    path: "/accounts",
    component: "./AccountsGoPreview",
    icon: "team",
    layout: false,
  },
  {
    path: "*",
    redirect: "/accounts",
    layout: false,
  },
];

const routes = process.env.AIH_GO_ACCOUNTS_PREVIEW === "1"
  ? goAccountsPreviewRoutes
  : nodeRoutes;

export default routes;

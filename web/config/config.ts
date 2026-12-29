import { defineConfig } from "@umijs/max";
import MonacoEditorWebpackPlugin from "monaco-editor-webpack-plugin";
import path from "node:path";
import routes from "./routes";

// 构建缓存按"项目"共享（跨 worktree 一份），不再写进每个 node_modules/.cache。
// eslint-disable-next-line @typescript-eslint/no-require-imports
const { webpackCacheDir } = require("../scripts/shared-cache.cjs");
const webpackCacheDirectory = webpackCacheDir(path.resolve(__dirname, ".."));

const isGoAccountsPreview = process.env.AIH_GO_ACCOUNTS_PREVIEW === "1";
const goAccountsPreviewManagementKey = process.env.AIH_GO_ACCOUNTS_PREVIEW_MANAGEMENT_KEY;
const publicPath = "/ui/";

if (isGoAccountsPreview && !goAccountsPreviewManagementKey) {
  throw new Error("Go 账号 preview 缺少独立 Management Key");
}

export default defineConfig({
  // 将 Preview 标志显式注入应用代码；正式构建注入空值，不改变正式工作台。
  define: {
    "process.env.AIH_GO_ACCOUNTS_PREVIEW": process.env.AIH_GO_ACCOUNTS_PREVIEW || "",
  },
  // Cyber HUD（见 web/DESIGN.md）：这里只放与主题无关的结构型 token（圆角、字体、控件高度）；
  // 会随深浅翻转的颜色在 src/theme/antd-theme.ts，由 AntdThemeProvider 运行时注入。
  // 全局圆角统一：卡片/弹窗 12px，控件 10px，小项 8px，Tag 胶囊 999px（不再混用切角与方角）。
  antd: {
    theme: {
      token: {
        borderRadius: 10,
        borderRadiusLG: 12,
        borderRadiusSM: 8,
        borderRadiusXS: 8,
        controlHeight: 32,
        controlHeightLG: 40,
        controlHeightSM: 24,
        fontSize: 13,
        fontFamily: "'JetBrains Mono', 'Sarasa Mono SC', 'Noto Sans Mono CJK SC', 'WenQuanYi Zen Hei Mono', 'MS Gothic', 'HarmonyOS Sans SC', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans SC', ui-monospace, Menlo, Consolas, monospace",
        fontFamilyCode: "'JetBrains Mono', 'Sarasa Mono SC', 'Noto Sans Mono CJK SC', 'WenQuanYi Zen Hei Mono', 'MS Gothic', ui-monospace, 'SF Mono', 'Cascadia Mono', Menlo, Consolas, monospace",
        motionDurationFast: "0.12s",
        motionDurationMid: "0.16s",
        motionDurationSlow: "0.24s",
        controlHeight: 32,
        controlHeightSM: 32,
        wireframe: false,
      },
      components: {
        Table: {
          headerSplitColor: "transparent",
          borderRadius: 12,
          cellPaddingBlock: 10,
          cellPaddingInline: 12,
        },
        Card: {
          borderRadiusLG: 12,
        },
        Button: {
          borderRadius: 10,
          borderRadiusLG: 10,
          borderRadiusSM: 10,
          controlHeight: 32,
          controlHeightSM: 32,
          contentFontSize: 13,
          contentFontSizeSM: 13,
          fontWeight: 600,
          primaryShadow: "none",
          defaultShadow: "none",
          dangerShadow: "none",
        },
        Select: {
          borderRadius: 10,
          borderRadiusLG: 10,
          borderRadiusSM: 10,
          controlHeight: 32,
          controlHeightSM: 32,
          optionHeight: 32,
          optionFontSize: 13,
        },
        Input: {
          borderRadius: 10,
          borderRadiusLG: 10,
          borderRadiusSM: 10,
          controlHeight: 32,
          controlHeightSM: 32,
          inputFontSize: 13,
          inputFontSizeSM: 13,
        },
        InputNumber: {
          borderRadius: 10,
          borderRadiusLG: 10,
          borderRadiusSM: 10,
          controlHeight: 32,
          controlHeightSM: 32,
          fontSize: 13,
          inputFontSizeSM: 13,
        },
        DatePicker: {
          borderRadius: 10,
          borderRadiusLG: 10,
          borderRadiusSM: 10,
          controlHeight: 32,
          controlHeightSM: 32,
        },
        Modal: {
          borderRadiusLG: 12,
          headerBg: "transparent",
        },
        Segmented: {
          borderRadius: 10,
          trackPadding: 2,
        },
        Tag: {
          borderRadiusSM: 999,
        },
        Switch: {
          trackHeight: 24,
          trackHeightSM: 24,
          handleSize: 20,
          handleSizeSM: 20,
          trackMinWidth: 46,
          trackMinWidthSM: 46,
          trackPadding: 2,
          innerMinMargin: 8,
          innerMaxMargin: 26,
          innerMinMarginSM: 8,
          innerMaxMarginSM: 26,
        },
        Menu: {
          itemHeight: 36,
          itemBorderRadius: 8,
          itemMarginInline: 8,
          iconSize: 14,
        },
      },
    },
  },
  // Keep the dev client's transpiled strip-ansi default export in webpack's native interop.
  mfsu: {
    exclude: [/[/\\]@umijs[/\\]utils[/\\]compiled[/\\]strip-ansi(?:[/\\]index\.js)?$/],
  },
  access: {},
  model: {},
  initialState: {},
  request: {},
  proxy: isGoAccountsPreview
    ? {
        "/v1/management": {
          target: "http://127.0.0.1:19527",
          changeOrigin: true,
          headers: {
            authorization: `Bearer ${goAccountsPreviewManagementKey}`,
          },
        },
      }
    : {
        "/v0": {
          target: "http://127.0.0.1:9527",
          changeOrigin: true,
          ws: true
        }
      },
  esbuildMinifyIIFE: true,
  // 依赖产物(monaco worker、各 async chunk)带 ES2018 的对象 rest 解构,而 umi 给
  // esbuild 压缩阶段注入的目标基线含 es2015,esbuild 明确「无法把解构降级到该目标」,
  // 于 @umijs/max 4.7 + esbuild 0.28 下整批 chunk 压缩失败(实测 57 个)。
  // 只抬高**压缩**目标,不动下面的 targets —— 转译仍按浏览器矩阵走。
  // 注:这些第三方 chunk 的新语法本来就未被成功降级(esbuild 报的正是降不了),
  // 因此本改动不会让实际的旧 Safari 兼容性比现状更差;真要保证需转译 node_modules。
  jsMinifierOptions: { target: 'es2020' },
  // xterm 6 的 ESM 产物（lib/xterm.mjs）在 webpack scope-hoisting 下会把内部
  // 循环 class 继承的基类重排为 null，运行时抛 "Super constructor null"。
  // 强制解析到自包含的 CJS UMD 产物（对 concatenation 不透明），规避该 bug。
  chainWebpack(memo: any) {
    const lowMemoryBuild = process.env.COMPRESS === "none";
    if (lowMemoryBuild) {
      // Webpack's module concatenation and parallel graph walks duplicate a
      // large portion of the module graph at the exact point where a 1 GiB
      // builder has the least headroom. The low-memory build already opts out
      // of minification; keep the same explicit mode bounded and predictable.
      memo.set('parallelism', 1);
      memo.optimization.concatenateModules(false);
    }
    // Persist webpack's module and dependency graph between production builds.
    // This keeps the first build unchanged while making the common edit/build
    // loop reuse the expensive Monaco/Ant Design compilation work.
    memo.set('cache', {
      type: 'filesystem',
      cacheDirectory: webpackCacheDirectory,
      compression: false,
      idleTimeout: 0,
      idleTimeoutForInitialStore: 0,
      idleTimeoutAfterLargeChanges: 0,
      maxMemoryGenerations: 0,
      buildDependencies: { config: [__filename] },
    });
    memo.resolve.alias.set(
      '@xterm/xterm$',
      require.resolve('@xterm/xterm/lib/xterm.js')
    );
    memo.plugin('monaco-editor').use(MonacoEditorWebpackPlugin, [{
      languages: ['json'],
      features: [
        'bracketMatching',
        'clipboard',
        'codeEditor',
        'codicon',
        'comment',
        'contextmenu',
        'find',
        'folding',
        'gotoError',
        'gotoLine',
        'hover',
        'indentation',
        'lineSelection',
        'linesOperations',
        'multicursor',
        'placeholderText',
        'tokenization',
        'wordOperations'
      ],
      filename: 'static/[name].[contenthash:8].worker.js'
    }]);
  },
  layout: {
    title: "AI Home",
    locale: true,
  },
  // Route preloading eagerly injects every CSS dependency for the current
  // route as `rel=preload as=style`.  Large pages such as Usage do not consume
  // several of those chunks during the first paint, which creates browser
  // warnings and competes with the API/bootstrap requests.  CJS route loading
  // keeps the same split points but lets the browser load styles when their
  // route chunk is actually mounted.
  routeLoader: { moduleType: "cjs" },
  // Keep webpack's persistent cache in the shared per-project location. Umi
  // maps this directory to its bundler-webpack cache before chainWebpack runs.
  cacheDirectoryPath: webpackCacheDirectory,
  favicons: [`${publicPath}ai-home-logo.png`],
  // 首帧前写入主题，避免深色 HUD 默认主题出现浅色闪屏。键名与 src/services/theme-persistence.ts 一致。
  headScripts: [
    // The direct loopback entry loads outside /ui/ so a stalled legacy worker
    // cannot intercept the document. Restore the path before Umi initializes,
    // without a second navigation and without accepting a caller-provided URL.
    {
      content: "if(location.pathname==='/ui'&&location.search==='?direct=app-desk')history.replaceState(null,'','/ui/toolkit?panel=app-desk');",
    },
    {
      content: "(function(){var t='dark';try{var s=localStorage.getItem('aih.theme');if(s==='light'||s==='dark')t=s;}catch(e){}document.documentElement.setAttribute('data-theme',t);})();",
    },
  ],
  routes,
  npmClient: "npm",
  history: {
    type: "browser",
  },
  publicPath,
  base: "/ui",
  outputPath: process.env.AIH_WEB_OUT_DIR || "dist",
  hash: true,
  targets: {
    chrome: 80,
    firefox: 80,
    safari: 13,
    edge: 80,
  }
});

<p align="center">
  <img src="site/assets/hero-banner.svg" alt="AI Home — Cyber HUD Control Plane" width="100%" />
</p>

<h1 align="center">AI Home</h1>

<p align="center">
  <strong>以 AIH Server 为中心的统一 AI 控制面 · 多 Provider 网关 · 自适应终端 HUD 与 Web 工作台</strong>
</p>

<p align="center">
  <a href="https://madou1217.github.io/ai_home/"><img src="https://img.shields.io/badge/Docs-GitHub%20Pages-00f0ff?style=flat-square&logoColor=05080e&labelColor=0b1220" alt="GitHub Pages" /></a>
  <img src="https://img.shields.io/badge/Core-Go%201.26%2B-a855f7?style=flat-square&labelColor=0b1220" alt="Go Core" />
  <img src="https://img.shields.io/badge/WebUI-Cyber%20HUD%20%C2%B7%20React%2018-00f0ff?style=flat-square&labelColor=0b1220" alt="WebUI Cyber HUD" />
  <img src="https://img.shields.io/badge/Providers-16%20Integrated-10b981?style=flat-square&labelColor=0b1220" alt="16 Providers" />
  <img src="https://img.shields.io/badge/CLI-Adaptive%20HUD%20%2B%20Braille-38bdf8?style=flat-square&labelColor=0b1220" alt="Adaptive CLI HUD" />
  <img src="https://img.shields.io/badge/Manual-aih%20man%20(641%20cmds)-f43f5e?style=flat-square&labelColor=0b1220" alt="Offline Command Manual" />
</p>

<p align="center">
  <a href="https://madou1217.github.io/ai_home/"><strong>产品首页</strong></a> ·
  <a href="docs/guides/quick-start.md">开始使用</a> ·
  <a href="docs/capabilities.md">支持范围</a> ·
  <a href="web/DESIGN.md">设计规范</a> ·
  <a href="docs/guides/verification.md">验证说明</a> ·
  <a href="docs/README.md">文档目录</a>
</p>

---

AI Home 由 **Go 核心 CLI (`aih`)**、**AIH Server 控制面** 与附带的 **WebUI Cyber HUD 工作台** 组成。从多机控制面、账号池与额度遥测，到协议网关转发、SSH 工作区、Lumen 剪贴板、插件管理与离线命令手册，提供一致的终端与图形界面体验。

> **基线说明**：当前文档基于 **`2026-12-30` 的 `main` 实现**（[`20614ff77`](https://github.com/madou1217/ai_home/tree/20614ff77214b1d034eb2f2d670f6479229104f8)）；公开 `v1.0.0` 发行包发布于 `2026-12-09`，早于部分 `main` 修复。安装与升级前请先核对[版本范围与安装说明](docs/guides/quick-start.md)。

## 核心能力矩阵

| 模块 | 说明 | 主要入口 |
| --- | --- | --- |
| **多机控制面与 Server** | 启动、守护、探测与切换多台 AIH Server；管理默认监听、自启、配置与设备身份。 | `aih server` · `aih ss` · WebUI `Server` · [指南](docs/guides/server.md) |
| **账号池与额度遥测** | 统一纳管 **16 个 Provider** 账号、OAuth / API Key / 桌面登录态、模型目录与额度刷新。 | `aih ls` · `aih account` · `aih usage` · [指南](docs/guides/accounts.md) |
| **三模式协议网关** | 清晰区分 **Gateway 账号池**、**固定账号 Relay** 与 **Native Direct**，适配 OpenAI / Anthropic / Gemini 协议。 | `aih codex` · `aih claude` · [路径说明](docs/guides/accounts.md) |
| **自适应终端 CLI HUD** | Truecolor TTY 下自动适配深浅底色与终端宽度，提供圆角线框、胶囊坞、热力条与 **2×4 Braille 点阵波形 (`⣿`)**。 | `aih --help` · `aih usage` · `aih doctor` · [规范](web/DESIGN.md#41-终端-cli-自适应-hudcmdaih) |
| **工作区、协作与生态** | 连接 SSH 开发机与显式授权的 Workspace Connector 目录；集成 Lumen 剪贴板、MCP、Skill 与插件实例。 | `aih workspace` · `aih clip` · `aih plugin` · [工作区](docs/guides/workspaces.md) · [插件](docs/guides/plugins.md) |
| **离线交互式命令手册** | 编译期与 TAB 补全同源生成单文件 HTML 手册，收录 **641 条命令 · 67 个分组**，支持实时检索、键盘漫游与一键复制。 | `aih man` · [运行管理](docs/guides/operations.md) |

各项能力的前提、限制与代码来源见[支持清单 (`docs/capabilities.md`)](docs/capabilities.md)。模型目录登记不代表逐模型推理验收通过，请按目标 Server 实测为准。

## 系统架构

<p align="center">
  <img src="site/assets/overview.svg" alt="AI Home 系统架构总览：入口层、AIH Server 控制面、协议网关与 16+ Provider 上游" width="100%" />
</p>

## 自适应 CLI HUD 速览

在支持 Truecolor 的交互式终端中，`aih` 自动探测深浅底色（`OSC 11` / `COLORFGBG`）与窗口宽度，在 `aih` / `--help`、`aih ss`、`aih ls`、`aih usage`、`aih doctor`、`aih server status`、`aih models`、`aih account`、`aih clip`、`aih limits`、`aih client-keys`、`aih plugin`、`aih proxy` 等高频命令中渲染统一的 **Adaptive HUD**；非 TTY 管道、`NO_COLOR` 与 `--json` 模式自动退回纯文本或 JSON，零 ANSI 泄漏。

```text
╭─ AI HOME · COMMAND CENTER ─────────────────────── aih man · 可搜索手册 ─╮
│                                                                         │
│  ┌─ 2×4 Braille 点阵波形 & 额度比例条（aih usage）──────────────────┐   │
│  │  ⣀⣤⣶⣿⣶⣤⣀⣤⣶⣿⣶⣤⣀⣤⣶⣿   TOKENS / QUOTA   ━━━━━━━━━━━━━━░░░░  │   │
│  └───────────────────────────────────────────────────────────────────┘   │
│                                                                         │
│  ● 高频入口                                                              │
│    aih ss              交互式会话雷达（? 速查 / 1-9 直达）               │
│    aih ls              自适应账号列表 HUD                                │
│    aih usage           用量 Braille 波形与成本分布                       │
│    aih doctor          宿主 / DB / 网络健康诊断                          │
│    aih server status   服务端口、PID 与自启状态                          │
│    aih clip ls         Lumen 剪贴板历史列表                              │
│    aih <p> models      只读目标 Server 模型目录                          │
│    aih man             生成并打开离线交互式命令手册（641 条命令）        │
╰─────────────────────────────────────────────────────────────────────────╯
```

> 以上为 CLI HUD 布局与真实命令语法示意，不包含个人账号数据或虚构用量指标。

## 三种推理运行路径

<p align="center">
  <img src="site/assets/gateway-flow.svg" alt="Gateway 账号池、固定账号 Relay 与 Native Direct 三种推理运行路径对比" width="100%" />
</p>

| 运行模式 | 示例命令 | 账号来源 | 是否经过 AIH Server | 行为说明 |
| --- | --- | --- | --- | --- |
| **Gateway 账号池** | `aih codex` | 所选 Server 的账号池 | 是 | 经 Server 路由与适配器转发至上游，适合日常池化调度。 |
| **固定账号 Relay** | `aih codex relay 1` | 目标 Server 的账号 `1` | 是 | 锁定指定账号经 Server 转发；失败保留原错误，不会自动切换。 |
| **Native Direct** | `aih codex 1` | 本地原生账号 `1` | 否 | 原生客户端直连上游，与远程 Server 同名编号彼此独立。 |

示例编号 `1` 需替换为实际账号。详见[账号与推理指南](docs/guides/accounts.md)。

## 快速开始

### 1. 检查并启动本地服务

```sh
aih --help
aih server status
aih server start
```

打开 WebUI Cyber HUD 工作台：`http://127.0.0.1:9527/ui/`，配置本机 Server 与 Management Key，在「账号管理」登录或添加账号，再到「模型目录」刷新可用模型。随后用 CLI 验证：

```sh
aih ls
aih usage
aih doctor
aih codex models --json
aih codex
```

### 2. 打开离线交互式命令手册

```sh
aih man                 # 生成并打开单文件离线手册（641 条命令，与 TAB 补全同源）
aih man --no-open       # 仅生成 HTML 并打印路径
aih man --json          # 导出全部命令条目 JSON 供脚本消费
```

### 3. 从源码构建

准备 **Go 1.26+**、**Node.js 22+**（含 `node:sqlite`）与 **pnpm 10.11.0**：

```sh
pnpm install
pnpm --dir web install
npm run go:build        # 编译 Go CLI/Server 并生成 dist/man/index.html
npm run web:build       # 构建 WebUI Cyber HUD（web/dist）
```

构建后可执行 `./bin/aih --help`（Windows 见 `bin\native\win32-x64\aih-go.exe --help`）。完整安装、卸载与跨设备连接见[开始使用指南](docs/guides/quick-start.md)。

## 文档中心

| 主题 | GitHub Pages（Cyber HUD 交互版） | 仓库 Markdown |
| --- | --- | --- |
| 开始使用与版本边界 | [打开指南](https://madou1217.github.io/ai_home/guides/quick-start.html) | [docs/guides/quick-start.md](docs/guides/quick-start.md) |
| Server 与连接 | [打开指南](https://madou1217.github.io/ai_home/guides/server.html) | [docs/guides/server.md](docs/guides/server.md) |
| 账号与三种推理路径 | [打开指南](https://madou1217.github.io/ai_home/guides/accounts.html) | [docs/guides/accounts.md](docs/guides/accounts.md) |
| 会话与工作区 | [打开指南](https://madou1217.github.io/ai_home/guides/workspaces.html) | [docs/guides/workspaces.md](docs/guides/workspaces.md) |
| 插件管理 | [打开指南](https://madou1217.github.io/ai_home/guides/plugins.html) | [docs/guides/plugins.md](docs/guides/plugins.md) |
| 用量与运行管理 | [打开指南](https://madou1217.github.io/ai_home/guides/operations.html) | [docs/guides/operations.md](docs/guides/operations.md) |
| 故障处理 | [打开指南](https://madou1217.github.io/ai_home/guides/troubleshooting.html) | [docs/guides/troubleshooting.md](docs/guides/troubleshooting.md) |
| 支持范围与验证说明 | [支持清单](https://madou1217.github.io/ai_home/guides/capabilities.html) · [验证说明](https://madou1217.github.io/ai_home/guides/verification.html) | [docs/capabilities.md](docs/capabilities.md) · [docs/guides/verification.md](docs/guides/verification.md) |
| Cyber HUD 设计规范 | — | [web/DESIGN.md](web/DESIGN.md) |

## 数据来源与维护

- 网站与能力清单唯一真源：[`docs/capabilities.json`](docs/capabilities.json)，通过 `node scripts/build-docs-site.cjs` 生成 [`docs/capabilities.md`](docs/capabilities.md) 与 `site/`。
- CI 自动执行 `node scripts/build-docs-site.cjs --check` 与 JS 语法校验；GitHub Pages 的交互流程用于演示真实实现顺序，实际设备状态与任务结果需在目标 Server 上核对。
- 文档维护流程见 [docs/remote/documentation-process.md](docs/remote/documentation-process.md)。

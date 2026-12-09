# Lingua 完整需求追溯与开发交接文档

> 文档日期：2026-12-06  
> 项目：AI Home / Lingua 独立翻译客户端  
> 仓库：`/Users/model/projects/feature/ai_home`  
> 本文用途：供其他开发者分工接手。本文按“用户原始目标 → 需求拆分 → 已有实现/证据 → 当前状态 → 剩余验收”组织，不把编译通过等同于真实 GUI 验收通过。

---

## 0. 会话追溯与证据口径

### 0.1 必须从这里续接

本次文档是从以下会话继续整理，不是另起一套产品定义：

- **续接锚点会话 ID：** `6b124d21-a268-83ee-a0fd-4524ae68c3c0`
- **本轮续接内容：** 继续推进 Lingua macOS GUI 验收；此前已在同一项目工作流中推进跨平台客户端重构、桌面端原生能力、翻译服务和 Provider 插件化。
- **本轮最新验收记录：** 2026-12-06，Runner preflight 当前返回 `blocked_no_interactive_gui`。这表示远程 shell 没有处于活动的 macOS 登录桌面会话，不表示 Lingua 应用功能失败。
- **关联项目路径：** `/Users/model/projects/feature/ai_home`
- **专用 GUI Runner worktree：** `/private/tmp/aih-lingua-macos-gui-runner-20261205`
- **当前 Runner 分支：** `test/lingua-macos-gui-runner-20261205`

早期需求讨论集中在 2026-11-29 至 2026-12-01 的 Lingua 重构和验收阶段；2026-12-03 至 2026-12-06 的工作主要是收敛原生能力、系统级划词和 macOS GUI 闭环。本文将仓库中已有验收报告、验证文档与续接会话中确认的事实合并呈现。

### 0.2 如何理解状态

| 状态 | 定义 |
|---|---|
| **已完成（证据通过）** | 有实际运行、测试或验收证据支持；注明环境和边界。 |
| **部分完成** | 核心路径存在，但有配置、平台、边界或体验未闭环。 |
| **待验收** | 代码/构建可能已具备，但指定环境下的真实交互未完成。 |
| **未完成/明确缺失** | 当前文档或代码说明明确指出尚未实现。 |
| **排除项** | 用户明确要求不投入本轮时间，不能擅自重新纳入范围。 |
| **需复核** | 历史报告有通过记录，但当前代码版本/分支/资源版本需要重新核对。 |

**验收原则：**
1. 编译通过 ≠ GUI 交互通过。
2. 单元测试通过 ≠ 系统权限、焦点、快捷键、剪贴板和跨应用自动化通过。
3. 用 loopback fixture / synthetic credential 验证协议，不代表商业 Provider 在线可用或翻译质量通过。
4. 某一平台的实际 GUI 通过，不代表所有操作系统版本、桌面环境和显示服务器均通过。
5. 本文记录的是项目现状，不替代接手开发者对当前 HEAD 和目标分支的代码复核。

### 0.3 原始目标摘要

用户在 2026-11-29 明确要求重新构建客户端体系，核心表达包括：

- “必须 1:1 还原所有客户端。”
- “摒弃历史客户端包袱、必须重新构建。”
- 接受保留 Go 翻译服务/协议，但不沿用旧 React、Swift/WinForms 和旧扩展 UI。
- 目标不是简单移植旧界面，而是形成新的 Web、浏览器扩展和原生桌面客户端，并完成真实交互验收。

后续讨论进一步补充：高可用、流式翻译、系统级划词、图片粘贴/OCR、统一 Provider 插件契约、缓存一致性、单实例升级交接、跨平台 GUI 验收，以及清理旧计费/用量逻辑。

---

## 1. 产品范围与非目标

### 1.1 本项目要交付什么

Lingua 是一套独立翻译客户端，至少包含：

1. **Web 客户端**：在 AI Home WebUI 中可访问，具有独立翻译工作区。
2. **原生桌面客户端**：macOS、Windows、Linux。
3. **浏览器扩展**：Chromium MV3（Chrome / Edge）；Firefox 本轮明确排除验收投入。
4. **统一翻译运行时**：标准推理 API、Provider 插件执行、流式事件、取消、缓存、历史和路由。
5. **系统级桌面能力**：剪贴板、图片粘贴、OCR、全局快捷键、辅助功能/自动化 API 选区读取、划词浮窗。
6. **稳定的客户端生命周期**：单实例、版本升级交接、状态恢复、原生窗口行为。
7. **一致的产品体验**：相同的翻译能力与配置概念在 Web、桌面和扩展中保持一致；平台原生能力按系统边界实现。

### 1.2 明确不做 / 不应回退

- 不复用旧客户端的 UI 代码和历史架构包袱；Go 翻译服务和协议可以保留。
- 不引入独立计费、额度、用量统计或限流账本。用户明确要求个人工具不需要这些概念；Provider 契约也规定不建立独立 billing/quota ledger。
- 不把 AIH 管理密钥当作普通翻译 API Key 使用；翻译客户端使用标准推理接口和普通 API Key，不应向客户端暴露管理接口能力。
- 不做被动、持续的系统全局选区监听；macOS 选区读取仅在用户明确触发时请求，避免静默监控。
- 不通过模拟复制（synthetic copy）偷偷读取其他应用文本；系统选区读取走平台公开的 Accessibility / UI Automation / X11 机制。
- Linux Wayland 当前明确不承诺全局选区读取，使用剪贴板翻译路径。
- **Firefox 本轮明确不验收**，不要消耗时间做 Firefox GUI 回归。
- 商业 Provider 的真实在线调用/质量未提供商业密钥，本轮 fixture 验收不应被描述成商业服务验收。
- 不擅自修改用户机器的系统 SDK、权限、全局环境或现有应用数据来绕过测试限制。
- 不得把旧版原生标题栏按钮替换成网页模拟按钮；最小化、最大化、关闭及窗口移动由操作系统原生行为负责。
- 不使用黑色/黑底作为产品主视觉方向；整体视觉要克制、清晰、精致，避免“普通网页套壳”的观感。

---

## 2. 需求总览与进度矩阵

| ID | 需求主题 | 原始目标/需求描述 | 当前进度 | 主要证据/待办 |
|---|---|---|---|---|
| LQ-01 | 客户端整体重构 | 摒弃旧客户端包袱，重新构建；允许保留 Go 翻译服务/协议 | **已完成基础重构，需持续防回退** | `lingua/` 独立工程；README；11/29、12/01 验收 |
| LQ-02 | Web / Desktop / Extension 一致性 | 所有客户端能力 1:1 对齐；交互概念和设置一致 | **部分完成** | Web、Edge MV3、三平台桌面有真实验收；配置自动同步仍有限制 |
| LQ-03 | 现代化 UI / UX | 重新设计，不能只是旧 UI 换皮；精致、清晰、统一、微交互自然 | **部分完成，需设计验收** | `lingua/VALIDATION.md` 记录页面、布局、动效、控件验收；后续需复核当前资源 |
| LQ-04 | 标准推理 API / Key | 普通 API Key 走标准 OpenAI-compatible 推理接口；不能误用 AIH 管理 Key | **架构已调整，客户端间配置体验部分完成** | `lingua/README.md` 0.8.0；Provider contract；Web/桌面/扩展凭据存储边界 |
| LQ-05 | Provider 独立插件化 | 第三方 Provider 独立插件，按声明能力执行，不再写死模糊能力 | **核心契约与迁移已完成，扩展性仍需持续验收** | `docs/plugins/translation-provider-contract.md`；7 个 Provider 迁移与生命周期测试 |
| LQ-06 | 真正流式翻译 | 上游有流式数据就实时显示；不能等完整响应后假装逐字输出 | **已完成核心协议和客户端链路，商业端到端待密钥** | Provider contract；SSE/取消/部分输出 fault matrix |
| LQ-07 | 取消、重试和错误处理 | 用户取消要真正取消上游；部分输出后不能自动重放；错误需可判断 | **已完成核心逻辑验证** | 12 并发合并、429 fallback、partial SSE no replay、上游取消等测试 |
| LQ-08 | 持久化缓存统一 | WebUI、Web Lingua、桌面及服务端的缓存边界明确，重启后有效 | **服务端缓存已验证；各客户端配置/本地缓存统一部分完成** | 12/01 client acceptance、Provider contract |
| LQ-09 | 翻译历史 | 实际翻译可落历史并在重启/升级后保留 | **核心 GUI 流程通过；跨端历史同步未证明** | 12/01 三平台 GUI、升级/回滚记录 |
| LQ-10 | 浏览器扩展 | 页面翻译、DOM 注入/恢复、设置持久化、Popup/Options、重新加载后仍工作 | **Edge MV3 核心通过；Chrome 独立完整矩阵需复核** | 12/01 27/27 浏览器验收；11/29 Edge MV3 测试 |
| LQ-11 | 划词设置与扩展 onboarding | 划词设置集中管理；扩展安装/连接引导清晰，不重复维护两套配置 | **部分完成** | `lingua/README.md` 0.5.0；扩展设置和配置码导入；跨客户端自动同步不完整 |
| LQ-12 | 图片粘贴/拖拽/导入 | 支持粘贴截图、打开文件、拖入图片，并进入图片翻译工作流 | **代码与基础功能已有；最新 GUI 闭环需按平台复核** | README 图片翻译说明；本轮续接曾确认 Phase 1 图片粘贴可用 |
| LQ-13 | OCR | 本地 OCR，多引擎候选/核对；按 OS 选择原生引擎 | **核心实现存在，语言包和各平台运行环境需逐项验收** | Apple Vision、Windows OCR、Linux Tesseract、RapidOCR 文档 |
| LQ-14 | PDF / DOCX 结构化翻译 | 识别文档结构并保留布局/段落/表格等结构 | **未完成/不应标记完成** | README 明确 PDF/DOCX layout parsing 尚未实现 |
| LQ-15 | 系统级选区读取 | macOS AX、Windows UIA、Linux X11；只在明确触发时读取 | **实现/契约已有；最新 macOS GUI 验收阻塞，Windows/Linux 需按当前版本复核** | README 0.6.0；桌面回归文档；本轮 GUI Runner |
| LQ-16 | 全局快捷键 | 通过 OS 注册快捷键启动翻译，不依赖主窗口焦点 | **实现已有；系统级真实交互待验收** | README 0.6.0；Rust 单测覆盖不等于真实快捷键验收 |
| LQ-17 | 原生划词浮窗 | 独立 WebView/原生快速窗口，显示翻译、支持停止/重试/关闭 | **实现已有；最新 macOS GUI 链路待验收** | README 0.6.0；本轮验收待办 |
| LQ-18 | 单实例与升级交接 | 同版本/旧版本启动激活已有实例并退出；新版本优雅交接，恢复窗口和草稿 | **核心实现与单测已完成；当前平台回归需持续覆盖** | README Native single-instance lifecycle；Rust tests |
| LQ-19 | 原生窗口与系统行为 | 保留原生标题栏按钮；窗口尺寸/焦点/圆角/滚动条/控件行为精细化 | **大部分已完成，平台视觉差异需按 OS 验收** | VALIDATION.md 11/29–11/30 记录 |
| LQ-20 | 跨平台构建 | macOS ARM64、Windows x64、Linux x64 可构建和运行 | **基础构建和真实 GUI 翻译通过；发行级签名等另计** | 12/01 reports；本轮 Rust Release build |
| LQ-21 | 安装、升级、回滚 | 包安装/替换/升级/回滚不丢数据 | **部分完成，边界清楚** | 12/01 RC review；Linux系统安装/卸载通过；跨版本验证有平台差异 |
| LQ-22 | 高可用和数据安全 | 取消、缓存权限、密钥隔离、插件生命周期、崩溃恢复 | **核心故障矩阵通过；独立安全审计未完成** | 12/01 RC review/final gate |
| LQ-23 | 无计费/用量系统 | 个人翻译工具不需要独立计费、用量统计和限流逻辑 | **按目标已落实到 Provider 契约；需防止新增回归** | Provider contract 明确无 billing/quota ledger |
| LQ-24 | 文档与可交接性 | 有短而易懂的使用/构建/验收说明，方便其他开发者接手 | **部分完成；本文补充总需求追溯** | README、VALIDATION、desktop testing、本文 |

---

## 3. 分项需求说明、实现边界与验收标准

### LQ-01：客户端整体重构（P0）

**原始需求**
- 2026-11-29：用户明确要求所有客户端重新构建，不能继续背负旧客户端实现。
- 允许复用 Go 翻译服务和协议，不等于允许复用旧客户端 UI/状态管理。

**需求描述**
- Web、桌面、扩展使用新的独立 Lingua 工程。
- 旧 React 客户端 UI、旧 Swift/WinForms UI、旧扩展 UI 不作为新客户端基础。
- 客户端资源由独立工程构建和打包，桌面端嵌入 Web/Extension 资源。

**现状**
- `lingua/` 已作为独立客户端工程存在。
- README 明确声明没有导入历史客户端 UI 模块。
- 桌面 Tauri 原生端通过构建脚本嵌入 Desktop、Chromium 和 Firefox 资源（Firefox 构建产物存在不代表本轮要验收 Firefox）。

**验收标准**
- 新客户端代码不依赖旧 UI 模块。
- Web / Desktop / Extension 的构建入口和资源版本可追踪。
- 每次桌面发布的 build-info 与 UI revision 一致。
- 对旧客户端的兼容只保留必要协议/数据迁移，不重新引入旧 UI。

### LQ-02：Web、桌面、扩展能力一致性（P0）

**原始需求**
- 用户要求“必须 1:1 还原所有客户端”。
- 这里的 1:1 应理解为核心产品能力和操作语义一致，而不是要求所有 OS 的原生控件像素完全相同。

**需求描述**
- 翻译输入、源/目标语言、Provider/模型、术语表、站点规则、历史、取消、错误提示、划词配置等核心概念保持一致。
- 桌面额外提供系统能力；扩展额外提供网页 DOM 注入和页面上下文能力。
- Web/桌面/扩展的配置来源、导入导出、凭据边界要清晰。

**现状**
- 2026-11-29 实际浏览器验证覆盖 Web 九个主页面、七个扩展设置页；Edge MV3 Options、Popup、content injection 和存储恢复有测试。
- 2026-12-01 实际 Edge + AIH Server + Plugin Host 27/27 通过，包含 Web Lingua、MV3 Worker 和 content script。
- 桌面三平台实际翻译/缓存/历史已有 12/01 验收证据。
- 但 README 明确说明 Web/Desktop 的凭据为 session-only，扩展凭据存储在 extension-local storage；Web/Desktop 扩展偏好通过 export/import 转移，不是所有配置自动跨端同步。

**待办**
- 对照当前三个客户端逐项生成 capability matrix。
- 标出“共用能力”“平台专属能力”“因 OS 限制不可提供的能力”。
- 对用户可见的配置项统一名称、默认值、错误状态和说明。
- 不要将“自动跨端同步”写成已经完成。

### LQ-03：UI / UX 重新设计（P1）

**原始需求与设计约束**
- 不能只是旧界面换皮；整体要精致、清晰、现代。
- 不要做成普通网页套壳；桌面端要有明确的原生应用感，但不应擅自改造系统标题栏。
- 保留标准最小化、最大化、关闭行为。
- 视觉方向偏圆润、克制、轻量；避免黑色/黑底主视觉。
- 细滚动条、合理 padding、清楚的面包屑、统一控件、自然微交互。

**现状**
- `lingua/VALIDATION.md` 记录 11/29 的原生标题栏恢复、圆角工作区、motion 收敛、桌面控件精修。
- 11/30 记录统一 controls.css/select.js，滚动条和下拉弹层跨 Web、桌面、扩展共享，14/14 controls regression、15/15 motion regression 通过。
- 原生标题栏由操作系统管理；未复制自定义 caption buttons。
- UI revision 在 12/01 记录为 `8046c76e1c96746d`，版本 `0.15.0`。

**待办**
- 设计负责人以当前 HEAD 截图为准做一次全页面 review，不要仅引用 11/30 历史截图。
- 重点检查窄窗口、长文本、扩展 Popup、设置页密度、选中态 padding、hover/focus/disabled/loading 状态。
- 检查浅色主题及用户要求的非黑色主视觉；暗色支持是否保留应以当前实现和用户明确要求为准，不能擅自删功能。
- 桌面原生标题栏仍由 OS 管理，不得重新实现网页按钮。

### LQ-04：标准推理 API 与 API Key（P0）

**原始问题**
- 用户指出 Lingua API Key 配置没有正确从 WebUI 复用/持久化，并指出曾把 AIH management key 当成 API Key 使用。
- 用户要求区分普通推理凭据与管理凭据。

**目标**
- 客户端调用标准 OpenAI-compatible inference API（模型目录和 Chat Completions）。
- 使用普通 API Key；不让客户端通过管理 API 读取或修改 Provider 配置。
- 密钥不进入普通状态响应、日志、导出文件或浏览器页面可见字段。
- Web/Desktop 凭据为 session-only；扩展凭据使用扩展本地存储。配置文件导入导出不得包含密钥。

**现状**
- Lingua 0.8.0 文档记录：客户端统一使用普通 API Key 和标准模型目录/流式 Chat Completions；移除了服务端设置/Provider mutation 与控制平面凭据继承。
- 12/01 验收：Studio Provider 面板读取已有 secret-configured 状态但不返回 Key；Web Lingua 在 WebUI 授权环境复用授权和共享缓存。
- README 当前说明 Web/Desktop 手动输入凭据为 session-only；扩展凭据在 extension-local storage，不进入 sync storage 或导出配置。

**未闭环点**
- “WebUI 已登录状态”和“用户单独填写的普通推理 API Key”是两个概念，交接开发者必须先厘清产品最终凭据模型。
- Web Lingua 在 WebUI 内复用授权有历史通过证据；桌面独立运行不应自动继承管理密钥。
- 若用户仍要求普通 API Key 跨 Web/Desktop 持久化或同步，需要单独定义安全存储、同步授权、撤销和多端冲突规则；当前 README 不能被解释为已实现跨客户端密钥同步。

**验收标准**
- 使用普通 API Key 可完成 models + chat/completions。
- 不能通过客户端请求管理 API。
- UI/API 响应、日志、profile export 不泄漏密钥。
- 错误 Key、无权限、endpoint 不合法和远程 HTTP 明确失败。
- Web、桌面、扩展的凭据持久化策略在 UI 文案和文档中一致且明确。

### LQ-05：第三方 Provider 独立插件化（P0）

**原始需求**
- 用户要求第三方 Provider 独立插件化，能力不能靠模糊的固定配置推断。
- Provider 应声明自己支持什么操作和流式能力。

**已落地架构**
- `translation.provider` 插件贡献一个翻译 Provider。
- 插件包独立包含 `plugin.json`、`descriptor.json`、`index.js`。
- descriptor 是能力和配置字段的单一事实来源。
- 支持能力：selection、batch、page、replace；至少声明一种。
- streaming 是独立能力，不应由 operation 类型推断。
- Translation Runtime 负责路由、公共 prompt、配置、持久化缓存；插件负责上游执行。
- release-owned Provider 和独立安装 Provider 使用不同身份与配置 owner。
- 7 个旧 Provider ID 和旧 KV 配置记录迁移时保留，不复制/重写密钥。
- Provider 缺失时显示 unavailable，不回退到旧的直接 HTTP adapter。

**证据**
- `docs/plugins/translation-provider-contract.md`
- 2026-12-01 七个 Provider 迁移、配置字节保持、插件生命周期、缓存和重启验证通过。
- 12/01 fault matrix 覆盖 429 fallback、partial SSE no replay、12 路相同请求合并、未授权缓存拒绝、取消上游、缓存损坏 fail-open、Host crash recovery、40 次连续请求。

**验收标准**
- 新 Provider 只需新增插件包，不修改核心翻译 Runtime。
- descriptor 不合法或身份冲突时不能激活。
- 凭据按 owner 隔离；status 不返回 secret。
- 插件 Host generation 切换和崩溃恢复正确。
- 不引入独立 billing/quota ledger。

### LQ-06 / LQ-07：流式翻译、取消和错误恢复（P0）

**需求描述**
- 上游真实 SSE chunk 到达后，客户端应立即显示。
- 不允许等待完整结果后再模拟打字效果。
- 用户停止翻译时，必须取消对应上游请求。
- 已输出部分文本后，不能自动切换 Provider 并重放请求，避免重复内容或语义污染。
- 对超时、429、权限错误、部分输出、缓存异常和 Provider 不可用进行明确区分。

**当前实现契约**
- 插件可调用 `context.emitTranslationDelta(content)` 发出真实 chunk。
- 完成时返回 `{done: true, usage?}`；非流式 Provider 返回完整 `{text, usage?}`。
- `streamOptional` 可允许无 delta 的完整结果，但不能伪造增量。
- 错误格式为 `{error: {code, status?, retryable?}}`。
- caller cancellation 与 plugin attempt deadline 分开处理。
- 部分 SSE 后不自动重放；取消后不得返回缓存成功。

**现状**
- Go 回归组 translation、pluginhost、desktoptranslation、webuitranslationapi 通过。
- 故障注入矩阵通过；无商业 Provider 在线调用证明。

### LQ-08 / LQ-09：缓存与历史（P0）

**目标**
- 相同输入、prompt、Provider 配置、授权范围和插件版本应命中缓存。
- Server 重启后缓存仍有效。
- 未授权请求不能命中其他授权主体的缓存。
- Web Lingua 与 WebUI 在同一授权范围下可共享服务端缓存。
- 独立桌面 Runtime 有自己的本地缓存范围，不借用 Server 管理凭据。
- 历史应真实记录翻译结果，并在同版本重启/升级测试中保留。

**现状**
- 12/01 浏览器和三平台 GUI 验收均包含 cache hit、uncached new source、repeat cache hit、history。
- 7 个 Provider 迁移和缓存重启测试通过。
- 缓存 key 绑定 prompt、authorization scope、route chain、Provider config snapshot、package revision。
- WebUI/Lingua server route 的缓存共享有证据；桌面独立 Runtime 使用独立缓存 scope。
- 跨客户端历史数据库同步不是已有验收结论，不能假定已完成。

### LQ-10 / LQ-11：浏览器扩展和设置 onboarding（P1）

**需求描述**
- 扩展包括 Options、Popup、content script / worker。
- 能将翻译结果注入页面，恢复原始 DOM，重新加载后仍可工作。
- 未配置授权时不能静默显示“翻译成功”。
- 相同语言页面应跳过翻译；取消请求要防止旧响应覆盖新状态。
- 划词设置集中管理，安装/连接中心链接到统一设置页，避免 Web 和扩展维护两套不同规则。

**现状**
- Edge 实际 MV3 Worker、content script、Options、Popup、持久化和 reload 通过。
- 12/01 browser matrix 27/27、零页面 JS errors。
- Web 九个页面、七个 extension settings tabs 有交互测试。
- 配置码导入可将支持的偏好、站点规则、术语表、主题和 endpoint 迁移到实际扩展；不会转移凭据或历史。
- Chrome 完整安装验收需要复核；Firefox 按用户要求排除。
- README 仍列出部分高级扩展设置未完成的历史说明，接手人应核对当前代码和最新测试，不能只看某一次通过。

### LQ-12 / LQ-13：图片粘贴、图片翻译和 OCR（P1）

**目标**
- 支持从文件打开、剪贴板粘贴图片、拖入截图。
- 图片进入可校对的 OCR 工作流，再调用翻译服务。
- OCR 默认本地执行，避免图片默认上传第三方 OCR。
- 多引擎核对能展示各引擎转写、分歧和缺失组件。

**平台 OCR**
- macOS：Apple Vision。
- Windows：Windows OCR，依赖系统安装的识别语言。
- Linux：Tesseract，依赖对应语言包。
- 可选 RapidOCR：Python 3.12 + `rapidocr-onnxruntime==1.4.4`。

**现状**
- 本轮续接前用户确认 Phase 1 图片粘贴到 AIH 已可用。
- README 有完整图片翻译与 OCR 使用说明；Rust 单测覆盖 PNG 签名、文件名白名单、大小限制和落盘。
- macOS Vision 曾有真实截图识别记录；Windows/Linux 引擎依赖安装和语言包不同。
- **仍需当前版本在 macOS、Windows、Linux 分别做真实剪贴板粘贴和 OCR GUI 验收**，不能仅凭图片收件箱单测判定闭环。

### LQ-14：PDF / DOCX 结构化翻译（P2，当前未完成）

**需求描述**
- 支持 PDF、DOCX 内容提取，保留段落、标题、列表、表格等结构。
- 输出尽量保持原文档结构和阅读顺序。

**现状**
- `lingua/README.md` 明确写明 PDF/DOCX layout parsing 尚未实现。
- 不要把 TXT、Markdown、SRT、CSV 的支持误报为 PDF/DOCX 完成。

**建议拆分**
1. 格式解析与结构 AST。
2. 文本节点翻译、上下文和术语表注入。
3. 结构回写和样式保留。
4. 大文件分块、取消、失败恢复。
5. 文档级真实样例验收（复杂表格、页眉页脚、脚注、双栏 PDF 等）。

### LQ-15 / LQ-16 / LQ-17：系统级划词、全局快捷键和原生浮窗（P0 验收项）

**原始目标**
- 用户希望跨应用选择文本后可触发翻译，不再要求先切回主工作台手动粘贴。
- 选区设置集中管理。
- 使用 OS 原生快捷键和平台无障碍/自动化能力读取选区。
- 浮窗应独立、轻量，不应把主工作台强行弹出作为唯一交互。

**平台实现边界**
- macOS：用户明确触发后，通过 Accessibility API 读取 focused selection；需要用户授予 Accessibility 权限。
- Windows：UI Automation TextPattern；排除密码控件。
- Linux X11：读取显式 Primary Selection。
- Linux Wayland：当前明确 clipboard-only，不承诺系统全局选区读取。
- 快捷键：README 记录 Ctrl+Alt+Y；注册失败不能阻止主工作台启动。
- 快速翻译窗口是独立 WebView，由 Rust 内存请求状态驱动；窗口关闭取消请求；支持 retry/stop/partial text；使用 revision guard 防止过期回调覆盖新结果。

**2026-12-06 当前 macOS GUI 续接状态**
- 之前的 preflight 曾在真实登录桌面基线通过，能看到 Lingua 窗口并识别活动显示器。
- 2026-12-06 本轮远程环境 preflight 返回：
  - `console session: false`
  - `login complete: false`
  - `display: 0x0`
  - `Lingua app: false, visible windows: 0`
  - Runner Accessibility permission false
  - clipboard text type false
- 这代表当前远程 shell 不在活动登录桌面会话，无法继续真实 GUI 操作；**不能把它归类为 Lingua 功能失败，也不能把 Runner Accessibility 状态当作 Lingua 自身 TCC 状态**。
- 曾尝试从非 GUI 会话用 LaunchServices 启动旧 app，得到 `kLSNoExecutableErr`；随后验证 app bundle executable 存在且 codesign valid。由于无 GUI 会话，这条启动结果不构成应用缺陷证据。

**本轮已完成的构建修复**
- `internal/runtime/desktopbuild/mac.go`：修复 ICNS 生成。原先通过 `sips` 生成 iconset 后调用 `iconutil -c icns` 会报 `Invalid Iconset`；现在直接编码 ICNS 容器和 10 个 PNG chunk。
- 新增 `internal/runtime/desktopbuild/icns_test.go`：验证 ICNS 编码，并在 macOS 集成测试中用 `iconutil -c iconset` 反向解码，检查 10 个标准图标尺寸。
- `internal/runtime/desktoplauncher/launcher.go`：启动/重启构建超时从 3 分钟调至 12 分钟。Swift 完整编译约 181 秒，原 3 分钟限制不足；build helper 内部编译 deadline 为 10 分钟，外层 12 分钟留出打包余量。
- 本轮验证：Go 指定包测试通过；`node lingua/build.mjs` 通过；Rust 24/24；Rust Release build 通过；macOS Swift helper protocol-only 构建和协议握手退出 0；AppIcon.icns 可反向解码 10 个图标；codesign strict verify 通过。
- 以上均为构建/协议证据，**不是系统级划词 GUI 验收通过**。

**下一步真实验收顺序**
1. 用户恢复 Mac mini `model` 用户的正常桌面登录会话，保持显示器/GUI session 活动。
2. 运行 Runner preflight，要求 console session、login complete、非 0×0 display、Lingua 可见窗口均成立。
3. 打开 Lingua「系统级划词」设置，点击“检查状态”。
4. 单独确认 Lingua 自身 Accessibility/TCC 状态，不混淆 Runner 的辅助功能权限。
5. 在真实第三方应用中选中普通文本，触发 Ctrl+Alt+Y 或配置快捷键。
6. 验证 AX selection → 快捷键 → 原生划词浮窗 → 流式结果。
7. 验证无权限、密码字段、无选区、快捷键冲突、关闭浮窗取消请求、快速连续触发时的状态一致性。
8. 最后验证主工作台仍可正常打开、焦点、最小化、最大化、关闭。

### LQ-18：单实例与版本升级交接（P1）

**目标**
- 同版本或旧版本启动时，激活已运行的实例并退出新进程。
- 新版本启动时，请求旧版本优雅交接；旧进程释放锁后新版本启动。
- 恢复窗口位置和当前草稿；交接数据短暂存在，不包含管理凭据。
- 无响应旧进程时 fail closed；OCR CLI worker 不受 GUI 单实例锁约束。

**现状**
- README 记录自 0.4.x 使用 per-user OS file lock + authenticated loopback IPC。
- Rust 单元测试覆盖单实例、版本激活和升级交接。
- 2026-12-06 Rust 24/24 通过。
- 仍需在真实桌面下验证窗口焦点、交接过程、草稿恢复和不同版本启动行为。

### LQ-19：原生窗口和视觉一致性（P1）

**目标**
- 原生标题栏按钮由 OS 提供。
- 不创建网页模拟标题栏，不接管系统窗口按钮事件。
- 页面主体可以有圆角、卡片和精细滚动条，但窗口外框/标题栏尊重平台规则。
- 动画取消旧 transition，避免快速导航时状态错乱；支持 reduced motion。
- 窗口启动尺寸不超出 work area。

**历史证据**
- 11/29：macOS native AX title/close/minimize/zoom 控件存在；Windows native frame flags 存在；Linux 使用 GTK/WM 原生装饰。
- 11/29：圆角工作区、12px surface、14px card、窗口裁剪等几何验证。
- 11/30：统一下拉和滚动条，controls 14/14、motion 15/15。
- 这些记录是当时对应 revision 的证据；接手人需核对当前 revision 是否仍保持。

### LQ-20 / LQ-21：跨平台构建、安装、升级（P0/P1）

**历史 12/01 证据**
- macOS ARM64、Windows x64、Linux amd64 都有真实 GUI 翻译、缓存和历史验收。
- Windows 安装、同版本重装、卸载流程通过（测试环境，未删除用户数据）。
- Linux Debian 包安装/移除有单独通过记录；macOS/Windows 跨版本替换和回滚通过。
- Linux 完整跨版本 GUI rollback 曾受 WSLg/显示连接问题影响，不能误报全通过。
- macOS Developer ID 签名/公证和 Windows Authenticode 未完成；当前 RC 不等于公开发行签名包。

**2026-12-06 当前新增**
- Rust Release 构建通过。
- macOS 原生 Swift helper 完整构建和 protocol-only 握手通过。
- ICNS 修复和 strict codesign verify 通过。
- 当前活动 GUI session 不存在，不能进行本轮最新系统级 GUI 验收。

### LQ-22：可靠性、安全和高可用（P0）

**已验证**
- Provider generation 生命周期和配置 owner 隔离。
- 机密字段不出现在公开 status。
- 未授权缓存访问拒绝。
- endpoint scheme/userinfo/query/fragment 校验。
- caller cancellation 传播至上游。
- partial SSE 不重放。
- 429 fallback、并发相同请求 coalescing、缓存损坏 fail-open、Plugin Host 崩溃恢复。
- bounded workload 和 race detector 测试通过。

**尚未完成**
- 没有独立安全审计/渗透测试。
- 插件 Node Host 是受信任插件执行环境，不是恶意任意 JS 的 OS sandbox。
- 12/01 的 bounded soak 不是 1–2 小时长稳压测；不能把它描述为长时间 soak 完成。
- 商业 Provider 真实在线可用性与翻译质量未验证。

### LQ-23：移除计费、用量和限流概念（P0）

**原始需求**
- 用户明确表示这是个人翻译工具，不需要商业产品式计费/用量计量。
- Provider 不应自建独立 billing 或 quota ledger。

**当前要求**
- 不新增充值、套餐、余额、额度、调用计费、独立用量统计。
- 上游 Provider 返回 usage 字段仅可作为协议数据，不等于产品需要展示或保存用量账本。
- 限制/重试必须是稳定性控制，不应伪装成用户额度系统。

---

## 4. 已有测试和证据索引

### 4.1 仓库文档

| 文档 | 内容 | 使用方式 |
|---|---|---|
| `lingua/README.md` | 产品能力、凭据边界、OCR、单实例、划词、推理 API 说明 | 开发前先读 |
| `lingua/VALIDATION.md` | 11/29 至 11/30 的 Web、扩展、macOS/Windows/Linux、UI、动画和原生行为验证 | 追溯历史验收 |
| `docs/testing/lingua-desktop.md` | 构建命令、Rust 覆盖、平台 GUI 未覆盖边界 | 执行桌面测试 |
| `docs/plugins/translation-provider-contract.md` | Provider 插件契约、配置隔离、流式和缓存 | Provider 开发必读 |
| `docs/reports/2026-12-01-translation-client-acceptance.md` | 实际 Edge/Web/MV3 + 三平台桌面翻译验收 | 客户端功能证据 |
| `docs/reports/2026-12-01-translation-final-gate.md` | P0 回归、安全、稳定性 gate | 发布 gate 证据 |
| `docs/reports/2026-12-01-translation-rc-review.md` | RC review、包验收、升级回滚和未完成项 | 发布边界 |

### 4.2 可复现命令

在仓库根目录：

```bash
node lingua/build.mjs
cargo test --locked --manifest-path lingua/desktop/src-tauri/Cargo.toml
cargo build --release --locked --manifest-path lingua/desktop/src-tauri/Cargo.toml
```

说明：必须先运行 `node lingua/build.mjs`，因为 Rust 使用 `include_bytes!` 嵌入 `lingua/dist` 中的 Desktop 和扩展资源。

桌面端自动化覆盖包括：
- API Base URL、loopback HTTP、凭据、路径和资源白名单。
- 普通 API Key 格式。
- 直连和 Server route 请求体边界。
- OpenAI SSE 分片、结束标记、非法数据、输出上限。
- OCR 多引擎共识和大输入保护。
- 图片收件箱 PNG 签名、文件名白名单、大小限制和落盘。
- 单实例、版本激活和升级交接。
- 扩展资源完整性和重复安装幂等性。

### 4.3 本轮（2026-12-06）已执行结果

| 检查 | 结果 | 说明 |
|---|---|---|
| Go：desktoplauncher / desktopbuild / desktoptranslation | **PASS** | 使用离线 GOPROXY 环境执行 |
| `node lingua/build.mjs` | **PASS** | 前端和扩展资源构建 |
| Rust 单元测试 | **PASS 24/24** | `cargo test --locked` |
| Rust Release build | **PASS** | 当前目标机器构建 |
| Swift helper protocol-only | **PASS** | 完整原生构建、协议握手/配置/关闭 |
| ICNS 生成和 iconutil 反向解码 | **PASS** | 10 个标准尺寸图标 |
| macOS codesign strict verify | **PASS** | 本地测试签名验证 |
| macOS GUI preflight | **BLOCKED** | 当前无活动登录 GUI session；不是应用功能失败 |
| macOS AX 选区读取 | **待验收** | 需要真实登录桌面和 Lingua 自身 AX/TCC |
| 全局快捷键 | **待验收** | 同上 |
| 原生划词浮窗 | **待验收** | 同上 |

### 4.4 12/01 真实客户端验收边界

- Edge / Web / Chromium MV3：27/27 checks，0 页面 JS errors。
- macOS、Windows、Linux 原生 GUI：当时测试环境下均完成实际翻译、共享缓存命中、新文本翻译、重复请求缓存和历史展示。
- 这些测试使用 isolated AIH Server、synthetic credentials、loopback upstream；不代表商业 Provider 质量。
- Firefox 按用户要求不验收。
- 公开签名/公证、独立安全审计、长时间 soak 仍不是已完成项。

---

## 5. 当前代码与工作区边界（交接时必须遵守）

### 5.1 主工作区

- 路径：`/Users/model/projects/feature/ai_home`
- 当前分支：`main`（以执行交接时的 git status 为准）
- 用户原有未提交修改（续接时已记录）：
  - `cmd/aih-server/policy_env.go`
  - `web/config/routes.ts`
  - `web/src/components/hud/hud-nav.ts`
- 这些改动与 Lingua 本轮工作无关，**不得覆盖、reset、stash、checkout 覆盖或擅自提交**。

### 5.2 macOS GUI Runner worktree

- 路径：`/private/tmp/aih-lingua-macos-gui-runner-20261205`
- 分支：`test/lingua-macos-gui-runner-20261205`
- 本轮未提交的变更：
  - `internal/runtime/desktopbuild/mac.go`
  - `internal/runtime/desktoplauncher/launcher.go`
  - `internal/runtime/desktopbuild/icns_test.go`（新增）
- 变更用途：
  - ICNS 生成可靠性修复。
  - 构建超时 3 分钟提高至 12 分钟。
  - 新增 ICNS 编码和反向解码集成测试。
- 当前未 commit / push。需要先 review diff、验证影响范围，再决定是否 cherry-pick / merge；不要直接在主工作区复制粘贴覆盖。

### 5.3 清理规则

- 不要重建现有 GUI Runner。
- 不要删除仍有分支或进程引用的 worktree。
- 仅对确认 prunable 的失效 worktree metadata 做 prune。
- 临时构建文件和 protocol-only 数据可以在确认不再使用后清理；不要删除 `lingua/dist`、Cargo target 等后续构建还需要的资源。
- 本轮已清理临时 `/tmp/aih-server-lingua-iconfix` 和 protocol-only artifact；保留 Go/Cargo build cache。
- 不要因为 `git worktree list` 中出现大量其他任务 worktree，就清理与 Lingua 无关的分支或目录。

---

## 6. 建议分工（交给其他开发者）

> 下列是按依赖关系拆分的工作包。每个开发者必须先阅读本文件对应章节和仓库证据，不要重复造轮子。

| 工作包 | 范围 | 优先级 | 输入/依赖 | 完成定义 |
|---|---|---|---|---|
| WP-A：macOS 系统级划词验收 | AX/TCC、第三方应用选区、快捷键、浮窗、主窗口焦点 | **P0** | 需要活动 macOS 登录桌面；复用现有 Runner | 完成真实 GUI 端到端测试并留日志/截图 |
| WP-B：Windows 系统级划词验收 | UI Automation TextPattern、快捷键、浮窗、密码字段保护 | **P0** | Windows 交互桌面/VM | 当前版本真实 GUI 证据，不以编译代替 |
| WP-C：Linux 选区能力验收 | X11 Primary Selection；Wayland clipboard-only 边界 | **P1** | Ubuntu 桌面 X11/Wayland 环境 | 两种 session 分别记录能力边界与实际结果 |
| WP-D：凭据与跨端配置梳理 | WebUI 授权、普通 API Key、桌面 session-only、扩展 local storage、profile import/export | **P0** | 先确认最终产品凭据模型 | 一份明确数据流/安全边界，修复未满足项 |
| WP-E：跨客户端能力矩阵 | Web、Desktop、Edge/Chrome 扩展逐项对齐 | **P1** | WP-D 的配置边界 | 所有能力标注共享/平台独有/不支持并有测试 |
| WP-F：UI/UX 全量复核 | 页面密度、padding、选中态、Popup、滚动条、动效、主题 | **P1** | 当前 UI revision 截图 | 提交前后截图 + 交互回归 |
| WP-G：图片粘贴与 OCR 跨平台验收 | Clipboard image、文件/拖入、Vision/Windows OCR/Tesseract | **P1** | 三平台 GUI 和 OCR 语言资源 | 三平台分别真实验收，记录缺失语言包 |
| WP-H：PDF/DOCX 结构化翻译 | parser、AST、翻译、结构回写 | **P2** | 独立设计与样例集 | 复杂文档结构保持测试通过 |
| WP-I：Provider 插件扩展验证 | 新增第三方 Provider 示例、流式/非流式、取消、错误 | **P1** | Provider contract | 不改核心 Runtime 即可新增并通过契约测试 |
| WP-J：发布与安全 gate | 独立审查、长时间 soak、签名/公证、升级回滚 | **P2** | 发行凭据/审查人 | 不夸大内部 RC 证据，逐项完成发行 gate |

### 分工规则
- WP-A/B/C 可并行，但共享同一桌面设备时必须协调，不能同时操作焦点和权限弹窗。
- WP-D 是凭据模型的前置任务，不能让各客户端开发者自行假设“自动同步”。
- WP-F 不应先于 capability matrix 修改页面结构；避免 UI 改动掩盖功能缺口。
- WP-H 独立开发，不阻塞系统级划词闭环。
- 每个 WP 结束时提交：变更范围、测试命令、实际结果、截图/日志路径、未完成项和回滚方式。

---

## 7. P0 剩余闭环清单

按当前已知状态，下一阶段优先处理：

1. **恢复 macOS 活动登录桌面会话**，复跑 preflight。
2. 在 Lingua 系统级划词设置页点击“检查状态”，区分 Runner Accessibility 与 Lingua 自身 TCC。
3. 真实第三方应用选区读取 → 全局快捷键 → 原生浮窗 → 流式翻译完整链路。
4. 复核 Windows 当前版本 UIA 选区读取和全局快捷键，不只看 11/29 或 12/01 历史报告。
5. 明确 WebUI 授权、普通 API Key、桌面 session-only、扩展本地凭据之间的产品规则。
6. review Runner worktree 的三个未提交变更，决定是否纳入主线；不擅自提交。
7. 对当前 UI revision 做全客户端截图/交互复核，特别是设置页和扩展选中态/padding。

P0 通过条件：系统级划词在支持的平台上完成真实桌面交互，凭据模型不混淆，关键回归通过，未完成项如实记录。

---

## 8. 交接开发者的第一步

1. 先阅读本文第 0、1、2、5 节。
2. 查看 `git status --short`、`git worktree list`，确认实际工作区状态；不要假设本文路径状态永远不变。
3. 阅读 `lingua/README.md`、`lingua/VALIDATION.md`、`docs/testing/lingua-desktop.md` 和 Provider contract。
4. 认领一个 WP，先写清楚目标、输入、验收标准和不做的事。
5. 先复现已有测试，再改代码；禁止把历史通过结果重复包装成当前版本通过。
6. 每项完成后更新本文件的进度矩阵和证据路径。

**禁止事项：**
- 不得把 Firefox 加回本轮验收。
- 不得新增计费/额度/用量账本。
- 不得将 AIH 管理密钥用于普通翻译请求。
- 不得用编译成功冒充真实 GUI 通过。
- 不得重建或删除仍在使用的 Runner/worktree。
- 不得覆盖用户已有未提交改动。

---

## 9. 来源与追溯索引

### 会话来源

- **续接会话 ID：** `6b124d21-a268-83ee-a0fd-4524ae68c3c0`（本次交接文档的直接续接锚点）。
- **早期需求阶段：** 2026-11-29，用户提出所有客户端 1:1、摒弃旧客户端包袱、重新构建、保留 Go 服务/协议。
- **产品收敛阶段：** 2026-11-29 至 2026-12-01，围绕 Web、Edge MV3、原生桌面、Provider 插件化、缓存、流式、图片/OCR、单实例和跨平台 GUI 做实现与验收。
- **系统级划词阶段：** 2026-12-03 至 2026-12-06，继续收敛原生权限、选区读取、快捷键、划词浮窗和 macOS GUI Runner。
- 如果开发者需要逐字原话，应在 ChatGPT 会话历史中按上述日期和续接会话 ID 回溯原始用户消息；本文对无法逐字确认的历史内容使用“需求摘要”，不伪造逐字引文。

### 仓库证据

- `lingua/README.md`
- `lingua/VALIDATION.md`
- `docs/testing/lingua-desktop.md`
- `docs/plugins/translation-provider-contract.md`
- `docs/reports/2026-12-01-translation-client-acceptance.md`
- `docs/reports/2026-12-01-translation-final-gate.md`
- `docs/reports/2026-12-01-translation-rc-review.md`
- `/tmp/lingua-macos-gui-preflight-final-20261206.json`（当前 GUI 阻塞证据，若临时文件仍保留可复查）
- `/private/tmp/aih-lingua-macos-gui-runner-20261205`（当前 Runner worktree）

---

**交接结论：** Lingua 的基础客户端、Provider Runtime、流式翻译、缓存、Edge 扩展和三平台基础桌面翻译已经有较完整的实现及验收证据；当前最关键的未闭环项是系统级划词的真实 GUI 端到端验收、跨客户端凭据/配置边界澄清、当前 UI revision 的一致性复核，以及 PDF/DOCX 结构化翻译等明确未完成能力。接手开发者应以本文的状态矩阵和证据索引为基准，不要从零重做已通过的基础设施。

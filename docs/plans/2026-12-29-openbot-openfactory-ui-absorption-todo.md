# OpenBot / OpenFactory UI·交互·动画·终端效果 吸收 TodoList

> 更新：2026-12-29 ｜ 范围铁律：只吸收 **UI 设计、交互手感与动画表现**，不搬 handoff / factory 流水线 / 审批业务模型。
> 验收铁律：① 落在默认首屏或默认命令的默认输出，打开即见（不再藏二级 Tab）；② 无粗左竖条、无大 Alert 块、动作按钮保持语义图标；③ 无装饰性空转动画、`prefers-reduced-motion` 可退化、遵守 WebUI 100ms 交互预算；④ 构建全在 Linux 22008 / Windows 22009，不在本机 Mac 构建，禁用 AWS。

## 当前吸收度结论（诚实口径）

按「我们默认界面里肉眼可见的对方设计语言与交互覆盖度」粗估，目前吸收约 **五成多（~55%）**（P1 批次 6 项 + P2 批次 9 项已全部完成并上线）：
- 已经拿到的主要是**底层动效原语**（液态滑块、模糊形态过渡、弹簧回弹、三色主题波纹）和**第 4 轮补上的两处默认首屏**（`aih ss` HUD 面板、`/projects/windows` 会话窗口卡片化）。
- 还没拿到的是对方最有辨识度的**信息组织与交互结构**：OpenBot 的对话内选项问答/轨迹摘要胶囊/顶栏层次，OpenFactory 的 fieldset 注意力分区框/键帽动作列/停滞分层/键位速查。这些已全部拆成下面可勾选的待办。

## 怎么在 AIH 自己的「Markdown → 待办」里看到

本文件可直接被 AIH 的 Markdown 待办解析器 `parseTaskChecklist` 识别（只抓 `- [ ]` / `- [x]` 行，下方缩进说明和标题不会变成任务）：
1. 打开 WebUI 的 **Markdown 工作室**：`http://127.0.0.1:9527/ui/studio/markdown-editor`（或终端 `aih md` 打开 Markdown 桌面端，界面相同）。
2. 点顶部 **「待办」** 切换按钮（这里就是第 2 轮做的 `LiquidSegmented` 液态滑块所在处）。
3. 点待办列表右上角的 **导入图标**（悬停提示「导入 Markdown 清单」），把**本文件全文**粘贴进去 → 对话框会显示「将导入 32 项，含 29 项已完成」→ 点 **「导入任务」**。
4. 导入后即可在「待办清单」里勾选完成、按「全部 / 待处理 / 已完成」过滤；搜索框输入 `P1`、`OpenBot`、`OpenFactory`、`终端` 可快速过滤某一组。点击任意条目还能在详情里关联/创建到「需求管理」看板。
5. 注意：待办数据保存在**各自浏览器本地 IndexedDB**，所以导入一次后就在你当前浏览器生效；以后每完成一项，我们会同步更新本文件状态并在这里汇报。

---

## 一、已完成并上线（14 项）

- [x] [P0·终端] 流式按键解码、ESC/UTF-8 消歧与括号粘贴隔离（c192d02ce）
  - 落点：`cmd/aih/picker_input.go`；真机 PTY 验证（含中文 120ms 字节间隔不碎字、粘贴内容不触发快捷键）。
- [x] [P0·终端] x/X 关闭会话 TTL 二次确认防误触（c192d02ce）
  - 落点：`cmd/aih/session_picker.go`；未二次确认不杀会话，超时自动撤销。
- [x] [R2·Markdown] 文档/待办与编辑模式切换液态滑块（ccd52bfad）
  - 落点：`MarkdownSurfaceSwitch.tsx`、`MarkdownWorkbenchControls.tsx`（`ModeSwitch`），共用 `useLiquidThumb`。
- [x] [R2·终端] aih ss 按 / 进入过滤模式（268487e50）
- [x] [R3·终端] aih ss 模糊多词过滤、命中高亮、Tab 补全与中文输入修复（f4eb48759）
  - 落点：`picker_input.go`（UTF-8 独立 500ms 超时）、`session_picker.go`（模糊子序列 + ghost + Tab 循环补全）。
- [x] [R3·聊天] HTML/SVG/Mermaid 预览代码液态切换与内容形态过渡（b2becfe6e）
  - 落点：`HtmlCodeBlock.tsx`、`SvgCodeBlock.tsx`、`MermaidBlock.tsx` + `use-content-morph.ts`。
- [x] [R3·聊天] 代码块复制按钮弹簧回弹反馈（b2becfe6e）
  - 落点：`use-spring-pop.ts` + `buildSpringPopFrames`（阻尼正弦过冲，`fill:none`）。
- [x] [R3·主题] 主题切换三色波纹与旧帧色散过渡（d71683b2a）
  - 落点：`theme-transition.ts`、`motion.css`（`--motion-theme-sweep` 令牌，reduced-motion 归零）。
- [x] [R4·终端] aih ss 首屏圆角 HUD 面板、注意力胶囊与键帽栏（209841c0c）
  - 落点：新增 `cmd/aih/picker_frame.go`，`session_picker.go` 抽离渲染。
- [x] [R4·终端] 仅运行中转 Braille、256 灰阶背景、行级 diff 与 DEC 2026 零闪屏（209841c0c）
  - 证据：真实 PTY 6/6 通过，全空闲跨 2.6s 后台同步 0 字节输出，右边界对齐。
- [x] [R4·Web] 会话窗口注意力胶囊坞与带计数 LiquidSegmented 筛选联动（3d4bb8b85）
  - 落点：`SessionWindows.tsx`、`SessionWindows.css`；真页实测滑块偏差 0px，点击胶囊与分段双向同步。
- [x] [R4·Web] 会话卡片徽章 LED、状态胶囊、spotlight 高光与迷你终端光标（3d4bb8b85）
  - 落点：`SessionWindowCard.tsx`；spotlight 用 rAF 直写 CSS 变量零 React 重渲染。
- [x] [R4·全局] Tooltip/Popover/Dropdown 浮层弹簧曲线与 '/' 快捷搜索（3d4bb8b85）
  - 落点：`motion.css`（内层浮层复用 `--ease-spring-soft`，时长不变不破坏 rc-trigger 对齐）、`design-tokens.css`。
- [x] [修补与部署] 卡片去左角亮条改圆角全边框、移动端五段适配并三端上线（45171b0c5）
  - 证据：本机 + 22008 + 22009 零重启同步 `umi.0a96d6d4.js`；真页 9/9 复测通过，390px 移动端无裁切无横溢。

## 二、下一批优先做：P1（落在默认首屏或主聊天区，6 项）

- [x] [P1·OpenFactory·终端] aih ss 主列表改为注意力分区的标题内嵌 fieldset 圆角框（54037a3de）
  - 参考：OpenFactory `╭─ Needs you, N ─╮` / `At work` 的标题嵌在上边框的分区框（截图 `screen-who.png`）。
  - 落点：`cmd/aih/picker_frame.go`（在现有单外框内，默认分组改为「待你处理 / 运行中 / 空闲 / 已结束」带计数标题分隔带或子框，保留项目名与 `TestRenderPicker` 契约）。
  - 验收：默认 `aih ss` 不按键即可看到分组标题框与胶囊数；无左竖条；行级 diff 与窄屏对齐不回退。
- [x] [P1·OpenFactory·终端] aih ss 底栏升级为键帽动作列并新增 ? 快捷键速查面板（5803ff37d / b9707756f）
  - 参考：OpenFactory 底部 `Enter / g / b / t / d` 每行「高亮键帽 + 对齐说明」及 `? keys`（截图 `screen-task.png`）。
  - 落点：`cmd/aih/picker_frame.go` 键帽渲染扩展、`session_picker.go` 增加 `?` 切换速查态（Esc/? 关闭，纯内存状态）。
  - 验收：按 `?` 弹出圆角速查框，`q`/`Esc` 行为不冲突；窄屏自动收窄说明文字。
- [x] [P1·OpenBot·聊天] 交互选项键帽化、弹簧按压反馈与收拢/卡片动效（b97d56238 / 62fd14cb5）
  - 参考：OpenBot 问答选项卡（标题+副标题、选项说明、答后收拢），落在我们现有 `PlanChoiceDock`（已有选项与 160ms 淡出，缺弹簧手感与收拢感）。
  - 落点：`web/src/components/chat/PlanChoiceDock.tsx`、`composer.module.css`（`planChoiceDockClosing` 改高度+透明度收拢，`planChoiceDockOption` 加 `:active` 弹簧 scale 与序号键帽选中高亮）。
  - 验收：聊天触发选项卡即可看到；只改视觉/动画，不改 `onSelect` 提交业务逻辑。
  - 实施补充：排查发现 `PlanChoiceDock` 当前未被页面挂载，已同步升级它，并将相同键帽/弹簧手感落到真实在线挂载的 `QuestionFields`（单/多选）与 `ApprovalInteractionCard`（`62fd14cb5`）。
- [x] [P1·OpenBot·聊天] 工具/步骤折叠块升级胶囊式进度与耗时摘要外观（ba706f575）
  - 参考：OpenBot 消息流里的 `Ran 2 subagents · 2 done · 2s >`、spinner 进度胶囊 `3/5`（在现有 `EventBlock` 折叠能力之上换外观，不重造折叠逻辑）。
  - 落点：`web/src/components/chat/EventBlock.tsx`、`EventBlock.module.css`（头部胶囊圆角、状态徽章与 meta 右对齐排布、`useContentMorph` 轻量展开过渡）。
  - 验收：对话流里工具块默认折叠态即呈现新胶囊外观；展开收起动画无 transform 残留。
- [x] [P1·OpenBot·代码卡] HTML 卡右侧动作统一为语义图标与内嵌放大，对齐液态卡头秩序（ae2c3e5bf）
  - 参考：OpenBot 产物卡右上 `Preview | Code | Copy | Expand` 紧凑图标化工具栏。现状：`Mermaid`/`SVG` 已是图标按钮且有放大，HTML 右侧仍是「PC 弹窗/手机弹窗/复制代码」纯文字按钮。
  - 落点：`web/src/components/chat/HtmlCodeBlock.tsx`（保留 PC/手机预览能力但收敛为带 tooltip 的 `DesktopOutlined`/`MobileOutlined` 语义图标按钮 + 复制 `CopyOutlined` 图标 + 弹簧反馈，严格遵守「动作按钮不用厂商 Logo」规则）。
  - 验收：三类产物卡头部按钮视觉密度一致，无大块文字按钮挤压液态开关。
- [x] [P1·OpenBot·会话] 会话窗口「待你处理」卡片强化数字角标与视觉层次（2f0cb68bf）
  - 参考：OpenBot 左侧列表顶部 `Needs you` 分组与徽章数字块（截图 `20-scene-4s.png`）。现状：`SESSION_STATE_RANK` 里 `waiting` 排在 `working` 之后且角标不突出。
  - 落点：`session-window.ts`（`waiting` 排序权重调整评估）与 `SessionWindowCard.tsx` / `SessionWindows.css`（`waiting` 卡片右上角状态胶囊内加粗计数感、卡片整体暖色柔光描边而非左竖条）。
  - 验收：打开 `/ui/projects/windows` 默认态一眼能找到需要你处理的会话；不改变会话数据。

## 三、第二批增强：P2（质感与信息层级，9 项）

- [x] [P2·OpenFactory·终端] aih ss 长时间无输出会话的「安静」视觉弱化层（473977d0e）
  - 参考：OpenFactory `Gone quiet, N` 分组与 `No activity for X min` 副文案（截图 `screen-who.png`）。只用现有 `LastActiveAt` 做展示，不改会话业务状态。
  - 落点：`picker_frame.go`（如空闲超过阈值用暗灰字阶与 `○` 弱化标题亮度）。
- [x] [P2·OpenFactory·终端] aih ss 数字 1-9 快速跳转项目分组（4244e2f1c）
  - 参考：OpenFactory 左栏 `c/f/a/s` 单字母直达手感的纯导航版。
  - 落点：`session_picker.go` 非过滤态按 `1-9` 移动选中到第 N 个可见项目首行，顶部组名旁显示小键帽序号。
- [x] [P2·OpenFactory·终端] aih ss 详情区引入「状态图标 + 动作标签 + 摘要 + 右对齐相对时间」行（41e58032d）
  - 参考：OpenFactory `What happened` 列表行（截图 `screen-task.png`），用于 `d` 展开详情里的最近动态/预览行排版。
  - 落点：`picker_frame.go` 详情渲染函数（仅排版现有 `Preview`/`LastMessage` 数据）。
- [x] [P2·OpenFactory·终端] 紧凑用量细横条视觉原语（仅有现成额度数据时启用）（28b7c1868）
  - 参考：OpenFactory `ACCOUNTS` 栏彩色细横条百分比。无现成数据时不占位、不造伪数据。
- [x] [P2·OpenBot·Web] 会话卡片头部模型/运行时胶囊药丸圆角与字重层级统一（906445039）
  - 参考：OpenBot 顶栏 `Agent 名 + 角色标签 + 模型选择胶囊` 的三段层次（截图 `20-scene-4s.png`），用于 `SessionWindowCard.tsx` 协议标签与运行时标签的胶囊化。
- [x] [P2·OpenBot·Web] 低饱和环境光（aurora）渐变背景原语接入主题令牌（2a2943622）
  - 参考：OpenBot 卡片周围的柔和紫/暖色环境光晕（只取配色光感，静态 CSS 多层 radial-gradient，无循环动画，reduced-motion 不变）。
  - 落点：`SessionWindows.css` 或 `design-tokens.css`（限定在会话窗口页面试点）。
- [x] [P2·OpenBot·聊天] 新消息气泡与反馈徽章一次性弹簧入场动画（5b3d89045）
  - 落点：`MessageBubble.tsx` / `MessageIconActions.tsx`；WAAPI `fill:'none'`，仅新增节点播一次，长列表滚动不重播，遵守 100ms 预算。
- [x] [P2·OpenBot·Web] GlobalCommandPalette 命令面板弹簧开合与列表项液态高亮跟随（374f181c7）
  - 落点：`web/src/components/chat/GlobalCommandPalette.tsx` 及其 CSS（复用 `spring-motion.ts` 曲线与 `useLiquidThumb` 思路）。
- [x] [P2·WebUI·看板] 需求看板/列表卡片状态变更的 FLIP 位移与弹簧曲线统一（fb64913cb）
  - 落点：复用现有 `use-flip-reorder.ts` 与 `--ease-spring-soft`，先核对 `RequirementsBoard` 是否已有位移过渡再补齐。

## 四、可选与回归保障：P3（3 项）

- [ ] [P3·视觉组件] 横向步骤节点条原语（连线 + 状态节点，仅展示已有步骤/需求数据）
  - 参考：OpenFactory 横向步骤连接线视觉（截图 `screen-task.png`），但**严禁引入 Build/Try/Review/Merge 工厂流水线业务**。
- [ ] [P3·OpenBot·Web] MemoryCitationBlock 记忆胶囊与多来源徽章视觉精修
  - 落点：`web/src/components/chat/MemoryCitationBlock.tsx`（参考 OpenBot `Memory: 1 saved` 轻量内联标签质感）。
- [ ] [P3·回归保障] 全部吸收项的 reduced-motion、键盘可达、深浅对比度与性能回归总验收
  - 验收：本机 + 22008 + 22009 三端真机复测，默认首屏截图存档，确认无大 Alert、无左竖条、无语义外 Logo 动作图标。

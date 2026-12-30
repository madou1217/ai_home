# OpenBot / OpenFactory UI·交互·动画·终端效果 吸收 TodoList

> 更新：2026-12-29 ｜ 范围铁律：只吸收 **UI 设计、交互手感与动画表现**，不搬 handoff / factory 流水线 / 审批业务模型。
> 验收铁律：① 落在默认首屏或默认命令的默认输出，打开即见（不再藏二级 Tab）；② 无粗左竖条、无大 Alert 块、动作按钮保持语义图标；③ 无装饰性空转动画、`prefers-reduced-motion` 可退化、遵守 WebUI 100ms 交互预算；④ 构建全在 Linux 22008 / Windows 22009，不在本机 Mac 构建，禁用 AWS。

## 当前吸收度结论（诚实口径）

下方 **32 项规划清单已 32/32（100%）全部完成并上线**（P0 / 第 2–4 轮 + P1 六项 + P2 九项 + P3 三项全部闭环）：
- 已落地的吸收面覆盖**两处默认首屏**（`aih ss` HUD 雷达、`/projects/windows` 会话窗口）、**会话交互与聊天事件流**（问答/审批序号键帽、EventBlock 胶囊、HTML 图标卡、横向步骤节点条、记忆胶囊、新消息弹簧入场、命令面板液态滑块、看板弹簧 FLIP）以及**底层动效与色彩原语**（液态滑块、模糊形态过渡、弹簧曲线、三色主题波纹、低饱和极光环境光、用量细横条）。
- 这里的 100% 指「本清单规划的 UI/交互/动画吸收项闭环率」，**不是**把对方产品原样照搬。按既定边界，handoff 交接事务、Build/Try/Review/Merge 工厂流水线、审批流转与灵动岛业务状态机等产品机制**刻意不引入**。

## 怎么在 AIH 自己的「Markdown → 待办」里看到

本文件可直接被 AIH 的 Markdown 待办解析器 `parseTaskChecklist` 识别（只抓 `- [ ]` / `- [x]` 行，下方缩进说明和标题不会变成任务）：
1. 打开 WebUI 的 **Markdown 工作室**：`http://127.0.0.1:9527/ui/studio/markdown-editor`（或终端 `aih md` 打开 Markdown 桌面端，界面相同）。
2. 点顶部 **「待办」** 切换按钮（这里就是第 2 轮做的 `LiquidSegmented` 液态滑块所在处）。
3. 点待办列表右上角的 **导入图标**（悬停提示「导入 Markdown 清单」），把**本文件全文**粘贴进去 → 对话框会显示「将导入 32 项，含 32 项已完成」→ 点 **「导入任务」**。
4. 导入后即可在「待办清单」里勾选完成、按「全部 / 待处理 / 已完成」过滤；搜索框输入 `P1`、`OpenBot`、`OpenFactory`、`终端` 可快速过滤某一组。点击任意条目还能在详情里关联/创建到「需求管理」看板。
5. 注意：待办数据保存在**各自浏览器本地 IndexedDB**，所以导入一次后就在你当前浏览器生效。
   - **从未导入过**：按上面第 3 步全文导入一次即得 32/32（32 项已完成）。
   - **之前已导入过旧版**：请不要再次全文导入（会生成重复条目）；直接在待办面板搜索 `P1`、`P2`、`P3` 把对应条目手动勾选完成，即可与 32/32 对齐。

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

- [x] [P3·视觉组件] 横向步骤节点条原语（连线 + 状态节点，仅展示已有步骤/需求数据）（377fb0f3c；对比度加固 f64a15441 / 98ef11b69）
  - 落点：新增 `web/src/components/chat/StepNodeStrip.tsx` + `StepNodeStrip.module.css`，直接复用现有 `StructuredTaskItem[]`（纯展示，零业务状态变更）；挂到默认钉在输入框上方的 `TaskDock` 摘要行下方（**未展开也默认可见**）、时间线 `PlanBlock` 与 canonical `TimelineItemView` 计划块内。
  - 视觉：`✓ / ◐ / ! / 序号` 圆点节点 + 已完成节点后连接线点亮 + 步骤摘要与状态字；列宽自适应均分、窄屏横向滑动不挤压；`TaskDock` 顺手去掉切角与左上角色标，改 12px 圆角与胶囊徽章，补齐 `:focus-visible` 焦点环。
- [x] [P3·OpenBot·Web] MemoryCitationBlock 记忆胶囊与多来源徽章视觉精修（0c215ec5e）
  - 落点：`web/src/components/chat/MemoryCitationBlock.tsx` + `MemoryCitationBlock.module.css`。
  - 效果：默认折叠态是 `999px` 圆角轻量内联胶囊（标题 + 前 2 个来源文件胶囊 + `+N` + `N 条引用 · M 个来源` meta 胶囊）；展开态为 12px 圆角卡与 4 组来源卡（文件图标圆标 + 文件名按钮 + 来源目录徽章 + `L行号` 胶囊 + 注释），带错峰弹簧入场（播完无 transform 残留）与键盘 Tab/Enter 支持。
- [x] [P3·回归保障] 全部吸收项的 reduced-motion、键盘可达、深浅对比度与性能回归总验收（结果见下；对比度修复 f64a15441 / 98ef11b69 / 4e69d7973）
  - 构建与部署：Linux 22008 隔离目录构建（提交 `4e69d7973`），Mac 本机 + Linux 22008 + Windows 22009 静态 `web/dist` **零重启**同步生效（远端服务 PID 未变、三端 `/readyz` 均为 200，线上资源 `umi.15e4718b.js` + `umi.6cccbba7.css`）。
  - 终端 `aih ss` 三端真机 PTY（**3/3 端 × 11/11 检查通过**）：默认圆角外框与左右边框精确对齐（col 117）、注意力胶囊行、底部键帽栏、`?` 速查面板（含 `1-9`）与 Esc 返回、`/` 过滤输入与 Esc 恢复、`1` 跳项目、`d` 详情开合、`q` 退出码 0；全程只读按键，未触碰 `x`/`X`/Enter。
  - WebUI 三端真浏览器矩阵（**34/34 通过**：Mac 12/12、Linux 22008 11/11、Windows 22009 11/11；浏览器经本地隧道直连各端 9527 真实前端资源）：
    - **默认首屏可见**：未点击展开前 `TaskDock` 步骤节点条（4 节点、状态序列与点亮连线正确、同行对齐）、折叠记忆胶囊与内联来源徽章全部立即可见；会话页卡片 12px 圆角无切角、待处理序号角标 `1/2`、极光背景层、键帽与语义图标齐全。
    - **reduced-motion A/B 对照**：开启 reduce 后新挂载的全新气泡入场动画为 **0** 次、进行中节点呼吸动画 `animation-name: none`、记忆卡无入场动画且功能正常展开；恢复正常模式后另一条全新气泡恰好播放 **1** 次 `fill: 'none'` 弹簧入场且结束后 `transform: none`。
    - **键盘可达**：Tab 键可达且 `:focus-visible` 焦点环可见；`Enter` 展开/收起 TaskDock 与记忆胶囊、`Space` 本地勾选问题项（零非 GET 请求）、会话页 `/` 聚焦搜索框、`Ctrl+K` 命令面板液态高亮跟随与 `Esc` 关闭。
    - **深浅对比度（WCAG AA）**：会话页元素最低对比度浅色 **4.82** / 暗色 **10.93**；聊天 P3 文本最低浅色 **5.54** / 暗色 **6.65**（回归中发现并修复了 `--color-faint` 状态字、`--color-accent` 进行中步骤与激活分段/计数文字、工作/待处理注意力胶囊文字共 4 处浅色对比度不足 4.5 的真实缺陷后复测全过）。
    - **性能**：关键点击到下一帧绘制耗时实测 **15–47ms**（均 < 100ms 预算），改动组件源码无 `setInterval` 轮询，弹簧动画播完后无 transform 残留；`/v0/webui/global-sessions` 冷首次读偏高（约 0.5–4.8s）为既有服务端首扫，非本轮引入。
    - **视觉约束与 P1/P2 回归**：无大 Alert、无左竖条、动作按钮全语义图标；问答/审批序号键帽、EventBlock 999px↔12px 胶囊切换、HTML 卡 26px 图标按钮与放大 Modal、需求看板 FLIP 220ms 弹簧曲线全部复测通过，未捕获未处理的页面 JS 异常。
  - 截图与数据证据存档（`.test-artifacts/p3-absorb/`）：`p3-windows-default-{mac,linux22008,win22009}-{dark,light}.png`（默认未交互会话首屏深浅双色）、`p3-chat-default-dark-*.png`（默认聊天含底部节点条）、`p3-framed-memory-collapsed-dark.png` / `p3-framed-memory-expanded-dark.png`（记忆胶囊特写，取景时临时隐藏上方高交互停靠卡）、`p3-comp-taskdock-dark/light.png`（节点条双色特写）、`mac_default.png` / `mac_help.png` 等终端渲染图，以及 `p3-term-results.json`、`p3-web-{tag}-final.json`。

## 五、Phase 2 全栈精修清单（2026-12-30）

- [x] [P2R·终端] `aih usage` 升级为 OpenFactory 风格自适应 HUD（`cmd/aih/usage_hud.go`、`cmd/aih/usage.go`、`internal/runtime/managementops/usage_read_service.go`）
  - 新增 `PreparedUsage.Dashboard` 读编排；TTY 下渲染圆角线框面板、KPI 胶囊坞、Token 组成堆叠条、多行日趋势堆叠柱状图（`█` 新输入/输出、`▒` 缓存）及 Top 模型比例条（`━`/`─`），覆盖 `stats`/`models`/`sessions`/`session-detail`；非 TTY / `NO_COLOR` / `--json` 输出保持兼容。
- [x] [P2R·UI] 全局提升 Aurora 环境光令牌并扩展 `LiquidSegmented`（`md` / `sm` / `xs`）
  - `--aurora-cool-alpha` / `--aurora-warm-alpha` / `--aurora-violet-alpha` 升入 `design-tokens.css` 深浅主题，新增 `.hud-aurora-surface`（`hud.css`），接入 `SessionWindows.css`、`PageScaffold.css`、`ChatEmptyState.tsx`。
  - `LiquidSegmented` 新增对齐全站 `32px / 10px / 13px` 几何的 `md` 档，并升级 `Accounts`、`ModelUsage`、`AppManagerPanel`、`RequirementsBoard`、`FilePreviewPane` 五处分段控件。
- [x] [P2R·聊天与动效] 精修 `ContextMeter`、`ComposerModelMenu` 与 `FilePreviewPane`
  - `ContextMeter` 升级真实消息角色分段占比条 + 90% 高水位刻线 + 分项图例 + 平滑 SVG 圆环 + `useSpringPop` 反馈（无伪造数据）。
  - `ComposerModelMenu` 增加 `ArrowUp`/`ArrowDown`/`Enter`/`Escape` 键盘导航、圆点单选指示与紧凑横向 `LiquidSegmented`（`xs`）推理强度条。
  - `FilePreviewPane` 接入 `LiquidSegmented`（`xs`）、`useContentMorph` 预览↔源码过渡与 `useSpringPop` 复制按钮反馈。
- [x] [P2R·规范] 同步 `web/DESIGN.md`：更新为现行圆角分层玻璃 HUD 规范，补齐全局 Aurora、`LiquidSegmented`、对话精修组件及 `aih ss`/`aih ls`/`aih usage` 自适应终端 HUD 文档。

## 六、Phase 3 灵魂特效与报错一体化精修（2026-12-30）

- [x] [P3R·误差融合] 重设计全局 `InlineNote` 与 Lumen 剪贴板同步异常交互（`InlineNote.tsx`、`InlineNote.css`、`ClipboardWorkspace.tsx`、`clipboard.module.css`）
  - 消除浅色刺眼粉底报错框与重复按钮：`InlineNote` 改抬升玻璃底 + 1px 顶部语义微光 + 圆形语义徽章 + 可选 `detail` Popover；Lumen 采用单按钮原地变身（`立即同步`→`重试同步`）与同高 `.syncStatusPill`（原始错误码 `clipboard_sync_failed` 收纳进「诊断」Popover，支持一键复制诊断）。
- [x] [P3R·光学灵魂] 引入棱镜光束、光标跟踪光纤边缘环与空态魔方光学光晕（`design-tokens.css`、`hud.css`、`PageScaffold.css`、`message-area.module.css`）
  - 全局新增 `--prism-*` 令牌；`[data-hud-spot='on']::after` 利用 `mask-composite: exclude` 呈现光标跟踪 1.5px 棱镜光纤边缘环；`PageScaffold` 横幅右上与 `ChatEmptyState` 魔方后方新增静态棱镜色散光晕。
- [x] [P3R·活体外壳] 顶栏轨道遥测环与流动圆锥棱镜边框光束（`HudHeader.tsx`、`hud-header.module.css`、`motion.css`、`composer.module.css`、`EventBlock.module.css`）
  - `HudHeader` 的 `ACCOUNTS` 与 `SUCCESS` 接入真实 SVG 轨道进度环；基于 `@property --aih-beam-angle` 实现聚焦输入框与运行中 `EventBlock` 胶囊的流动圆锥棱镜光束，以及运行态金属扫光标题/预览文字；`prefers-reduced-motion` 下全部归零。
- [x] [P3R·终端艺术] `aih usage` 升级 Truecolor Braille 点阵波形（`⣿`）与多段 RGB 渐变比例条（`cmd/aih/usage_hud.go`）
  - 真实 `Trend.Points` 线性采样至 2×4 子像素 Braille 网格并施以垂直电青→紫罗兰→靛蓝渐变；模型/会话/明细条采用起色→主色→亮白高光尖端 RGB 渐变；110/76 列零溢出、非 TTY/`NO_COLOR` 零 ANSI。
- [x] [P3R·全命令终端HUD] 抽离共享 CLI HUD 套件并统一覆盖 14 组高频命令（`cmd/aih/cli_hud.go`、`cli_hud_views.go`、`cli_hud_views_ops.go`、`picker_quota_bar.go`）
  - 覆盖：`aih --help`、`doctor`、`server status/ls`、`models`、`account show/usage`、`clip status/ls`、`limits show`、`client-keys list`、`plugin list/doctor`、`proxy pool/regions`、`usage`，以及 `picker_quota_bar.go` 热力 RGB 渐变条升级；全部保留非 TTY 纯文本、`NO_COLOR` 与 `--json` 兼容。

# 给 AI 发图片：从复制到发送

**截图不用保存、不用手动上传。复制图片，在 AI 输入框粘贴即可。** 本指南适用于已包含本功能的 AIH 版本；源码已合入 main，不代表你已安装该版本。

![三步操作流程：复制图片、打开 AI、粘贴后确认附件](../assets/attachment-use-flow.svg)

## 1. 选一种使用方式

| 你在哪里使用 | 怎么做 |
| --- | --- |
| 本机 AGY | 终端运行 `aih agy`，复制图片后按 Ctrl+V |
| 网页聊天 | 打开聊天输入框，直接粘贴图片 |
| macOS 原生快捷聊天 | 在输入框按 ⌘V |
| SSH 远程，不保留会话 | `aih ssh --clip-frames user@host -- aih agy` |
| SSH 远程，断线后继续 | `aih ssh --clip-tmux user@host -- aih agy` |

远程支持 AGY、Codex、Claude Code、Gemini、OpenCode。把命令末尾的 `agy` 换成 `codex`、`claude`、`gemini` 或 `opencode` 即可；也可以继续附加账号编号和模型参数。本机 Codex、Claude Code、Gemini、OpenCode 保留原生粘贴。

远程命令在**你面前的电脑**上执行。把 `user@host` 换成平时 SSH 登录的用户名和地址。两端都需要包含此功能的 AIH；持久会话还需要远端能执行 `tmux`。

Gemini 直接运行 `aih gemini`，默认使用 AIH Server，无需单独添加 Google 账号。先确保 AIH Server 已启动；已有账号直连仍可使用显式编号。

## 2. 确认图片已经加进去

远程模式先等终端显示 `remote attachment transport ready`，并确认 AI 已进入可输入状态（Codex 显示 Ready；OpenCode 可正常输入），再按 Ctrl+V（也支持 Alt+V）。看到附件标识才按 Enter 发送。

![真机终端输出节选：AGY 显示 2 media attached](../assets/attachment-agy-verified.svg)

![真机终端输出节选：Codex 显示 Image #1 和 Image #2](../assets/attachment-codex-verified.svg)

![真机终端输出节选：OpenCode 显示 Image 1 和 Image 2](../assets/attachment-opencode-verified.svg)

![真机终端输出节选：Claude Code 显示两张图片](../assets/attachment-claude-verified.svg)

![真机终端输出节选：Gemini 显示两张图片](../assets/attachment-gemini-verified.svg)

*真实 AGY 1.5.23、Codex 0.173.0、Claude Code 2.1.335、Gemini 0.71.1、OpenCode 2.4.4 终端文字节选，已去除账号及路径；非原始桌面截图。*

## 3. 断线后怎么继续？

使用 `--clip-tmux` 时，断开 SSH 不会结束 AI 会话。重新连接：

```bash
aih ssh --clip-tmux user@host -- aih ss --all
```

选择原来的 AI 会话，或者在命令末尾加会话名直接进入。等就绪提示再粘贴。切换到其他分屏或进入 tmux 复制模式（copy-mode）时，图片不会注入 AI。退出复制模式并切回原分屏后再粘贴。

## 4. 删除聊天会不会丢失其他会话的图片？

![共享附件保留，最后一个会话删除后才清理](../assets/attachment-cleanup-flow.svg)

共享附件保留到最后一个引用它的聊天被删除。确认已无引用、无上传预约且完全为空的受管批次目录也会清理。清理失败会在服务启动后自动重试；发现文件被替换或归属不明确时保留，不会按文件年龄删除聊天历史。

## 5. 上传过程中断怎么办？

![上传先登记，成功后保留；中断后安全回收](../assets/attachment-upload-flow.svg)

上传失败可重新粘贴或选择文件。AIH 会清理已确认失败的上传；异常退出的受管批次在 24 小时后由服务尝试回收，仍在上传或归属不明的文件不会被删。已经上传成功的附件不受影响。

## 6. 怎样检查附件占用和异常？

![附件健康检查的四类存储状态](../assets/attachment-inspection.svg)

打开 **设置 → 基础设置 → 附件存储**，点击「检查附件」。查看占用、待回收任务和异常原因；点击「查看清单」可查看历史孤立文件候选。切换 Server 后重新检查。

![桌面端真实浏览器验收](../assets/attachment-storage-desktop.png)

[移动端验收截图](../assets/attachment-storage-mobile.png)（独立测试数据，非生产统计）。

[完整 WebUI 设置页验收截图](../assets/attachment-storage-full-settings.png)（实际 Server 上传两个附件后的统计，独立测试数据）。

只读检查，不提供删除按钮；候选不等于可删除文件。结果不完整时会明确提醒。管理接口：`GET /v1/management/webui/chat/sessions/storage/attachments`。

## 7. 发行包与安装

macOS ARM64 的 `1.0.17-rc.1` 附件功能候选包已通过单文件版和便携版的安装验收。请使用与当前服务版本匹配的发行包；升级前结束活跃任务，并通过产品安装器保留数据。此候选包尚未发布为正式版本，也未覆盖现有服务。

## 8. 怎样确认模型真正看到了图片？

![实际视觉验收使用的四色测试图](../assets/attachment-vision-fixture.png)

AIH Server 的 `gemini-2.5-flash` 已实际识别出橙、蓝、红、黄，顺序完全正确。能添加附件不代表每个模型都支持视觉；请选择支持图片输入的模型。五个 CLI 的粘贴能力已验收；Gemini 原生 CLI 的非交互式图片推理也已通过，其他 CLI 的实际推理仍需分别验证。

![Gemini CLI 实际识别的四色测试图](../assets/attachment-gemini-vision-fixture.png)

Gemini CLI 通过 AIH Server 实际返回黄、绿、橙、红，顺序完全正确。非交互式验证使用 `aih gemini --model gemini-2.5-flash --output-format json --prompt "@图片.png 请按顺序识别颜色"`；这不代表交互式粘贴发送已完成实际推理验收。

Codex 44 已使用 `gpt-6.1-terra`、`max` 完成真实文本及图片推理。以下随机四色图通过原生 `--image` 参数发送，模型准确返回黄、蓝、橙、绿；原生会话记录确认包含一个图片输入。

![Codex 44 实际视觉验收图片](../assets/attachment-codex44-vision.png)

```bash
aih codex 44 --model gpt-6.1-terra -c 'model_reasoning_effort="max"' --image ./image.png '按从左到右的顺序识别颜色'
```

以上是原生直连视觉验收；SSH/tmux 粘贴能力与网关用量归因另有验收记录。

## 9. 为什么图片任务会消耗很多 Token？

![Gemini CLI 多轮上下文开销](../assets/attachment-context-cost.svg)

一次 CLI 调用不等于一次模型请求。实际四色图测试产生 12 条同模型用量记录，累计 113,134 Token；本地协议诊断也证实，`@file` 可经文件读取工具再次发送上下文。简单识图优先使用支持视觉的模型直接请求；需要编程、读文件和工具协作时再使用完整 CLI。不要按图片大小估算整个 Agent 的成本。

## 10. 如何查询一次 CLI 网关启动的用量？

![Agent Run 用量归因流程](../assets/attachment-agent-run.svg)

新版 Gemini、Codex、Claude 网关启动时会在标准错误输出中显示 `[aih] agent run: ar_…`。复制该 ID，通过管理接口 `GET /v1/management/usage/agent-runs?run_id=ar_…` 查询已入账的模型调用次数、输入输出及缓存 Token。缓存命中率 = 缓存读取 Token ÷ 输入 Token。一次交互式进程可能包含多轮用户任务，当前按进程启动归因，不是按每次按 Enter 归因。CLI 与 Server 均需更新。WebUI 打开「模型用量统计 → Agent Run」，粘贴完整 ID 并点击查询即可；桌面和移动端入口一致。相同 ID 的不同客户端归属分别展示。切换 Server 后重新查询。

目前 Gemini 和 Claude Canonical 路径已通过原生 CLI 联合验收；Codex 44 原生直连文本、图片及 max 推理已通过；Codex HTTP 网关的原生客户端联动仍需单独验收。Codex 原生 Responses HTTP / WebSocket 网关入口已接入归因，WebSocket 本地协议联合验收通过。Claude OAuth Relay（当前没有此类账号）以及各 Provider 原生直连暂不计入网关归因。注意：`aih claude 25`、`aih codex 44` 是指定账号直连，而非 `relay` 网关启动；不能用直连用量推定网关用量。

## 11. 如何查看 Codex / Claude 直连用量？

打开「模型用量 → Agent Run」，切换 Codex 会话或 Claude 会话，输入原生 Session ID（UUID），点击查询。没有记录时，按需使用模型用量页的扫描功能。

![桌面原生会话查询](../assets/attachment-native-session-desktop.png)

[移动端实际界面](../assets/attachment-native-session-mobile.png)

原生会话可能跨多次启动，也可能包含 Gateway 请求的镜像。这里显示已有扫描记录，按模型拆分；没有账号归属时明确显示未归属。不要与 Gateway Run 用量相加。

## 12. 原生启动 ID 与 Session ID 有什么区别？

![原生 Run 与会话关联](../assets/attachment-native-run-binding.svg)

新版指定账号启动 Codex / Claude 时显示 `[aih] native run: ar_…`。复制该 ID，使用管理接口 `GET /v1/management/usage/native-runs?run_id=ar_…` 查询绑定的原生 Session ID；需要更新 CLI、Server 和托管 Hook。没有绑定时表示尚未收到对应 Hook，不表示没有消耗。

恢复同一会话会生成新 Run ID。Codex 查询新增 `codex_turn_observations`，只统计 Hook 明确声明、且原生转写中有匹配 Turn ID 和增量证据的记录。先按需扫描用量，再查询；缺少证据或出现冲突时不计入，不表示零消耗。

- `claimed_turns`：已声明轮次；`observed_turns`：存在可归因观测的轮次。
- `conflicted_turns`：多个 Run 声明同一轮；`ambiguous_turns`：转写来源重复或账号归属冲突。两类均排除。
- `models`：已匹配观测的分模型 Token，不代表完整账单，不与 Gateway Run 直接相加。

打开「模型用量 → Agent Run → Native Run」，输入启动时显示的 Run ID，点击查询。展开关联会话，点击「查看会话」会切换到对应 Codex / Claude 会话并填入 Session ID；再次点击查询可查看整个会话用量。

![Native Run 实际桌面界面](../assets/attachment-native-run-desktop.png)

[移动端实际详情](../assets/attachment-native-run-mobile.png)

Claude 同样支持按 Native Run 查询有证据的结算消息。使用新版 CLI、Server 与托管 Hook 后，Claude Code 2.1.336 的原生提示 ID 可关联到助手消息链。先扫描用量，再查询 Native Run；恢复同一会话时只归入对应启动的消息。

![Claude Native Run 实际桌面界面](../assets/attachment-claude-message-desktop.png)

[移动端实际详情](../assets/attachment-claude-message-mobile.png)

Claude 的接口字段为 `claude_prompt_observations`；其中 `*_turns` 计数表示提示，而不是单条助手消息。一个提示可以产生多条结算消息。缺失消息链、侧链或冲突归属不强行统计。已匹配也不意味着完整用量；不要将 Run、整个 Session 或 Gateway 账本直接相加。

### Codex 有回复，但 Native Run 没有关联？

![Codex Hook 投影和归因流程](../assets/attachment-codex-hook-projection.svg)

1. 更新 AIH CLI、Server，确认 Codex 托管 Hook 已安装且启用。
2. 用相同账号交互启动 Codex（例如 `aih codex 44`），在 Codex 自带的 Hook 信任界面检查命令并确认需要的 Hook。账号已有独立 Hook 配置时以该账号配置为准。
3. 正常提交任务或恢复会话，再按需扫描用量并查询新的 Native Run。

AIH 只补充缺少的 Hook 配置链接，不复制认证配置、不自动授予信任。未信任的 Hook 不会运行；此时没有归因数据不等于没有消耗。不要为统计关闭原生信任检查。

## 13. 忘记 Run ID 怎么办？

打开「模型用量 → Agent Run」，选择 Gateway Run 或 Native Run，点击「查看历史」，找到记录后点击「选择」，再点击「查询」。

![Run 历史实际桌面界面](../assets/attachment-run-history-desktop.png)

[移动端实际界面](../assets/attachment-run-history-mobile.png)

Gateway Run 支持「上一页 / 下一页」，每页 30 条，按首次仍有效的入账顺序倒序排列。已有 Run 追加用量不会跳页；新增 Run 点击刷新，删除用量可能改变分页。

![Gateway Run 历史分页实际界面](../assets/attachment-gateway-history-desktop.png)

[移动端分页](../assets/attachment-gateway-history-mobile.png)

Native Run 也支持每页 30 条，按启动时间倒序排列。首次查看会建立历史索引，后续翻页复用索引。刷新时优先使用新启动凭据的事件提示，校验目录成员与已有凭据文件元数据后，仅解析并写入新增凭据；提示丢失、目录或文件异常时回退到有界完整扫描。索引仍最多覆盖 65536 个目录项，事件队列最多保留 1024 条，每 60 秒后的首次刷新执行完整校验。事件写入失败不会阻止 Codex / Claude 启动；它不是用量归因证据。完整扫描后也只写入新增、变化或失效的索引行；数据未变化时保留分页游标。索引内容或完整性状态发生变化后旧分页失效，按提示重新刷新即可。已确认归属的索引缺少派生表、排序索引或状态损坏时，刷新会从启动凭据重建；无法确认归属或物理损坏的数据库不会自动覆盖，应保留故障文件进行诊断。

![Native Run 历史分页实际界面](../assets/attachment-native-history-desktop.png)

[移动端分页](../assets/attachment-native-history-mobile.png)

索引最多检查 65536 条记录。完整扫描按每批最多 256 条凭据、最多 8 个只读工作线程执行验证，数据库在同一事务内分批写入。遇到超限、无效记录或超时提示，列表不代表完整历史；已知 ID 仍可直接查询。索引不会删除会话或原始用量，历史仅用于发现 ID，不累计 Token 或推断消耗。

开发验收可执行 `AIH_NATIVE_HISTORY_SCALE_TEST=1 go test ./internal/runtime/nativeagentrun -run "^TestHistoryIndexAtScale$" -count=1 -v -timeout=5m`，使用独立临时目录生成 65535 条模拟凭据，验证冷构建、分页、缓存命中、单条增量和 65537 条超限回退；不会读取真实会话或用量数据。

## 14. 如何查看工具调用次数？

更新 AIH CLI、Server，并通过原有 Hook 安装功能更新 Codex / Claude 的托管 Hook；Codex 需要在原生界面确认新增 Hook 的信任。正常执行任务后，打开「模型用量 → Agent Run → Native Run」，查询启动 ID。

![工具调用观测实际桌面界面](../assets/attachment-native-tools-desktop.png)

[移动端实际详情](../assets/attachment-native-tools-mobile.png)

- 观测调用：按原生工具 ID 去重，包含冲突调用。
- 仅调用前：尚未收到返回或失败事件，不代表已经执行。
- 收到返回：收到完成 Hook，不代表业务成功；失败事件：收到明确失败 Hook。
- 冲突调用：身份、任务归属或返回/失败证据冲突，不归入其他三类。

工具事件不依赖 Token 扫描，缺少 Hook 不代表没有调用。不统计历史转写中的推测工具次数；已有 Run 不自动回填。

真实原生 CLI 故障验收（隔离本地模拟上游）：Claude Code 2.1.336 读取不存在的文件时产生明确失败 Hook，计为失败 1；Codex 0.173.0 执行退出码 7 的命令时仍产生 PostToolUse，计为返回 1、明确失败 0。收到返回不等于执行成功，不从工具正文推断失败。后续真实账号验收已确认 Claude 25（deepseek-v4.1-flash-1017）完成一次失败 Read 工具循环并正常回复；注意 prompt 放在 --allowedTools 之前。该次是 NativeDirect，生产 Hook 归因尚未独立核验。Codex 44 的本次真实线上工具循环仍待验收。最新候选 Server 与生产 WebUI 已在隔离环境完成桌面及移动浏览器联合验收。

Gateway Run 另有独立工具观测：Canonical Responses、Chat Completions、Messages 执行路径接受完整模型工具调用事件后记录其身份，随后仅对同 Run、同鉴权客户端、同协议的已知调用匹配客户端返回。相同调用 ID 的重复请求不重复计数；身份或返回状态矛盾则标记冲突。工具名与调用 ID 仅保留摘要，不保存参数、命令或结果正文。每个请求阶段最多接受 256 条独立事件，数据库故障时允许丢失观测，不影响推理成败。工具观测不属于计费账本，不以客户端返回推定真实执行成功；仅 Messages 的结构化错误标志可作为客户端报错证据。Codex 原生 Responses HTTP/WS 已接入同一证据账本，仅观测选定响应路径的完整 function_call/custom_tool_call 和对应结果，不将响应失败推断为工具失败；HTTP SSE 及 JSON、WS 多轮共用身份去重。原生协议预热、未完成工具项及未识别工具类型不计；HTTP 观测在选定响应结束时尽力持久化，提前断开或存储失败可能遗漏。Gemini Canonical 已支持明确工具 ID 与客户端可见函数名匹配：同名不同 ID 分别计数，缺失 ID 的 functionResponse 不使用函数名兜底关联，名称不符计为冲突。仅保留身份摘要，Gemini 返回正文及 error 字段不用于推断失败；同一客户端协议内精确 ID 重复观测去重。旧数据库以新增 gateway_gemini_tool_events 表兼容升级，既有证据不迁移、不清空。其他专用 Relay 暂未覆盖；跨协议或无 Run 归属不做关联。可手工查询仅有工具证据、尚无入账的 Run，历史列表仍只发现已入账 Gateway Run。

## 15. 如何检查历史存储？

打开「模型用量 → Agent Run」，选择 30 / 90 / 180 / 365 天，点击「检查历史存储」。展开「记录数量与归因证据」可查看各类记录的行数。

![历史存储检查实际桌面界面](../assets/attachment-run-storage-desktop.png)

[移动端实际界面](../assets/attachment-run-storage-mobile.png)

共享数据库大小包括其他业务数据及 SQLite 辅助文件；独立 Native 索引可以重建。凭据大小仅统计检查范围内的有效 launch.json 文件，不包含整个会话目录。超过预览期限只表示启动较早，不代表可删除或可释放空间。预览期限不会保存为自动清理设置。

出现不完整或 ≥ 提示时，只显示检查范围内的数据。容量检查最多扫描 4096 个启动目录项，每类数据库记录最多计数 100000 行；这与历史分页索引的 65536 条检查上限不同。达到上限不代表其余数据不存在。当前不执行自动删除，账本及所有归因、冲突证据继续保留。

### Native 历史索引物理损坏恢复

普通查询不会覆盖无法识别的数据库或物理损坏索引。使用新版 AIH CLI 在该 Server 主机本地执行：

```sh
aih usage history-recover --json
```

该命令从原始 launch.json 凭据旁路构建新索引，完成 SQLite quick_check 后切换读写指针。原索引、辅助文件、原始凭据、会话及共享用量数据库不修改、不删除。旧分页游标失效，刷新首屏即可；当前构建仍受 65536 条扫描上限约束，跳过和截断状态在 JSON 报告中明确标识。CLI 总预算 30 秒；并发恢复互斥、失败不发布。仅升级后的 CLI/Server 会读取新指针。恢复目录最多保留 8 个生成目录（包括当前和中断构建）；到达上限或发现未知指针时停止，需人工检查，不自动清理。WebUI 存储检查区分当前与保留旧索引逻辑大小，不视为可释放空间。

### 保留旧索引生命周期

先升级该主机的 Server 和所有使用 Native 索引的 AIH CLI，退出仍在运行的旧版本进程（旧版本不参与共享锁保护）。在本机查看清理预览：

```sh
aih usage history-prune --json
```

预览不会删除索引。仅状态为 eligible 的非活动恢复代可执行清理；active、protected 均不可执行。选择单个恢复代，使用预览提供的精确 generation 和 confirmation：

```sh
aih usage history-prune --apply <generation> --confirm <token> --json
```

确认码绑定当前活动指针及候选文件的完整内容、大小和修改时间，任何变化均需重新预览。每代最多检查 256 MiB，最多 8 个恢复代，CLI 总预算 30 秒。清理与恢复互斥，并与新版查询及启动提示共享锁互斥；繁忙时重试。明确归属的新恢复代（包括损坏代）及具有已知完整 schema、无辅助文件且通过 quick_check 的旧恢复代才可清理。未知文件、符号链接、其他 SQLite application_id、不确定归属和原始索引均保留。只删除已确认的具体文件，不递归删除目录；中断后可能保留部分文件，需重新预览，无法确认归属时人工处理。不会自动清理原始 launch.json、会话、共享数据库及用量证据。报告的 logical_bytes 不是实际可释放磁盘空间。

## 粘贴失败怎么办？

| 现象 | 解决办法 |
| --- | --- |
| 远程没有就绪提示 | 确认两端 AIH 都已更新，使用上面的命令；不要直接用普通 ssh |
| 提示找不到 tmux | 在远端检查 `command -v tmux`；或改用 `--clip-frames` |
| 提示 `attachment_pane_unavailable` | 退出 tmux 复制模式，切回启动 AI 的原分屏；必要时重新连接 |
| Gemini 提示认证配置冲突 | 检查项目或系统 Gemini 认证配置；不要覆盖管理员策略 |
| 图片无法读取 | 确认剪贴板里是图片而不是文件路径或文字；试试 PNG/JPEG |
| 图片太大 | 单张限制 10 MiB、5000 万像素；聊天每次最多 8 个附件 |

同一会话重复粘贴相同图片会复用有效临时文件；如果文件损坏，则重新保存，不影响之前的附件路径。

正常退出会清理临时图片和 Gemini 网关临时配置。macOS/Linux 异常退出后，超过 24 小时且确认已失效的受管临时目录和连接文件会在后续使用时回收。仍在运行的 Gemini 子进程会保留配置；聊天历史不会因此删除。

本机 AGY 已由用户确认可用；AGY、Codex、Claude Code、Gemini、OpenCode 的远程直连与 tmux 已在 Mac 上真实 SSH 回环验收。Windows/Linux/WSL 真机、其他 CLI 的 AIH 附件接管、正式发行版安装及模型视觉推理仍待验收。其他 CLI 原有粘贴方式不受影响。

[技术原理、开发流程与验收记录](../architecture/attachment-runtime.md)

## Codex 44 原生工具与 Hook 验收（2026-12-04）

真实账号 44 使用 Codex CLI 0.173.0、gpt-6.1-terra、max 完成过一次只读 pwd 工具调用与返回；该次诊断明确关闭 Hook，仅证明模型工具循环，不证明 Hook 归因。宿主 ~/.codex/hooks.json 已通过托管安装器补齐 PreToolUse / PostToolUse，并将 Interrupt 超时从 10 秒修正为 Codex 上限 3 秒；7 个托管事件逐项核验均只有一个入口。所有入口均调用本机 aih-server __provider-hook。

Codex 交互界面随后显示 7 个 Hook 的原生信任审查提示，说明受信任 Hook 可在沙箱外运行。未替用户选择“Trust all and continue”，也未使用 Hook trust bypass。请在 Codex 44 的正常交互界面审查并明确批准后，才能验收真实 Hook 投递与 Run 归因。responses_websockets 与 responses_websockets_v2 的本次调用级启用尝试均未得到 HTTP 101 或工具调用证据；WebSocket 验收仍未通过，不能以普通工具调用代替。

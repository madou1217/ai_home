# R07 多 Harness 实机验收矩阵 · 2026-12-07

**R07 部分完成。** Mac 上的 DSH Web 已用真实模型恢复原生会话并完成文件读写。Pi 手动压缩后可在新进程读回摘要。在显式固定账号和 DeepSeek 连续性模式下，Pi 1.4.0 已完成多次自动压缩，原进程和新进程均完成真实工具回合。此前的三个 400 保留在下方基线记录。隔离 AIH Gateway 已在进程被强制停止后恢复一条真实 DeepSeek 工具回合。

第一批本地实测发生在北京时间 00:22–00:55。CLI 基线为 `4be6933ff`，DSH Web 使用该基线加启动修复 `81786cc8e` 的两文件改动。隔离 Gateway 另从 `fe0005d70` 构建。F05 的协作 CLI 使用 `5f19b9d1e` 加 DSH 关闭修复 `08cbf2588`。任务使用独立数据目录、新会话和只含随机色号的文件。原始时间、工具回执、字段名、大小和文件摘要保存在本机 `.test-artifacts/r01-r18-resume-harness/`。下表的 JSON 均在此目录。

## 本轮真实推理与恢复

| 入口、版本与路由 | 操作 | 实际结果 | 证据 |
| --- | --- | --- | --- |
| DSH Web 0.2.1-rc.5，池模型 `deepseek-flash` | 浏览器新会话给出色号，刷新页面，在同一会话要求复述 | 两次原生 `completed`，回复均为 `TEALB0ED64`。会话 `b877937b-9549-4817-98ba-0c6ffffe7c64` | `dsh-web-reload.json`、`dsh-sessions.json` |
| DSH Web，同一池模型 | 新会话读取 `sample-color.txt` 并写入新文件 | 2 次工具调用均返回，源与输出 SHA-256 相同。随后模型请求返回 HTTP 400 `unsupported_parameter`，原生回合终态为 `error`。会话 `bdf02937-f3e8-4d3d-bd99-4c03ce1ef777` | `dsh-isolated-tools.json`、`dsh-sessions.json` |
| DSH Web，显式指定 Claude #25、`deepseek-v4.1-flash`、单会话 `deepseek-unsigned` | 原生读写，重启 DSH 进程，再选原会话执行第二次文件复制 | 两个回合均 `completed`。首轮色号一致，输出 18 字节，少末尾 LF。第二轮明确要求保留 LF，输入、输出均为 19 字节，SHA-256 均为 `433bdd7e4775e4a7a8d3ec2e3c0e7627026a76bb52e595566bd568be5b4a072e`，最终显示正确色号。PID 15159 → 17397，会话 `14fa4b66-caf1-4991-9dcf-2af829d502f0` | `dsh-pin-v2-session.json`、`dsh-pin-resume-tools.json`、`dsh-pin-final.json`、`gateway-wire.jsonl` |
| Pi 1.4.0，池模型 `deepseek-flash` | 原生 `read` 读取文件，再从新 CLI 进程恢复精确会话，关闭工具并要求复述 | 原生文件工具回执成功，两次回复均精确匹配随机标记。会话 `ffa7ffa0-0bb8-4fc1-823d-d92482650279` | `pi-first.json`、`pi-resume.json` |
| Pi，同一会话 | 原生 RPC 手动压缩，再从新 CLI 进程无工具恢复 | 摘要 874 字节，含初始标记。保留的普通消息均未复述该标记。恢复后返回精确标记，退出 0 | `pi-compact.json` |
| Pi 1.4.0，同一池模型、另一新会话 | 原生工具读取 301 行，自动达到阈值，随后重启 CLI 恢复 | 两次 `compaction_start/end` 均为 `reason=threshold`，无中止，第一轮答对。恢复时 HTTP 400 `unsupported_parameter`，刷新后的独立重试也返回 400。会话 `f59b6ece-a8a1-4ed4-bc0d-4b79baad911a` | `pi-auto-compact.json`、`pi-wire-retry.json`、`gateway-wire.jsonl` |
| CodeBuddy 与 CodeBuddy CN 2.189.0，`aih codebuddy relay` / `aih codebuddycn relay`，固定账号路由至 Claude #25 的 `deepseek-v4.1-flash` | 各自用原生 `Read` 读入随机色号，精确 ID 恢复、手动 `/compact`，再从新进程关闭工具并要求复述 | 两个入口分别记录匹配的工具调用 ID 和成功回执、一次 `system/compact_boundary`、压缩前后精确复述、原生 `result/success`。每条会话均有四次实际上游 HTTP 200。国际版 `b98921a1-e994-4ca2-ba92-d2b279c1cdb4`，CN `720bbf38-accd-4f5c-ae8f-decd771c4783` | `codebuddy-pinned-compact.json`、`codebuddy-cn-pinned-compact.json`、`codebuddy-native-receipts.json` |
| AIH Chat Completions，Claude #25、`deepseek-v4.1-flash`、high effort | 已有 Gateway 上原样回传真实 `reasoning_content` 和 `read_palette` 工具结果 | 两次 HTTP 200，首轮有非空推理及工具调用，第二轮 `finish_reason=stop`，答复包含读出的色号。另一次首轮仅有工具调用，单独保留 | `gateway-pinned-reasoning.json`、`gateway-pinned-unsigned.json` |
| 隔离 AIH Gateway `fe0005d70`，同一上游模型与模式 | 首轮后 SIGKILL 隔离进程，以同一端口、数据目录和凭据重启，再提交原回合与真实工具结果 | PID 24532 退出 −9，PID 24624 接续。首轮含 556 字节 `reasoning_content` 和原始工具调用 ID。两次真实上游 `/v1/messages` 均返回 200，第二次含 `thinking`、`tool_use`，最终答复含正确色号。隔离库保有 2 条连续性记录 | `gateway-real-restart-v2.json`、`gateway-restart-durability.json`、`gateway-restart-build.json` |

## 复验条件与失败原因

1. **DSH 启动。** 基线的 `aih toolkit source dsh --json` 能定位官方 npm 包 `@deepseek-ai/dsh/lib/bin.js`。同一环境没有 PATH shim，`aih harness dsh --model deepseek-flash -- --help` 退出 1，提示 `dsh_entry_not_found`。修复让 Web 和 TUI 共用 Toolkit 的路径解析，Web 入口随后完成上表真实模型回合。[启动实现](../../internal/runtime/harnessrun/run.go)
2. **DSH 模型和目录。** 执行 `aih harness dsh --model deepseek-v4.1-flash -- --patch "$overlay" --no-open --port "$port"`，在 Chromium 打开本机地址。用该次调用的 `workspace-controller.documentsDirectory` 指向独立目录。固定路由的私有 overlay 保留已生成的完整 `llm-pi-ai.config.providers.aih` 配置及模型目录，使用精确 `X-Account-Ref`、同一随机 `X-Aih-Chat-Continuity` 和 `X-Aih-Chat-Continuity-Mode: deepseek-unsigned`。先前只给 headers 的 overlay 覆盖了模型目录，返回 `INVALID_CONFIG`。另一次给出歧义提示的对话只返回数字，未计入色号复述成功。
3. **Pi 恢复和压缩。** 用 `aih harness pi --model deepseek-flash -- --session-dir "$session_dir" --session-id "$uuid" --tools read -p "$prompt"` 启动，用 `aih pi resume "$session_file" --model deepseek-flash --no-tools -p "$followup"` 选回原始 JSONL。手动案例在独立设置中保留 20 个近期 token，再发送 Pi RPC 的 `compact` 命令。自动案例在 128,000 token 窗口内设 `reserveTokens=126200`、`keepRecentTokens=40`，将触发阈值缩到 1,800 token。
4. **两类 HTTP 400。** 自动压缩后的 Pi 重试在线路中只有一条 assistant 历史，键为 `content`、`reasoning_content`、`role`，推理字段 597 字节，请求无账号钉选和连续性 scope。Chat decoder 将该字段读为摘要，Claude 编码器严格拒绝缺少兼容原始载体的摘要，客户端收到 `unsupported_parameter`。未钉选的 DSH 失败回合也留下了含 reasoning 的工具历史及同一错误码，未单独抓取该失败请求的线路。相反，12-06 Suite 5C 的第二轮明确返回 `thinking_continuity_unavailable`，表明已进入身份、账号和历史匹配检查。前一轮响应仅为 `OK`。[Chat 解码器](../../internal/adapters/clientprotocol/openaichatcompletions/message_decoder.go) · [Claude 内容编码器](../../internal/adapters/claude/messages/content_encoder.go) · [HTTP 错误处理](../../internal/transport/http/openaichatcompletionsapi/handler.go)
5. **Gateway 重启。** 独立的回环 AIH Server 使用自己的 SQLite 和一次性本地密钥，通过转发连接已授权的实际模型 Gateway。首次注册账号后立即推理，目录尚未就绪，得到 `404 model_not_found`。复验先执行 `aih account models refresh` 并确认目标模型可用。故障只施加给独立进程。现有 Gateway 与实际模型服务在两个请求间持续运行。隔离二进制 SHA-256 为 `1a1c8acf477460e409aae9c04c6aa466f511592b8a43eb22fcbbf80cf2d4c853`，构建时用 Go overlay 为一个并行编辑文件选取该提交的原始 blob。见 `gateway-real-restart.json` 与 `gateway-restart-build.json`。

### Pi 自动压缩后保留了哪些绑定

额外三条 Pi 1.4.0 原生会话使用隔离 Gateway、明确选择的账号和实际 `deepseek-v4.1-flash` 上游。用 `aih harness pi --provider claude --account "$ref"` 启动，用 `aih pi "$ref" resume "$session_file"` 恢复。每个模型 POST 都保留正确的 `X-Account-Ref`。后两条另外通过 Pi 的 `before_provider_headers` 扩展钩子，为指定会话和 AIH 模型添加同一随机 scope 与 `deepseek-unsigned`。逐次对照确认普通推理、压缩与恢复请求均保留这两个字段。测试专用扩展只在这两个会话生效。

| 会话 | 压缩后所保留的 assistant | 实际结果 |
| --- | --- | --- |
| `dd7d28e8-19db-4b1b-a014-e05cef0b8451`，仅固定账号 | 两次自动压缩，末次保留 17 字节纯文本 | 新进程首试 503，Pi 原生重试得到 200，答对色号 |
| `8d53ae5e-45b4-4db9-8352-01fc52c10303`，固定账号及 scope | 两次自动压缩，末次摘要 1,434 字节，保留此前的 190 字节 thinking 及 17 字节文本 | 首轮文件回合答对。新进程恢复带上相同绑定并返回 `X-Aih-Thinking-Continuity: degraded`、HTTP 400 `unsupported_parameter` |
| `94d4b708-a04f-4e7b-8545-248f58935bf6`，固定账号及 scope | 一次自动压缩，保留原 assistant 的 364 字节 thinking 和 `read` 调用。原生工具结果匹配原调用 ID | 同一进程在工具回传时已返回 degraded / 400。新进程使用相同工具设置恢复，再次得到同一结果。实际上游只收到最初生成工具调用和生成摘要的两次请求，均为 200 |

第三条会话的 system 内容在三个业务请求中摘要一致。用户消息在压缩前的 SHA-256 以 `6bd22fa21d6a` 开头，压缩后两次均为 `c1db405154dc`。原始模型响应、Pi 原生历史及两次回传中的 364 字节推理 SHA-256 都以 `b486030a6805` 开头。Gateway 的连续性查找把可见历史前缀计入索引，允许重新建立绑定的前缀限于纯文本；此处新摘要后保留了旧推理和工具调用。证据为 `pi-explicit-account-wire.json`、`pi-explicit-compaction-boundaries.json`、`pi-explicit-scope-digests.json` 和 `pi-explicit-scope-proof.json`。[Gateway 连续性处理](../../internal/transport/http/openaichatcompletionsapi/thinking_continuity.go)

### Pi 自动压缩后重新推理

北京时间 01:31 起，使用 `aih harness pi` 入口、Pi 1.4.0、固定的 Claude #25 与 `deepseek-v4.1-flash` 复核修复 `9fd0e3704`。Go 启动器写入的扩展与 Node 投影文件逐字节相同。调用方显式设置 `AIH_CHAT_CONTINUITY=deepseek-unsigned`，为这条会话提供独立的 32 位十六进制 `AIH_CHAT_CONTINUITY_SCOPE`，恢复时沿用该设置。Pi 在自动压缩保留旧推理或工具记录时，根据当前分支的公开文本、已配对的工具调用与结果生成完整摘要。工具回合尚未闭合时取消此次压缩。新的推理范围记录在 Pi 正式提交的 compaction 条目中。[Pi 扩展](../../internal/runtime/harnessrun/assets/pi-extension.ts)

会话 `01a24c6f-0fa6-754e-a166-aa29934e3104` 三次建立新的推理范围，另外完成两次 Pi 自带的纯文本压缩。三份新范围摘要分别是 1,368、1,471 和 1,539 字节，依次保存已读取的一、二、三个文件色号。每个新范围首次发给网关的消息均只有 system 和摘要。在该范围后续的思考摘要与工具调用 ID 中，先前范围的重现数均为零。所有新工具结果与其调用 ID 相符。新进程从第二个新范围继续，读取第三份文件，并在第三个新范围内答对三个色号。从首次压缩之前原生 fork 后，新分支使用初始范围；用 `switch_session` 回原会话后恢复第三个新范围并答对三个色号。17 个真实上游 POST 全部返回 200，所有业务请求均保持正确账号，零 degraded。

| 压缩期间的实际操作 | 会话文件与下一次请求 |
| --- | --- |
| 用户从 Pi RPC 执行 `abort` | 新增边界与 compaction 均为零。恢复后四个业务请求使用原范围，HTTP 200 |
| 已发起摘要时，热更新任务 profile 移除账号绑定 | 早期草案取消了压缩，任务观测器随后拦下一次未绑定请求并在本地返回 409。最终修复重取 registry 中的模型及账号，绑定变化时通过 Pi 的 `ctx.abort()` 结束当回合。最终实测到达观测器的未绑定请求为零，新增边界与 compaction 均为零。按原账号恢复后四个业务请求使用原范围，HTTP 200 |

原始回执为 `pi-new-chain-run-1f84ac04.json`（连续压缩与切换）、`pi-new-chain-run-76315cd6.json`（用户取消）、`pi-new-chain-run-18539180.json`（早期草案的 409）和 `pi-new-chain-run-fab081dd.json`（最终热变）。`pi-automatic-fresh-scope-proof.json` 对照了每个边界的推理摘要、工具 ID 和分支。账号池路由、其他模型与受签名的供应商专用历史仍需独立验收。

## DSH TUI 的原生恢复和手动压缩

Mac 上通过 `aih harness dsh-tui --provider claude --account "$ref" --model deepseek-v4.1-flash` 启动了 DSH 0.2.1-rc.5 和实际终端渲染器 0.20.2。CLI 与隔离 Server 均从 `b4c406f5f` 构建。两个独立工作目录各自使用任务账号，模型回执确认实际服务账号为 Claude #25。该批次的去凭据记录位于 `.test-artifacts/r01-r18-dsh-tui/`。

| 路由与原生会话 | 实际操作与结果 | 原始记录 |
| --- | --- | --- |
| 默认配置仅固定账号，`81d62327-e596-495c-b148-cb34387ff038` | 第一个回合原生 `read` 返回随机码，模型答对并 `completed`。下轮要求写文件，收到 HTTP 400，目标文件未生成。新进程用 `/resume` 选回原会话，终端显示旧码，要求复述时仍返回 HTTP 400 `unsupported_parameter`。此次模型请求保有账号绑定，未携带连续性 scope。 | `default-first-history.json`、`exact-default-restored.json`、`default-after-exact-resume.json`、`wire-local-fd8d8d0a.json` |
| 显式单会话 `deepseek-unsigned`，`68164b1e-032f-4af4-a6d0-28b9ad32761f` | 第一个进程用原生 `read`、`write` 复制无末尾换行的文件。源与输出均为 19 字节，SHA-256 均为 `d86dcb2e2d5e6edb0f2bb50215008418b9acfd243bebb735512803acda024ef6`。第二个进程选回同一会话，只读重启后新建的文件，准确答出新旧两个码。 | `independent-file-comparison.json`、`pinned-process-replacement.json`、`pinned-renderer-resume-proof.json` |
| 同一会话和绑定，原生 `/compact` | 事件 117、118、120 分别为 `compaction/start`、`compaction/summary`、`compaction/end`。5,034 字节的公开摘要含此前三个码。压缩后第二个进程只读新增的一个文件，答对新码和两个旧码。正常退出后，第三个进程选回原会话，只读停机期间新建的文件，答对新码、压缩前的旧码和压缩后读过的码。 | `pinned-native-compaction-checkpoint.json`、`pinned-after-compaction-exit.json`、`pinned-renderer-resume-proof.json`、`pinned-final-exit.json` |

显式绑定通过 DSH 官方 `--patch` 加载单会话配置，三个进程为该会话沿用同一账号及 scope。原生 PID 依次为 30510、35622、37127，八个回合均 `completed`。三次恢复或压缩后的文件读取均有匹配的调用与结果 ID。25 次上游模型 POST 均由 #25 返回 HTTP 200，零 degraded。先前尝试复制含末尾 LF 的另一文件时，模型三次提交的写入内容分别为 12、18 和 20 字节，均与 19 字节源文件不同。上表的逐字节结果仅涵盖无末尾换行的文件。见 `pinned-before-restart.json` 与 `upstream-local-5db0c465.json`。

### DSH TUI 自动压缩后的恢复

另外两条独立会话各自固定 #25 和专属 `deepseek-unsigned` scope。仅在任务私有的 DSH provider 配置中，把该模型的 `contextWindow` 从 1,000,000 调为 90,000，`maxTokens` 从 384,000 调为 4,096。原生 `request/context` 与 `request/header` 分别回读了这两个数值。两条会话均由正常模型回合触发压力处理，全程未执行 `/compact`。

| 历史来源 | 原生事件与跨进程结果 | 原始记录 |
| --- | --- | --- |
| 工作区文件，`aafbe87a-73b9-488b-9a0d-b55d68f95c51` | 前两回合 `completed`。第 3 回合读完第二份 22,018 字节文件，两条 `compaction/prune` 分别替换 5,870 token 的旧工具结果，事件 47、49 无摘要条目。随后的模型请求和新进程恢复后要求读新文件的请求都返回 HTTP 400 `unsupported_parameter`，恢复回合没有文件调用。7 次到达实际 #25 的 POST 均返回 200。 | `automatic-context-policy.json`、`automatic-first-pressure-records.json`、`automatic-pruned-restored.json`、`automatic-prune-final-routing.json` |
| 公开用户文本，`15c5b92f-ebf8-49c7-abd3-b00a272d665d` | 第 7 回合触发两次完整的 `compaction/start → summary → end`（63/64/66、67/68/70）。两份摘要分别为 1,279 和 1,222 字节，均保留初始随机码。随后的推理返回 400。PID 44051 正常退出后创建新文件，PID 46072 恢复原线程。第 8 回合的自动摘要在 82/83 以 `unsupported_parameter` 结束，未新增摘要，随后的推理也返回 400，未发起文件调用。三次失败请求均保持正确账号与同一 scope，并各含一条带推理字段的历史 assistant。10 次到达实际 #25 的 POST 均返回 200。 | `automatic-public-policy.json`、`automatic-public-checkpoints.json`、`automatic-public-first-process-exit.json`、`automatic-public-resume-routing.json` |

DSH TUI 0.20.2 的官方 `@deepseek-harness-tui/dsh-tui/preset-patch` 可以只给 `standard` 预设的 `compaction-basic` 设置 `retainTokens=0`。原生选择器仍保留最近一条完整消息。两条新会话沿用相同的公开输入文件和 #25 模型，各用独立 scope。结果取决于检查点之后留下的消息。见 `retain-zero-official-profile.json` 和 `automatic-native-lineage.json`。

| 压缩实际留下的最后一条消息 | 自动压缩与跨进程验证 |
| --- | --- |
| 已闭合的 `reasoning` + `text`，`1000a712-b1f9-4fb6-806c-4173935e63ba` | 窗口 90,000。第 5 回合生成 1,696 字节摘要（47/48/50），含原码，保留的唯一非 system 消息是 41。改变原前缀后，当前推理与新进程要求读新文件均返回 400 `unsupported_parameter`，恢复回合未发起工具调用。7 次到达 #25 的模型 POST 均返回 200。见 `retain-zero-native-checkpoint.json`、`retain-zero-restored.json`。 |
| 已闭合的纯 `text`，`7b45fa37-da31-45f6-881a-77abe3bff7ea` | 初始窗口 200,000。第 7 回合自然结束后，确认最后一条 assistant（65）只有公开正文，正常退出，再以窗口 90,000 恢复。第 8 回合自动压缩（72/73/75）覆盖 8–64，仅保留 65。2,118 字节摘要含原码。原生 `read`（82/83）读取新文件，答对新旧两码。关闭后又在停机期间建新文件，第三个进程恢复同一会话，只读该文件，答对新码与两个旧码。三个 PID 为 47229、48382、50400，九个回合均 `completed`，15 个模型 POST 均由 #25 返回 200，零 degraded。见 `retain-plain-selected-tail.json`、`retain-plain-checkpoint-and-first-tool.json`、`retain-plain-third-process-receipts.json`。 |

纯文本对照中，DSH 原生记录的响应 ID 与实际上游经 Chat 返回的 ID 相同，下一次 Chat 请求中的这条保留消息只含 `role`、`content`。原始绑定记录按账号、scope、模型及完整可见前缀匹配。前两条失败会话的绑定库分别有 7、10 条未隔离记录，五次 400 的响应均带 `X-Aih-Thinking-Continuity: degraded`。在这两条旧前缀已经变更的会话中，DSH 的公开响应 ID 没有提供 Gateway 所需的原前缀证明。[Gateway 连续性校验](../../internal/transport/http/openaichatcompletionsapi/thinking_continuity.go)

## F05 双向原生消息、ACK 与幂等

Pi 1.4.0 的 RPC 会话 `699d8559-bfc9-4af8-a578-a3a5d1897381` 与 DSH 0.2.1-rc.5 的官方 SDK 会话 `b0b8c59d-c6bb-40d2-9992-c239190a83f8` 同时连接同一独立本机房间。用 `aih collab enroll` 为二者分别登记，通过 `pi-extension` 与 `dsh-extension` 将各自的原生会话绑定到对应成员。两端都使用 `deepseek-v4.1-flash`。操作员仅在各自原生界面发出回合指令，模型调用会话专属的协作工具。实际模型链路共记录 22 个 HTTP 200。

| 原始方向 | 原消息 ID | 关联回复 ID | 原消息 / 回复的 ACK（UTC） |
| --- | --- | --- | --- |
| Pi → DSH | `4fcf0a53-df4e-4796-acd5-fb5196148581` | `bab5ecfa-62e8-4cc9-895d-ece9b8c599cc` | 16:54:21.299 / 16:54:32.520 |
| DSH → Pi | `8dbb2b45-5c35-42eb-baaf-97b84e0fbe29` | `e6ab03ef-03ec-4676-ae5a-9bbfd588d570` | 16:54:43.427 / 16:54:52.334 |

双方分别用两个不同的原生 tool-call ID 重复调用 `collab_send`、`collab_reply_ack` 和 `collab_ack`。六组重复调用的参数、消息 ID 和已生成的时间戳逐组相同。每个回复的 `replyTo` 都指回对应原消息。收发前后两端均持有有效原生租约。两个进程都退出后，租约均离线，重新打开 SQLite 仍只有四条记录，全部带 ACK。原生工具日志及历史 SHA-256 在 `f05-pi-dsh-native-fixed.json` 和 `f05-pi-dsh-idempotency-receipts.json`。

最初的双模型回合已成功互投，但 DSH 在正常 EOF 后退出 1。独立复验将异常定位到协作扩展在 Cordis 同步 `dispose()` 返回值上调用 `.catch`。修复后上述完整双向流程的 Pi、DSH 均正常退出 0，DSH 的 stderr 无错误。前后对照见 `f05-pi-dsh-native.json`、`f05-dsh-dispose-baseline.json` 和 `f05-dsh-fix-build-v2.json`。[DSH 会话适配器](../../internal/runtime/collaboration/assets/dsh-collaboration.mjs)

## 支持范围与历史证据

本地 `aih harness` 配置入口有 Pi、DSH Web 和 DSH TUI。Linux 原生工作区另有 AGY、Codex、Claude、Pi、DSH、OpenCode 适配器。协作库允许 13 个 Harness 身份，DSH TUI 与 DSH 共用身份命名空间。三处登记分别用于启动、挂载工作区和绑定房间身份。[本地启动表](../../internal/runtime/harnessrun/adapters.go) · [原生工作区](2026-11-29-remote-workspace-v2.md) · [协作身份](../../internal/runtime/collaboration/native_session.go)

| Harness / 入口 | 已留存的真实结果 | 仍需复验的范围 |
| --- | --- | --- |
| Pi、DSH Web | 本轮见上表。11-29 曾有原生协作回复及 ACK | 同一批次的双模型互投、跨设备断网恢复和重复投递。Pi 自动压缩后的池路由仍失败 |
| DSH TUI | 0.20.2 原生文件读写、显式绑定后手动压缩，以及 `retainTokens=0` 且末条仅为公开正文时的自动压缩与新进程续聊已通过。11-29 的 #25 报告另有两个 Reply + ACK | 默认配置的连续回合、显式绑定下保留推理的自动摘要及本轮工具裁剪后的续聊仍返回 400。其他账号与模型仍待实测 |
| Claude Code、Codex | 12-06 Suite 5 的 Claude CLI 输出文件中的标记，Codex CLI 记录 `cat probe.txt` 并输出正确标记 | Codex 原生 App Server 指定账号的完整远程回合，以及两入口的故障和压缩恢复 |
| OpenCode 2.4.2 | 12-06 Suite 5C 的 `big-pickle` 实际读取文件并输出正确标记；12-07 Mac 固定 Claude #25（`deepseek-v4.1-flash`）完成三进程权限拒绝预检、单次 `read` 审批、跨进程恢复读新文件并复述旧码，以及 `shell pwd` 的单次批准与拒绝（9/9 上游 HTTP 200），见[OpenCode 实机回执](./2026-12-07-opencode-native-resume.md) | 远端 Linux/FUSE 工作区内的写入、自动压缩与跨设备协作 ACK |
| Antigravity | 12-03 AWS AGY 以 `gemini-4-hydrogen` 读取并编辑 Mac 权威文件，Mac 命令返回 `Darwin`，原生 `end_turn`。12-06 Suite 5 另记录 AWS CLI 版本 1.5.20 | 当前构建的跨设备重跑及断线恢复 |
| CodeBuddy / CN | 上表两个官方入口分别使用 `AIH_CHAT_CONTINUITY=deepseek-unsigned` 和各自独立的 scope。压缩后的模型请求均仅含 system、user、user 三条消息。11-29 #25 报告还各有 2 个 Reply + ACK | 自动压缩、远程工作区和当前版本跨设备消息恢复 |
| Gemini CLI、Kimi CLI | 11-29 #25 报告各有 2 个 Reply + ACK。Gemini 终态未独立确认，Kimi 有退出 0 与恢复提示 | 本轮实际版本、推理、文件与历史恢复。旧路由对实际服务账号未逐回合独立核验 |
| Kiro、Qoder / CN 家族 | 11-29 Kiro 3.7.1 创建会话时提示 `Authentication required`。Qoder 1.1.101 显示 `Not logged in`，官方 BYOK 向导需要登录 | 当前授权身份下的实际 BYOK 推理和家族代表端到端回合 |
| 其他协作客户端 | 11-29 #25 报告另列 Grok、ZCode、WorkBuddy / CN、Cline 的账本回复及各自原生状态 | 各客户端仍以其专属协议、终态和当前账号证据为准 |

此前真实客户端的版本、逐条消息和 ACK 时间可分别查阅[客户端互操作记录](../architecture/collaboration-client-interop.md)、[11-29 账号 #25 账本](../architecture/collaboration-acceptance-account25-20261129.md)和[12-03 AWS AGY 回合](2026-11-29-remote-workspace-v2.md#2026-12-03--live-aws-agy-on-mac-native-workspace)。12-06 本机原始日志在 `.test-artifacts/r01-r18-delivery-20261206/`。

## F01–F09 验收边界

| 项目 | 可签署的范围 | 仍开放的验收 |
| --- | --- | --- |
| F01–F04 | 本地启动与真实文件工具、12-03 AGY 单一远程组合，以及此前 Codex App Server 的协议启动 | 各受支持远程工作区组合中的真实模型读、写、命令、审批和恢复 |
| F05、F09 | 12-07 Pi 与 DSH 实际在线互投与 ACK、双向原生工具重试幂等、关闭后的持久账本。12-06 Suite 2 的拓扑采样中五个成员均为 `nativeConnected=false` | 物理跨机断网、远端重复投递恢复、相应时间点的 WebUI 拓扑与账本核对 |
| F06 | 本轮 Pi、DSH Web、DSH TUI、CodeBuddy、CodeBuddy CN 都取得原生文件工具与真实模型回执。12-06 Gateway 的 `gemini-2.5-flash`、`deepseek-flash` 返回正确标记，`gpt-5.4` 返回 403 | 其余明确支持的 Harness × 账号 × 模型组合 |
| F07、I03 | 一条显式绑定的 DeepSeek 无签名工具回合跨隔离 Gateway 强制重启恢复。DSH Web 与 TUI 的含推理工具历史在显式模式中通过 | 其他模型、原生签名载体、物理断网、Hub / Connector / Harness 联合故障 |
| F08 | Pi 手动压缩、纯文本自动压缩，以及显式绑定的 DeepSeek 多次自动压缩后均能从新进程续聊。CodeBuddy、CN 与 DSH TUI 已验证手动压缩及新进程恢复。显式绑定的 DSH TUI 在公开正文尾部也完成自动压缩及跨进程续聊。DSH Web 已验证刷新与进程重启 | DSH TUI 保留推理的自动摘要及工具结果裁剪后的 400，Pi 池路由、其他模型与受签名的供应商历史、DSH Web 压缩、跨设备消息及其余客户端续聊 |

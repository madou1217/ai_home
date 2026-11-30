# AIH 协作回归报告 — Claude #25 · 2026-11-29

## 结论

38 条真实发送消息，34 条具有回复与 ACK，4 条 Codex 消息未完成。15/18 个家族验收项已取得本轮通信证据；这不等于 15 项全部原生终态均通过。Qoder Family 与 Kiro 未完成真实推理。

所有回归脚本显式请求 Claude #25 / deepseek-v4.1-flash，没有主动更换账号或模型。现有 Gateway 的 X-Account-Ref 是偏好钉选，存在池回落；本轮旧网关没有逐条校验实际服务账号响应头，因此不将全部 34 条声称为已独立证明由 #25 推理。原生直连 #25 探针及刷新后 Relay 探针成功。

## 1. 账号与故障处理

账号 #25 最初 Native Direct 成功，Gateway Relay 连续 503。Server 模型目录为空；执行 aih account models refresh claude:25 后取得 15 个模型，目标模型 enabled，真实 Relay 返回 AIH-25-RELAY-OK。随后串行回归。最后新 Gateway 实际模型验收启动时管理授权已不可用，无法继续解析 #25；未尝试读取或绕过管理密钥。

## 2. 本轮汇总

| Agent | 发送 | Reply + ACK | 原生终态/备注 |
|---|---:|---:|---|
| Claude Code | 6 | 6 | native completed; matched message ID |
| Codex | 4 | 0 | failed; HTTP 401 from separate official App Server diagnostic；Bridge rejected unsuccessful native turn; no completed event |
| Pi | 2 | 2 | exact reply/ACK and agent_start; independent terminal not asserted |
| DeepSeek Harness | 2 | 2 | exact reply/ACK; session/wait attempted but outcome not independently asserted |
| DeepSeek Harness TUI | 2 | 2 | state=error; post-tool 429/503; operator terminated；state=done, native exit 0 |
| Gemini CLI | 2 | 2 | result=None; is_error=None |
| Grok | 2 | 2 | end.stopReason=end_turn |
| Kimi CLI | 2 | 2 | exit 0; session.resume_hint observed; independent terminal not asserted |
| OpenCode | 2 | 2 | step_finish.reason=stop |
| Antigravity | 2 | 2 | result.status=SUCCESS |
| ZCode | 2 | 2 | projection.status=idle; exit 0 |
| CodeBuddy | 2 | 2 | result=success; is_error=False |
| CodeBuddy CN | 2 | 2 | result=success; is_error=False |
| WorkBuddy | 2 | 2 | result=success; is_error=False |
| WorkBuddy CN | 2 | 2 | result=success; is_error=False |
| Cline | 2 | 2 | run_result.finishReason=completed |
| Qoder Family | 0 | 0 | 1.1.101，官方 Not logged in；BYOK 向导依赖登录 |
| Kiro | 0 | 0 | 3.7.1，ACP initialize 成功，session/new Authentication required；指定账号 BYOK 未建立 |

## 3. Codex 跨 Provider 路由缺陷

旧版 Codex native HTTP fast path 在同名模型具有 Codex 路由时，不检查 X-Account-Ref 所属 Provider，错误打开 Codex 池。真实 Codex App Server 诊断得到 401 InvalidApiKey；没有证据证明该上游错误就是唯一失败原因。

新增 provider identity preflight：已知非 Codex pin 在 Codex 专用 payload 归一化前交给 Canonical；账号读取失败不进入原生池。使用两份同名模型目录、独立 aih-server、官方账号管理命令及确定性本机 HTTP 协议 fixture 做对照：旧版 418，Claude 请求 0、Codex 请求 1；新版 200，Claude 请求 1、Codex 请求 0，served account header 与指定 Claude fixture 一致。这里验证真实网关路由，不是模型推理。原生 Codex #25 新版端到端复测未完成。

## 4. 逐条原始通信记录

本轮单独记录，不与 #24 历史统计合并。UTC 为账本原始时间；发件方可能是实际 MCP 测试驱动，并非都是真实发件模型。每个回合的模型终态采用上述保守分类。

### Claude Code

#### Claude Code · 01
- 运行：`claude-bridge-native-a4f8adfc`；发送：2026-11-29T06:13:40.113Z UTC；source (pi) → claude (claude)
- 消息 ID：`22b677b4-4c5a-4729-850a-220c6854234d`；ACK：2026-11-29T06:13:42.264Z；终态：native completed; matched message ID

发送原文：

> Validation only. Use the collab_reply_ack tool for the message ID in this incoming prompt. Reply with exact body CLAUDE-BRIDGE-42886c136cc44f4d9d9507278da10233 and fresh request_id. Do not perform other actions.

回复 ID：`1d4983a7-0860-4768-bcb1-3b31dd160ea5`；回复时间：2026-11-29T06:13:42.264Z UTC；回复自身 ACK：无。

> CLAUDE-BRIDGE-42886c136cc44f4d9d9507278da10233

#### Claude Code · 02
- 运行：`claude-bridge-native-a4f8adfc`；发送：2026-11-29T06:13:43.174Z UTC；source (pi) → claude (claude)
- 消息 ID：`faf4df67-1595-4df5-9eaf-b019de54bc65`；ACK：2026-11-29T06:13:44.314Z；终态：native completed; matched message ID

发送原文：

> Validation only. Use the collab_reply_ack tool for the message ID in this incoming prompt. Reply with exact body CLAUDE-BRIDGE-efe5c2c3bed14658be35378c72e71183 and fresh request_id. Do not perform other actions.

回复 ID：`af71d55b-603c-493b-ac21-b2be55803da6`；回复时间：2026-11-29T06:13:44.314Z UTC；回复自身 ACK：无。

> CLAUDE-BRIDGE-efe5c2c3bed14658be35378c72e71183

#### Claude Code · 03
- 运行：`claude-bridge-native-e3116fa7`；发送：2026-11-29T06:19:25.520Z UTC；source (pi) → claude (claude)
- 消息 ID：`9772b5e6-4c04-4055-87a1-a421a43bfce7`；ACK：2026-11-29T06:19:29.906Z；终态：native completed; matched message ID

发送原文：

> Validation only. Use the collab_reply_ack tool for the message ID in this incoming prompt. Reply with exact body CLAUDE-BRIDGE-4548f8ef302d4fdb8e6b7fb497e82ab4 and fresh request_id. Do not perform other actions.

回复 ID：`8e876379-1265-4627-b2d6-19fae41b77a1`；回复时间：2026-11-29T06:19:29.905Z UTC；回复自身 ACK：无。

> CLAUDE-BRIDGE-4548f8ef302d4fdb8e6b7fb497e82ab4

#### Claude Code · 04
- 运行：`claude-bridge-native-e3116fa7`；发送：2026-11-29T06:19:31.379Z UTC；source (pi) → claude (claude)
- 消息 ID：`ef1ed3cf-2697-44a1-aacf-15ced97b4de2`；ACK：2026-11-29T06:19:33.124Z；终态：native completed; matched message ID

发送原文：

> Validation only. Use the collab_reply_ack tool for the message ID in this incoming prompt. Reply with exact body CLAUDE-BRIDGE-b372c3c0456c42a9959127328aaa9ffa and fresh request_id. Do not perform other actions.

回复 ID：`31a82a0c-fe3b-4c37-ae56-37fa5f6cdf8f`；回复时间：2026-11-29T06:19:33.124Z UTC；回复自身 ACK：无。

> CLAUDE-BRIDGE-b372c3c0456c42a9959127328aaa9ffa

#### Claude Code · 05
- 运行：`claude-bridge-native-ccf72dd6`；发送：2026-11-29T06:21:06.613Z UTC；source (pi) → claude (claude)
- 消息 ID：`a00c6fae-598c-473c-a842-d4f2c92f21d7`；ACK：2026-11-29T06:21:10.265Z；终态：native completed; matched message ID

发送原文：

> Validation only. Use the collab_reply_ack tool for the message ID in this incoming prompt. Reply with exact body CLAUDE-BRIDGE-56cbf906ada84bf195ea91b6f8394678 and fresh request_id. Do not perform other actions.

回复 ID：`b987cc5e-297f-4046-8126-62efbf8d5a43`；回复时间：2026-11-29T06:21:10.264Z UTC；回复自身 ACK：无。

> CLAUDE-BRIDGE-56cbf906ada84bf195ea91b6f8394678

#### Claude Code · 06
- 运行：`claude-bridge-native-ccf72dd6`；发送：2026-11-29T06:21:11.532Z UTC；source (pi) → claude (claude)
- 消息 ID：`2ddf8efa-9dfa-46cc-b1da-e3d6d35600d7`；ACK：2026-11-29T06:21:13.438Z；终态：native completed; matched message ID

发送原文：

> Validation only. Use the collab_reply_ack tool for the message ID in this incoming prompt. Reply with exact body CLAUDE-BRIDGE-94714c3758884f909d43f38665e5d610 and fresh request_id. Do not perform other actions.

回复 ID：`511dc585-439b-4228-973c-60c7cca0538b`；回复时间：2026-11-29T06:21:13.438Z UTC；回复自身 ACK：无。

> CLAUDE-BRIDGE-94714c3758884f909d43f38665e5d610


### Codex

#### Codex · 01
- 运行：`codex-bridge-native-5303a9b0`；发送：2026-11-29T06:13:45.686Z UTC；source (pi) → codex (codex)
- 消息 ID：`7b592d7b-9354-4d9e-971f-6de63e2eb97d`；ACK：无；终态：Bridge rejected unsuccessful native turn; no completed event

发送原文：

> Validation only. Use the collab_reply_ack tool for the message ID in this incoming prompt. Reply with exact body CODEX-BRIDGE-4fcc84d8e6c846e18e51c7e79a314967 and fresh request_id. Do not perform other actions.

回复：无。

#### Codex · 02
- 运行：`codex-bridge-native-59fd50b2`；发送：2026-11-29T06:19:36.246Z UTC；source (pi) → codex (codex)
- 消息 ID：`a121d987-d5fa-46e3-932f-c2d4b5ac9362`；ACK：无；终态：Bridge rejected unsuccessful native turn; no completed event

发送原文：

> Validation only. Use the collab_reply_ack tool for the message ID in this incoming prompt. Reply with exact body CODEX-BRIDGE-7915b27477554d3f9bc63b14824112cc and fresh request_id. Do not perform other actions.

回复：无。

#### Codex · 03
- 运行：`codex-bridge-native-8abb6948`；发送：2026-11-29T06:21:16.110Z UTC；source (pi) → codex (codex)
- 消息 ID：`bb7dae61-abb5-480d-a55a-0f3a1c57bcd4`；ACK：无；终态：Bridge rejected unsuccessful native turn; no completed event

发送原文：

> Validation only. Use the collab_reply_ack tool for the message ID in this incoming prompt. Reply with exact body CODEX-BRIDGE-d4fa342a167c479fb54f4bf8f30f5b9a and fresh request_id. Do not perform other actions.

回复：无。

#### Codex · 04
- 运行：`codex-appserver-probe-57868fe5`；发送：2026-11-29T06:21:58.808Z UTC；source (pi) → codex (codex)
- 消息 ID：`8a5d64a0-ab1e-434e-a841-2accd7cf5851`；ACK：无；终态：failed; HTTP 401 from separate official App Server diagnostic

发送原文：

> Validation only. Reply with CODEX-APP-SERVER-d8ee0c17b39e438d95b66f0a85a2f587

回复：无。


### Pi

#### Pi · 01
- 运行：`pi-round-1-c06dfce7`；发送：2026-11-29T06:21:23.094Z UTC；codex-source (codex) → pi-worker (pi)
- 消息 ID：`f32f36a5-27ea-46e4-a6f4-0c7d0976410a`；ACK：2026-11-29T06:21:24.343Z；终态：exact reply/ACK and agent_start; independent terminal not asserted

发送原文：

> Protocol validation only. Please reply and acknowledge via the single collab_reply_ack tool with exact body AIH-LIVE-044e5c44-d119-42c4-a7fe-927f779bf389 . No other action.

回复 ID：`4a025892-218e-47be-bf05-7014deaa83f7`；回复时间：2026-11-29T06:21:24.343Z UTC；回复自身 ACK：2026-11-29T06:21:24.517Z。

> AIH-LIVE-044e5c44-d119-42c4-a7fe-927f779bf389

#### Pi · 02
- 运行：`pi-round-2-a2fc90c4`；发送：2026-11-29T06:21:29.385Z UTC；codex-source (codex) → pi-worker (pi)
- 消息 ID：`38e0482a-6d15-4fbf-ad31-c8127033a584`；ACK：2026-11-29T06:21:30.756Z；终态：exact reply/ACK and agent_start; independent terminal not asserted

发送原文：

> Protocol validation only. Please reply and acknowledge via the single collab_reply_ack tool with exact body AIH-LIVE-aa97e8ab-bee5-4a1a-9033-81d789a5b9a5 . No other action.

回复 ID：`6fab686a-ea32-4824-ac3a-786ae77f2a8e`；回复时间：2026-11-29T06:21:30.756Z UTC；回复自身 ACK：2026-11-29T06:21:30.807Z。

> AIH-LIVE-aa97e8ab-bee5-4a1a-9033-81d789a5b9a5


### DeepSeek Harness

#### DeepSeek Harness · 01
- 运行：`dsh-native-b6e8ad61`；发送：2026-11-29T06:19:00.612Z UTC；source (pi) → dsh-worker (dsh)
- 消息 ID：`e3d28487-cfba-43d6-a391-fac09931cedf`；ACK：2026-11-29T06:19:02.168Z；终态：exact reply/ACK; session/wait attempted but outcome not independently asserted

发送原文：

> Validation only. Reply and acknowledge this message using the collab_reply_ack tool with exact body AIH-DSH-DEEPSEEK25-5c18a45cb5594068a8555bde56800e0c. No other action.

回复 ID：`f0c78ba9-1106-4cfc-a990-dbeec91bf7c4`；回复时间：2026-11-29T06:19:02.167Z UTC；回复自身 ACK：无。

> AIH-DSH-DEEPSEEK25-5c18a45cb5594068a8555bde56800e0c

#### DeepSeek Harness · 02
- 运行：`dsh-native-c51869f9`；发送：2026-11-29T06:19:42.301Z UTC；source (pi) → dsh-worker (dsh)
- 消息 ID：`292b5ff1-9499-44b6-af43-097c2e2df23f`；ACK：2026-11-29T06:19:43.819Z；终态：exact reply/ACK; session/wait attempted but outcome not independently asserted

发送原文：

> Validation only. Reply and acknowledge this message using the collab_reply_ack tool with exact body AIH-DSH-DEEPSEEK25-0ac725de7e974168b19e48e0b1cb8c08. No other action.

回复 ID：`6153bd68-94e0-472c-870e-e6c0d7ead9d4`；回复时间：2026-11-29T06:19:43.819Z UTC；回复自身 ACK：无。

> AIH-DSH-DEEPSEEK25-0ac725de7e974168b19e48e0b1cb8c08


### DeepSeek Harness TUI

#### DeepSeek Harness TUI · 01
- 运行：`dsh-tui-real-b6138172`；发送：2026-11-29T06:19:18.621Z UTC；source (pi) → tui (dsh-tui)
- 消息 ID：`91865902-deb2-40e5-b188-7a435158c9a3`；ACK：2026-11-29T06:19:23.071Z；终态：state=done, native exit 0

发送原文：

> Validation only. Reply with AIH-DSH-TUI-7ff472ad08df44f79a5ea45cb1f3a6fd

回复 ID：`c87e8e25-ef57-4df9-b298-a87b141fe4b7`；回复时间：2026-11-29T06:19:23.071Z UTC；回复自身 ACK：无。

> AIH-DSH-TUI-7ff472ad08df44f79a5ea45cb1f3a6fd

#### DeepSeek Harness TUI · 02
- 运行：`dsh-tui-real-29c2b440`；发送：2026-11-29T06:20:00.413Z UTC；source (pi) → tui (dsh-tui)
- 消息 ID：`8c28ac02-ef15-4b8c-91bc-1641310776c5`；ACK：2026-11-29T06:20:05.367Z；终态：state=error; post-tool 429/503; operator terminated

发送原文：

> Validation only. Reply with AIH-DSH-TUI-80f32741ab0d4a37a741fe44963692c5

回复 ID：`ded0e8cd-a300-495c-b865-474ac6a2747e`；回复时间：2026-11-29T06:20:05.366Z UTC；回复自身 ACK：无。

> AIH-DSH-TUI-80f32741ab0d4a37a741fe44963692c5


### Gemini CLI

#### Gemini CLI · 01
- 运行：`gemini-retry-bfe403d3`；发送：2026-11-29T06:14:51.231Z UTC；source (pi) → gemini (gemini)
- 消息 ID：`acf3ca93-7042-4f7e-9c9b-7b189ecd9f9b`；ACK：2026-11-29T06:14:53.665Z；终态：result=None; is_error=None

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-7f4cf0cf6821416f87ff80f4400827b3

回复 ID：`632e3c8c-d56f-4c38-b4bc-b2ab46c59cac`；回复时间：2026-11-29T06:14:53.665Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-7f4cf0cf6821416f87ff80f4400827b3

#### Gemini CLI · 02
- 运行：`gemini-retry-4ff9813a`；发送：2026-11-29T06:15:49.730Z UTC；source (pi) → gemini (gemini)
- 消息 ID：`af952f92-a9e6-4b2d-89ad-9b88ab909803`；ACK：2026-11-29T06:15:52.199Z；终态：result=None; is_error=None

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-a029998664b64b778ead2df37803405e

回复 ID：`e1f13647-7215-4e7d-b180-96c85a1463f3`；回复时间：2026-11-29T06:15:52.199Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-a029998664b64b778ead2df37803405e


### Grok

#### Grok · 01
- 运行：`grok-retry-73bedc24`；发送：2026-11-29T06:14:55.661Z UTC；source (pi) → grok (grok)
- 消息 ID：`a3a6f430-a7d1-4d27-b903-93a34f38960d`；ACK：2026-11-29T06:15:08.414Z；终态：end.stopReason=end_turn

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-bef457dc554a462da436936b64c02ff4

回复 ID：`11dc236e-51aa-4126-ba55-abb19b05a111`；回复时间：2026-11-29T06:15:08.412Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-bef457dc554a462da436936b64c02ff4

#### Grok · 02
- 运行：`grok-retry-12a1e3e7`；发送：2026-11-29T06:15:54.299Z UTC；source (pi) → grok (grok)
- 消息 ID：`2f065468-ae5a-4da8-9f64-7116160a3c27`；ACK：2026-11-29T06:16:08.167Z；终态：end.stopReason=end_turn

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-0a2353a25e5d4500815f4c352db4e41a

回复 ID：`3fa7d378-ab06-42e7-97d2-5ee65efcec47`；回复时间：2026-11-29T06:16:08.163Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-0a2353a25e5d4500815f4c352db4e41a


### Kimi CLI

#### Kimi CLI · 01
- 运行：`kimi-retry-5ef4f0f7`；发送：2026-11-29T06:15:10.415Z UTC；source (pi) → kimi (kimi)
- 消息 ID：`f3aa1474-04bd-4748-9d8c-074a8797eef0`；ACK：2026-11-29T06:15:13.362Z；终态：exit 0; session.resume_hint observed; independent terminal not asserted

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-567eca7d66714ca48cf47a44dfda0cf9

回复 ID：`7fa5ac6d-1064-4ab4-a1b3-9ca2ab152fe5`；回复时间：2026-11-29T06:15:13.352Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-567eca7d66714ca48cf47a44dfda0cf9

#### Kimi CLI · 02
- 运行：`kimi-retry-ba9193d9`；发送：2026-11-29T06:16:10.414Z UTC；source (pi) → kimi (kimi)
- 消息 ID：`e8f7df97-1fab-447d-b9fb-67aecadcd46d`；ACK：2026-11-29T06:16:13.092Z；终态：exit 0; session.resume_hint observed; independent terminal not asserted

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-96efb7202cb8469a984be91a5633862c

回复 ID：`0d541a7b-1ca6-4279-8d48-eb7906b980ce`；回复时间：2026-11-29T06:16:13.085Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-96efb7202cb8469a984be91a5633862c


### OpenCode

#### OpenCode · 01
- 运行：`opencode-retry-26612192`；发送：2026-11-29T06:15:23.221Z UTC；source (pi) → opencode (opencode)
- 消息 ID：`08ddef19-ad02-41c2-b12b-b0043494d086`；ACK：2026-11-29T06:15:25.247Z；终态：step_finish.reason=stop

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-1f91c69e990b48429a4c496711cc979e

回复 ID：`6117740b-d91a-4890-99bd-9acf5dbd6465`；回复时间：2026-11-29T06:15:25.246Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-1f91c69e990b48429a4c496711cc979e

#### OpenCode · 02
- 运行：`opencode-retry-a1b5adb4`；发送：2026-11-29T06:16:23.288Z UTC；source (pi) → opencode (opencode)
- 消息 ID：`8a4da7dc-fd91-47fd-a8ff-93a04174c441`；ACK：2026-11-29T06:16:25.545Z；终态：step_finish.reason=stop

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-c9a6b60e51de42d6a5714713399117ee

回复 ID：`7a28c26b-6194-497b-afdd-5b54cf5df5ee`；回复时间：2026-11-29T06:16:25.545Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-c9a6b60e51de42d6a5714713399117ee


### Antigravity

#### Antigravity · 01
- 运行：`agy-retry-5fe1bfee`；发送：2026-11-29T06:15:27.617Z UTC；source (pi) → agy (agy)
- 消息 ID：`5428eaa3-3cc7-477f-b33b-5ddc2f2b778a`；ACK：2026-11-29T06:15:35.306Z；终态：result.status=SUCCESS

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-5fb2ec5fbbfd4d9d942a3fa665bb9874

回复 ID：`8dcb8378-6969-41e2-b38c-bd3f7b87c1c8`；回复时间：2026-11-29T06:15:35.305Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-5fb2ec5fbbfd4d9d942a3fa665bb9874

#### Antigravity · 02
- 运行：`agy-retry-acf58229`；发送：2026-11-29T06:16:27.533Z UTC；source (pi) → agy (agy)
- 消息 ID：`6579c683-ecd6-4421-a5cc-6ce99d865daa`；ACK：2026-11-29T06:16:42.588Z；终态：result.status=SUCCESS

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-b83aea8f23e9438f95bc9be8c6ae4899

回复 ID：`b903eb3b-8418-405c-920f-2e901028b10b`；回复时间：2026-11-29T06:16:42.587Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-b83aea8f23e9438f95bc9be8c6ae4899


### ZCode

#### ZCode · 01
- 运行：`zcode-retry-eea647ce`；发送：2026-11-29T06:15:42.504Z UTC；source (pi) → zcode (zcode)
- 消息 ID：`7a659900-1631-4221-a904-79482558bfe0`；ACK：2026-11-29T06:15:46.530Z；终态：projection.status=idle; exit 0

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-571d9d3238b34a20bc81e7006d939af8

回复 ID：`542c24ef-dec8-44fd-a899-13f5c27b3481`；回复时间：2026-11-29T06:15:46.530Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-571d9d3238b34a20bc81e7006d939af8

#### ZCode · 02
- 运行：`zcode-retry-d88a0cf6`；发送：2026-11-29T06:16:51.115Z UTC；source (pi) → zcode (zcode)
- 消息 ID：`fbb8f3ca-c739-4640-b277-e530f1ee77e4`；ACK：2026-11-29T06:16:54.946Z；终态：projection.status=idle; exit 0

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-85eb731b12284f06a256441764917282

回复 ID：`d33361d3-137e-48d9-ac84-c4f9741f5082`；回复时间：2026-11-29T06:16:54.897Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-85eb731b12284f06a256441764917282


### CodeBuddy

#### CodeBuddy · 01
- 运行：`codebuddy-retry-9f47e05e`；发送：2026-11-29T06:17:25.875Z UTC；source (pi) → codebuddy (codebuddy)
- 消息 ID：`2b2f76a1-29f5-4702-995a-2d00d4e56cb7`；ACK：2026-11-29T06:17:28.825Z；终态：result=success; is_error=False

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-19ac1ed44b2b4159a39e01753221a6ed

回复 ID：`4813a650-ed8e-4dc4-838f-af49905a0eb4`；回复时间：2026-11-29T06:17:28.824Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-19ac1ed44b2b4159a39e01753221a6ed

#### CodeBuddy · 02
- 运行：`codebuddy-retry-a1fdf83a`；发送：2026-11-29T06:17:34.786Z UTC；source (pi) → codebuddy (codebuddy)
- 消息 ID：`7feb6821-05de-444b-bb58-9cbd950272b0`；ACK：2026-11-29T06:17:37.332Z；终态：result=success; is_error=False

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-20de3d1d0b9a4b64845c459a6245139b

回复 ID：`a2de1fc2-3033-492c-85ca-f00f2683e939`；回复时间：2026-11-29T06:17:37.332Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-20de3d1d0b9a4b64845c459a6245139b


### CodeBuddy CN

#### CodeBuddy CN · 01
- 运行：`codebuddycn-retry-7333eecd`；发送：2026-11-29T06:17:30.601Z UTC；source (pi) → codebuddycn (codebuddycn)
- 消息 ID：`a2a7d570-2728-48ae-ab7f-2a9fe2930fe4`；ACK：2026-11-29T06:17:33.057Z；终态：result=success; is_error=False

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-d17d1f5e191e4a5c8a4b9a520981c5d4

回复 ID：`0e8e1a36-cbf4-487c-a643-003b9001a4b2`；回复时间：2026-11-29T06:17:33.056Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-d17d1f5e191e4a5c8a4b9a520981c5d4

#### CodeBuddy CN · 02
- 运行：`codebuddycn-retry-390151ac`；发送：2026-11-29T06:17:39.446Z UTC；source (pi) → codebuddycn (codebuddycn)
- 消息 ID：`abbbb736-775c-411d-9eff-c70df05e9ccf`；ACK：2026-11-29T06:17:42.393Z；终态：result=success; is_error=False

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-a8ec890d76b24b5e96d562db3149bd7c

回复 ID：`5b9737d6-53e3-4fc6-8a81-bc381cd353f7`；回复时间：2026-11-29T06:17:42.393Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-a8ec890d76b24b5e96d562db3149bd7c


### WorkBuddy

#### WorkBuddy · 01
- 运行：`workbuddy-retry-ef27502b`；发送：2026-11-29T06:17:46.457Z UTC；source (pi) → workbuddy (workbuddy)
- 消息 ID：`0912d6d7-fe12-4a8b-97a1-c06e4f48260c`；ACK：2026-11-29T06:17:52.652Z；终态：result=success; is_error=False

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-4937c7bf803e461494dac9220c0c3c35

回复 ID：`9e506a6a-69dc-4635-b25e-27870e62f709`；回复时间：2026-11-29T06:17:52.651Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-4937c7bf803e461494dac9220c0c3c35

#### WorkBuddy · 02
- 运行：`workbuddy-retry-64e8c948`；发送：2026-11-29T06:18:04.080Z UTC；source (pi) → workbuddy (workbuddy)
- 消息 ID：`9a180cd0-00bd-4a9b-b80d-763896a6bcca`；ACK：2026-11-29T06:18:14.077Z；终态：result=success; is_error=False

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-df480f145dff429e827b1c11a0ade5ce

回复 ID：`2ac0a332-666b-4620-b772-55a37b86c361`；回复时间：2026-11-29T06:18:14.076Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-df480f145dff429e827b1c11a0ade5ce


### WorkBuddy CN

#### WorkBuddy CN · 01
- 运行：`workbuddycn-retry-2bd2ae2b`；发送：2026-11-29T06:17:57.135Z UTC；source (pi) → workbuddycn (workbuddycn)
- 消息 ID：`bcda6c87-b462-4859-8394-d9b5f3cfc653`；ACK：2026-11-29T06:17:59.742Z；终态：result=success; is_error=False

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-bd6aad0d00cb4f9d8f6e9904251872b9

回复 ID：`c9007b1e-db7d-46df-8696-ed73e5ff0273`；回复时间：2026-11-29T06:17:59.742Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-bd6aad0d00cb4f9d8f6e9904251872b9

#### WorkBuddy CN · 02
- 运行：`workbuddycn-retry-4acfc4fc`；发送：2026-11-29T06:18:24.773Z UTC；source (pi) → workbuddycn (workbuddycn)
- 消息 ID：`509d032a-8025-4f2e-8572-9cf40178dd70`；ACK：2026-11-29T06:18:28.276Z；终态：result=success; is_error=False

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-db616a1942c44c018d72d2d6d06662a1

回复 ID：`e520bd6c-c71e-4dd7-b45c-b1658c1e04cf`；回复时间：2026-11-29T06:18:28.275Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-db616a1942c44c018d72d2d6d06662a1


### Cline

#### Cline · 01
- 运行：`cline-retry-92274021`；发送：2026-11-29T06:18:31.449Z UTC；source (pi) → cline (cline)
- 消息 ID：`750a18cd-c0b3-4ed7-b117-a919d71988fb`；ACK：2026-11-29T06:18:34.018Z；终态：run_result.finishReason=completed

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-1fc27cec392d467ea82186e0da3f8cb9

回复 ID：`d8aa289d-f757-4cfe-9a7e-8c84aa2f15e3`；回复时间：2026-11-29T06:18:34.018Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-1fc27cec392d467ea82186e0da3f8cb9

#### Cline · 02
- 运行：`cline-retry-065bbfed`；发送：2026-11-29T06:18:35.249Z UTC；source (pi) → cline (cline)
- 消息 ID：`400fb4e6-7b6c-4df4-8c1c-12428b366a1e`；ACK：2026-11-29T06:18:37.501Z；终态：run_result.finishReason=completed

发送原文：

> Protocol validation only. Reply and acknowledge using collab_reply_ack with exact body AIH-DEEPSEEK25-14047fd9e7914f2f8efde980fa81b6f0

回复 ID：`be228366-de0e-4ce3-935e-321d56a21d38`；回复时间：2026-11-29T06:18:37.501Z UTC；回复自身 ACK：无。

> AIH-DEEPSEEK25-14047fd9e7914f2f8efde980fa81b6f0

## 5. 尚未通过与审查边界

- Qoder CLI 官方 BYOK 文档：https://docs.qoder.com/cli/custom-models ，须先有合法登录；当前没有可用登录。不通过伪造 PAT 或修改厂商认证来验收。
- Kiro 官方 ACP initialize 已通过；session/new 与 mcp list/status 均要求登录。已新增 kiro MCP 配置片段生成器，实际客户端接受配置尚未验证。自定义推理端点公开功能请求：https://github.com/kirodotdev/Kiro/issues/8194 。
- DSH TUI 第 2 轮在 ACK 后遭遇限流与 503，未完成原生终态。已有 ACK 的任务不得自动重放。
- 旧 Gateway 可池回落；全量严格账号证明需逐请求核验服务账号或新增显式严格钉选契约。thinking-on 签名连续性与正式共享网关部署仍未完成。
- 独立 review 未取得结论：本轮后期账号管理授权不可用；采用自审、真实编译及隔离 HTTP 路由对照。原始证据目录：.test-artifacts/collab-account25，未提交凭据、原始配置或原始推理日志。


### 最终构建与交付边界

修复版 CLI/Server 已在本轮前一基线构建并完成针对性 Vet；同名模型路由对照真实 HTTP 验证旧版失败、新版通过。同步远端 99385253 后，最终重新编译因 proxy.golang.org 依赖下载超时未完成，最后一次隔离 HTTP 验证使用此前已构建的修复二进制。未部署生产网关，未取得独立代码审查通过结论。

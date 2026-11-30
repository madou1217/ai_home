# AIH Thinking-on 连续性专项验收 — 2026-11-29

基线：2e1d3d7d；使用上一轮已构建的 54b785cc CLI/Server（两基线之间仅报告变更）。

## 1. 实际验证

通过独立 AIH Gateway、一次性账号和确定性 loopback Anthropic HTTP fixture 验证协议。没有调用真实供应商，不将本地不透明测试标记描述为供应商签名，不将测试算入 Claude #25 模型成功率。

| 测试 | 第一轮 | 第二轮 |
|---|---|---|
| Anthropic thinking enabled 首轮 | 200 | 200 |
| 原样回放 thinking 与不透明字段、附工具结果 | 200，最终回复匹配 | 200，最终回复匹配 |
| Chat high effort 首轮 | 200 | 200 |
| Chat 输出包含可见 reasoning | 是 | 是 |
| Chat 输出包含不透明连续性字段 | 否 | 否 |
| Chat 回放 reasoning_content + 工具结果 | 400 unsupported_parameter | 400 unsupported_parameter |
| WorkBuddy reasoning 别名回放 | 未执行 | 400 unsupported_parameter |
| 两个 reasoning 字段冲突 | 未执行 | 400 |

后三类拒绝均未调用上游。

发送原文：LOCAL-TEST；工具 validation_echo 的参数 value=LOCAL-PAYLOAD；工具结果 LOCAL-RESULT；本地 fixture 最终回复 LOCAL-FINAL-OK。此处是确定性协议测试，不是实际模型生成的 reasoning。

## 2. 根因及修复边界

Chat response_state_content.go 仅投影可见 reasoning，忽略 Provider 私有 signature/encrypted/redacted carrier。Chat message_decoder.go 将 reasoning_content（或厂商 reasoning 别名）解码为 Canonical summary；Claude content_encoder.go 不允许把没有签名的可见摘要伪造成原生 thinking。现有 fail-closed 行为符合历史完整性边界，但不能满足该跨协议连续性场景。

后续需要评估真实客户端能否回放明确的 opaque carrier；不能回放的客户端需要隔离的会话连续性存储，并验证客户端身份、实际服务账号、模型、工具调用关联和历史内容的一致性。不能通过拼接、编造签名、静默删除 reasoning 或全局关闭 thinking 宣称修复。真实供应商端到端验收仍未完成。

## 3. 实际 Agent 委派

通过已安装 AIH 的 peer send 向现有 Claude 原生会话 ai-home-e9 (48324) 投递独立验收任务，ID pm-c32e2e2655e25cac0d539464659f23c7。状态 delivered / accepted。

委派内容：使用现有正常授权能力测试 Claude #25 / deepseek-v4.1-flash 的 native 和 Chat→Claude thinking-on 连续工具回合，记录实际服务账号、HTTP、工具结果、原生终态及证据路径；不提取凭据、不绕过权限检查、不更换账号、不改动共享源码或生产配置。

目前仅取得投递确认，没有收到独立验收结果，不算模型通过或独立审查通过。

## 4. 证据

.test-artifacts/collab-account25/ 下 thinking-wire-fd9fc9ac、thinking-wire-3b92cc85、thinking-wire-live.log、thinking-wire-repeat.log。两次真实 Gateway 进程测试退出码 0；代表预期协议行为及负向缺陷复现成功，不代表 Chat thinking-on 功能通过。

本轮只新增报告，未修改源码、生产网关、账号或其他 Agent 工作区。

## 5. 实现及隔离验收（第二阶段）

本轮在独立 Worktree 实现显式启用的 Chat→Claude thinking continuity。CLI：`AIH_CHAT_CONTINUITY=1 aih codebuddy relay claude 25 --model custom-local:deepseek-v4.1-flash`，需配套新版 CLI 与 Gateway。四个 CodeBuddy 家族入口共享机制；每个启动生成独立随机 scope。与 AIH_CHAT_REASONING=none 互斥。

### 5.1 实现约束

- 仅在 Chat Completions 显式 opt-in 时开启；绑定已认证 Bearer 的摘要、随机 scope、AccountRef、模型以及完整可见消息前缀。严格 pin 禁止 Canonical 普通账号池回落。普通请求保持原行为。
- 恢复的是当前 Gateway 实际接收的原生 signed thinking；不合成签名，不将不透明字段暴露给 Chat 客户端，不保存客户端凭据或完整提示原文。无显式 reasoning 配置时，opt-in 默认 high；已指定的非 none 配置保留。
- 内存缓存上限 256 项，每项捕获上限 256 KiB，查询有效期 30 分钟；过期在查询/写入时清理，容量满淘汰最早过期项。同一个可见键出现不同连续性内容时隔离该记录。Gateway 重启、历史截断、scope 变化或缓存失效后拒绝未证明的历史。
- 首版只支持单个前置、非空、带真实不透明签名的 thinking 块及可准确投影的文本/普通函数工具历史；多块、redacted、无签名 reasoning、媒体、namespaced/freeform 工具、模型别名实际输出不匹配等不能保证保真的场景不会被当作已支持。不是全局严格账号钉选或持久化会话存储。
- 在真实 Renderer 验证终态后发布记录：非流式在 Marshal 成功后，SSE 在终态帧刷新前，以避免立即续接的竞态。

### 5.2 实际隔离 HTTP 回归

使用独立 Go Server、真实路由、真实官方 Claude/Chat 编解码和确定性本机 Anthropic HTTP fixture。fixture 的 LOCAL-OPAQUE-FIXTURE 标记只用于协议测试，不是供应商签名；未调用真实模型。

| 场景 | 实际结果 |
|---|---|
| 非流式，两次工具调用、三次模型协议请求 | 200 / 200 / 200，原样恢复两段，最终 LOCAL-FINAL-OK |
| SSE，两次工具调用、三次模型协议请求 | 200 / 200 / 200，原样恢复两段，最终 LOCAL-FINAL-OK，收到 [DONE] |
| 错误 scope、错误 account、篡改初始提示/推理文本/工具参数 | 400 thinking_continuity_unavailable，未调用上游 |
| 删除 reasoning 或改变 scope（两种流式模式） | 400，无新增上游请求 |
| 不存在的严格钉选账号 | 503，无新增上游调用、无账号回落 |

隔离测试重复执行成功：thinking-continuity-bbe749a6、thinking-multiturn-8fec80a0、thinking-multiturn-71f9ba9f、thinking-multiturn-7d74ffb8。

### 5.3 实际原生客户端验收

真实 CodeBuddy / CN、WorkBuddy / CN 通过新版 aih relay 启动、连接真实隔离 Gateway 与 MCP。每个客户端三次请求均进入 Claude fixture，thinking.type=adaptive；两个 MCP 调用为 collab_reply_ack 与 collab_status；真实账本收到一次精确 reply 和原消息 ACK，原生终态 success、退出码 0。Codex fixture 收到 0 次推理调用。

发送者 source（Pi 标签的实际 MCP 驱动，并非真实 Pi 模型）→ worker。每条发送原文均为 LOCAL-NATIVE-TASK。原始账本如下，时间 UTC；回复自身未 ACK，不冒充双向全部 ACK。

| 客户端 | 消息 ID | 发送时间 | ACK 时间 | 回复 ID | 回复时间 | 实际回复原文 |
|---|---|---|---|---|---|---|
| CodeBuddy | 015ba428-5e78-4eab-95a2-44244fd2d4bc | 2026-11-29T08:59:43.839Z | 2026-11-29T08:59:46.409Z | 336e6aa4-f295-4e97-ab18-1a1befb68f01 | 2026-11-29T08:59:46.408Z | LOCAL-NATIVE-REPLY-3fa403a5ef704bf7900f742e01f58641 |
| CodeBuddy CN | 679811a1-15f2-4a51-8082-d20e5277f825 | 2026-11-29T08:59:49.141Z | 2026-11-29T08:59:52.011Z | d20b702c-572a-4306-aff4-a79c62c509da | 2026-11-29T08:59:52.011Z | LOCAL-NATIVE-REPLY-deb18501632e49cba92682fb735cfaab |
| WorkBuddy | 694317b5-87cf-4089-b7f8-8db612c23c0b | 2026-11-29T08:59:54.585Z | 2026-11-29T09:00:00.581Z | 4188b08e-e869-46c1-bd83-f59eb368cf58 | 2026-11-29T09:00:00.580Z | LOCAL-NATIVE-REPLY-21797e924a6d46bcaa0d7e9b945da0eb |
| WorkBuddy CN | 91eb391a-0240-4c79-b3e3-21bc1e113cdd | 2026-11-29T09:00:07.717Z | 2026-11-29T09:00:11.291Z | c1e4dca4-87bb-4655-85ba-d9b8eebb8a0b | 2026-11-29T09:00:11.291Z | LOCAL-NATIVE-REPLY-81a4650c7ddc4a9e916ae34588908374 |

原始证据：上述四个 thinking-native-client-* 目录及 thinking-native-*-verified.log。首批家族脚本误复用了循环变量 kind，错误调用 Codex、未进入推理；四条错误启动未计入验收，修正后四项全部实际通过。

### 5.4 交付与限制

同步 main cc749a77 后重新编译 aih、aih-server，相关 transport、inferencegateway、core/inference、providercli 的 Vet 与 git diff --check 通过。所有原始日志及临时账本保留在 .test-artifacts/collab-account25。

独立 Claude 会话追加委派 pm-ef74b2e3ac5ced27d24d1804bca10e53 已 delivered，截止交付没有收到独立报告。当前 aih account models list claude:25 仍提示需要 AIH_SERVER_MANAGEMENT_KEY。真实 #25 推理、真实供应商签名或无签名协议语义、正式部署和所有原生客户端的全量 thinking-on 回归未验收。本轮不替换生产 Gateway，不改主工作区及其他 Agent 的代码。

## 6. 多块连续性和活跃缓存修复

前一版存在固定创建时间 TTL 导致活跃长会话失效，以及多块/空文本 signed thinking 丢失的问题。现在完整匹配的祖先记录在请求历史全部验证通过后共同续期（仍保留 30 分钟不活动 TTL 与容量限制）；恢复多个前置 signed/redacted 块，保持原顺序。空文本但有签名的块不再被 Claude decoder 丢弃。缺少完成事件的不透明 reasoning 增量不得形成可回放缓存记录，删除 visible reasoning 也不能绕过该检查。

实际隔离 HTTP 回归：非流式及 SSE 各两次工具结果回传，两个可见 signed 块夹 redacted 块（thinking-multi-block-edaa8b61），及第二块为空文本但有签名（thinking-multi-block-final-4ebd19a2），均三次 HTTP 200 且原始 opaque 值保真。缺签名及删除 reasoning 的回放均 400、无上游请求（thinking-unsigned-b4b4a4e5）。此前单块回归也通过（thinking-multiturn-acf3bc03）。本轮实际 Go Server 构建与相关包 Vet 成功；续期逻辑经自审，未等待真实 30 分钟跨 TTL 验证。独立审查尚未返回，按 AGENTS.md 自审降级路径交付。仍未解决 Gateway 重启或历史压缩后的恢复、真实供应商无签名协议兼容与 #25 真实推理；隔离 fixture 不计真实模型成功。

## 7. 持久化、压缩边界和 DeepSeek 无签名兼容

本轮改动使用现有账号 SQLite Store 的独立 thinking_continuity 表，通过 AES-GCM 加密原生连续性块；客户端凭据、scope、AccountRef、模型、模式共同派生密钥，历史摘要作为 AEAD 关联数据。数据库不接收明文 Bearer 或提示原文。原始 signed / redacted 块与明确启用的 unsigned reasoning 原文均可保真恢复。24 小时不活动 TTL、全局 2048 条记录上限、每次捕获 256 KiB 上限；到期逻辑拒绝，写入时清理过期记录。相同历史不同 opaque 值隔离，存储事务原子验证及续期，不能通过覆盖解除冲突。普通请求不启用此能力。无 Store 的嵌入式 Handler 仍使用有界内存缓存。

压缩：只允许客户端显式声明纯文本检查点（X-Aih-Chat-Continuity-Checkpoint: 1）；必须携带原 continuity scope，建议新的随机 scope。含旧 reasoning、tool_use、tool_result 的历史不得声明为纯文本检查点。完整压缩成单条用户/系统摘要的历史原本即可建立新上下文；保留普通 assistant 文本时可使用此检查点，新回合可继续持久化并跨重启恢复。尚未验证各厂商客户端自动压缩时的真实历史形态，尤其保留旧工具后缀的压缩不能自动重放旧签名。

无签名：AIH_CHAT_CONTINUITY=deepseek-unsigned（四个 CodeBuddy 家族入口）或 X-Aih-Chat-Continuity-Mode: deepseek-unsigned 加原随机 scope。必须严格钉选账号，并由上游适配器检查实际非 Anthropic/Claude 官方端点及 DeepSeek effective model；模式与 signed scope 隔离。对明确兼容模式实际收到的无签名 thinking，保留原文为 Canonical reasoning summary，再按 thinking block 回放，绝不伪造 signature。默认模式仍严格拒绝不完整 reasoning 历史。DeepSeek 官方文档要求完整回传 thinking 和 tool-use 历史：https://api-docs.deepseek.com/guides/anthropic_api/ 。#25 的实际供应商无签名行为尚未独立证明；明确的兼容模式不能当作实际供应商合同已验收。

### 7.1 真实隔离 Gateway 回归

| 场景 | 非流式 | SSE |
|---|---|---|
| signed 回放，每次工具结果前重启真实进程 | 200/200/200 | 200/200/200 |
| 显式纯文本压缩检查点，随后跨重启两次工具回合 | 200/200/200 | 200/200/200 |
| 显式 unsigned DeepSeek 模式，跨重启两次工具回合 | 200/200/200 | 200/200/200 |
| 删除 reasoning、换 scope | 400，无上游调用 | 400，无上游调用 |
| 用检查点重新声明含旧工具的历史 | 400，无上游调用 | 400，无上游调用 |
| 严格 pin 不存在 | 503，无回落 | 503，无回落 |

证据：thinking-durable-10bb8927、thinking-durable-checkpoint-eeb82d5e、thinking-durable-unsigned-f6448208。最终再次编译后 signed 重启回归 thinking-durable-858a3bfa 通过。每组四次真实 Gateway 进程重启；数据库检查确认 ciphertext 未包含本地 fixture thinking/opaque 原文字节。使用确定性本机 HTTP fixture，非真实供应商推理。

### 7.2 原生客户端无签名模式回归

真实 CLI、实际 MCP、隔离 Gateway；每个三次请求、两次工具调用、精确 Reply + ACK、native success、退出 0。发送者 source → worker；原始账本 UTC 如下：

| 客户端 | 发送原文 | 发送 ID | 发送 UTC | ACK UTC | 回复 ID | 回复 UTC | 回复原文 |
|---|---|---|---|---|---|---|---|
| CodeBuddy | LOCAL-NATIVE-TASK | 88802b70-c191-45fb-b20f-69bca096e530 | 2026-11-29T11:03:42.067Z | 2026-11-29T11:03:44.065Z | 1edb966e-7a1f-4514-96eb-aad24959771c | 2026-11-29T11:03:44.064Z | LOCAL-NATIVE-REPLY-c075fab1fd7f4c0bb737927523dd913a |
| CodeBuddy CN | LOCAL-NATIVE-TASK | 26d99702-dd66-4714-b4e7-8b01adf4afa0 | 2026-11-29T11:03:46.691Z | 2026-11-29T11:03:49.048Z | e6f2c5de-edbb-4ba9-bf7d-d36b798fc2ec | 2026-11-29T11:03:49.047Z | LOCAL-NATIVE-REPLY-7436c3067c3a46a1a9348ca5a676e288 |
| WorkBuddy | LOCAL-NATIVE-TASK | 60f2c6e5-73e1-4f18-8ecd-0ba214106e43 | 2026-11-29T11:03:52.061Z | 2026-11-29T11:03:58.141Z | 0ca28bc4-1827-4d69-b710-ee994ac9335e | 2026-11-29T11:03:58.140Z | LOCAL-NATIVE-REPLY-f01bb01deabc4e9583a9a1853d50b7e3 |
| WorkBuddy CN | LOCAL-NATIVE-TASK | e29955d4-d255-44de-adca-df859d5673a6 | 2026-11-29T11:04:04.023Z | 2026-11-29T11:04:07.529Z | 1af07fc3-cab1-4cfa-b7ce-0e6a28d5f39e | 2026-11-29T11:04:07.527Z | LOCAL-NATIVE-REPLY-ccec4d8ead2b417e9b5ec85f08cbaa1d |

CLI/Server 实际构建、相关包 Vet 和 git diff --check 通过。独立真实 #25 验收任务 pm-70b5963e190c472cb0acc2f3056d195d 已由 native Claude 接收，交付时尚未收到结论；依据 AGENTS.md 采用自审降级路径。未改共享生产 Gateway，未声称真实 #25 或所有自动历史压缩已完成。证据保留在 .test-artifacts/collab-account25。

## 8. 独立真实上游验收及原生会话恢复

独立 Claude Agent 回执 pm-70b5963e190c472cb0acc2f3056d195d 已返回。指定 Claude #25 / deepseek-v4.1-flash 的真实上游（非 AIH Gateway）6/6 次 thinking-on 工具请求 HTTP 200；存在 signature_delta 但 signature 长度 0；删除签名字段和保留空签名字段的回传均 6/6 HTTP 200。实际工具 echo(text=hello)，工具结果 hello；最终回复确认工具收到并返回 hello。未保存密钥或原生不透明签名。证据：independent-unsigned-review.md、matrix-evidence.json、stream-evidence.json、signature-shape.json。真实上游合同已确认；新版 Gateway 实际 #25 回归委派 pm-2247a14c9c31d1aa1f0b49f4c0851b14 已接收，交付时未返回。

### 8.1 实际代码缺陷与修复

此前每次 CLI 启动都会生成新 continuity scope，导致 --resume 无法读取原历史。现在支持显式 AIH_CHAT_CONTINUITY_SCOPE（32 位随机十六进制；每个原生会话单独生成、保存并在恢复时复用；不是认证凭据）。未设置时仍随机生成，未启用 continuity 或非法 scope 时拒绝。CLI 启动与恢复必须使用同一账号、模型、会话 ID、scope 及模式。Gateway 持久化仍受不活动 TTL/容量限制。

WorkBuddy / CN 的真实 --resume 会额外附带 assistant agent、usage、rawUsage，原 decoder 拒绝未知字段，导致 400 invalid_request messages[2]；实际历史仍含 reasoning 和完整工具调用。修复仅允许已观测的 assistant 元数据，usage/rawUsage 只接受有界 JSON object（每项最大 16 KiB），不进入 Canonical、计费、路由或上游；其他未知字段仍严格拒绝。隔离请求观察器只记录结构、长度和摘要，不保存客户端认证值。

### 8.2 原生 CLI + Gateway 双进程重启回归

本机确定性无签名 Anthropic fixture 增加实际 #25 同形的空 signature_delta。每个真实原生客户端首次完成两次 MCP 工具调用，随后 CLI 退出并重启隔离 Gateway，再以原 Session ID 及 scope --resume；恢复后最终输出 LOCAL-FINAL-OK，原生 success，退出 0，session ID 完全匹配。每项 Claude fixture 请求 4 次、Codex 0 次。WorkBuddy 两版修复前 400/无新增上游，修复后通过。以下为成功首次回合的真实 MCP 账本，不把后续确定性 fixture 文本称为真实模型回复。

| 客户端 | 发送原文 | 发送 ID | 发送 UTC | ACK UTC | 回复 ID | 回复 UTC | 回复原文 |
|---|---|---|---|---|---|---|---|
| CodeBuddy | LOCAL-NATIVE-TASK | 674bf706-1611-46cd-96c0-a63228b7a9c9 | 2026-11-29T11:24:48.100Z | 2026-11-29T11:24:50.275Z | d1b6c5d7-f75e-4bf0-8ce8-7817b2bff1d7 | 2026-11-29T11:24:50.273Z | LOCAL-NATIVE-REPLY-88c9b329b1c8410f9c7538298e17ac4f |
| CodeBuddy CN | LOCAL-NATIVE-TASK | 9f9cf03b-ab32-4cc4-ad13-65d35a6a023f | 2026-11-29T11:26:41.239Z | 2026-11-29T11:26:44.112Z | c4d9cebd-73a3-47f1-8e03-22d95768e7d0 | 2026-11-29T11:26:44.111Z | LOCAL-NATIVE-REPLY-fa12ea2b2e7445e6a431e223a000a0d8 |
| WorkBuddy | LOCAL-NATIVE-TASK | be683653-8342-4dba-b47f-695ab894e9ba | 2026-11-29T11:30:32.814Z | 2026-11-29T11:30:34.551Z | 0615a122-f75c-4e92-ba50-f51e268267d8 | 2026-11-29T11:30:34.550Z | LOCAL-NATIVE-REPLY-191d2fdef0044703805009062919fbad |
| WorkBuddy CN | LOCAL-NATIVE-TASK | cdd57d8b-599f-4d37-9152-84dfad7767ed | 2026-11-29T11:30:51.449Z | 2026-11-29T11:30:52.985Z | 7e07e378-375c-497d-b89d-c19f4d2a9474 | 2026-11-29T11:30:52.984Z | LOCAL-NATIVE-REPLY-b2d8b20ce66d46968e4a0b374910cd35 |

证据目录如上四个运行名；失败对照 thinking-native-resume-88eff224、thinking-native-resume-6bc76e45；结构诊断 thinking-native-resume-diagnostic-51d0a38a。真实 CodeBuddy 空签名事件回归 thinking-native-empty-delta-fc69d7c3。

### 8.3 原生压缩验证

CodeBuddy --resume 后执行 /compact，实际产生 system compact_boundary（退出 0），之后同一会话重新启动，新的历史为 user 文本块，不需要为旧签名改变历史校验；两个工具回合及最终 success（thinking-native-manual-compact-cda59b71）。高用量探针 --autocompact 100k：两次单回合未观测明确压缩；最终回合 120000 input tokens 后再 --resume，实际历史缩短为 user 文本并成功继续，但没有 compact_boundary 事件（thinking-native-auto-resume-656746b5），仅证明重组后恢复，不认定自动压缩终态通过。

本轮 CLI/Server 实际编译、相关包 Vet 与 git diff --check 通过；采用自审降级路径，无独立代码审查结论。未部署共享生产 Gateway。独立真实 #25 Gateway 验收与各客户端自动压缩事件仍需核验；原生客户端隔离 fixture 不计真实模型推理。

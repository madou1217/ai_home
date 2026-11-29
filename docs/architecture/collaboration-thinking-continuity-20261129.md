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

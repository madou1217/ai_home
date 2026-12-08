# 2026-12-08 R07 Multi-Agent / Multi-Harness 通用基础设施闭环验收

- **需求归属：** `R07`（Multi-Agent / Multi-Harness 通用，不绑定 AGY）
- **关联实施子项：** `F01`、`F02`（R03 已闭环）、`F03`、`F04`、`F05`、`F06`、`F07`、`F08`、`F09`
- **代码提交：** [`af5d58465`](https://github.com/madou1217/ai_home/commit/af5d58465eaf548fa1004404bf3660c7994685da)（基于 `01f91e620` + 本轮 5 项真机生产修复）
- **产物摘要（`CGO_ENABLED=0 -trimpath -ldflags="-s -w"`）：**
  - `aih-darwin-arm64`：`61ec88919822073636b2b2cb5171783e8ac0e1bed0e0e16baad59770a2adbad9`
  - `aih-linux-arm64`：`e8fee30a770ff8b90ce5b35c3c91d6248194027ce1d5078344b23e109d6463a8`
  - `aih-linux-amd64`：`1f35cd8cf9e493689f4be9ab32621e4cdaa65339df60fdf1c3163faaf63ffa97`
  - `aih-server-darwin-arm64`：`f40b3a5231f82420f9f7ec733d5e00652127c2791f5aabe3546a5883f0af44f2`
  - `aih-server-linux-amd64`：`6a69a825e5350f6bee4ffb31dba2e7d597914d114f2702a0463a75bf464fb56e`
- **结论：** **`R07` 推进至「已通过（限定范围）」**；`F01`、`F03`、`F04`、`F05`、`F06`、`F07`、`F08`、`F09` 推进至 **「闭环（限定范围）」**。两套跨机与实机全量验收 **10/10 PASS**（Suite 1 `5/5`，Suite 2 `5/5`），3 端无残留。

## 1. 本轮真机暴露并修复的 5 处生产缺陷

| # | 文件 | 现象与根因 | 修复内容 |
|---|---|---|---|
| 1 | `internal/runtime/remoteworkspace/pi_linux.go` | Pi 1.4.0 将 `--tools` 作为硬白名单同时过滤内建工具与扩展注册工具，传 `--tools read,edit,write` 导致 `pi-native.ts` 注册的 `bash` 覆盖工具被过滤，启动即报 `invalid native Pi readiness receipt` | 改为 `--tools read,edit,write,bash`（`pi-native.ts` 仍在 `session_start` 写 ready nonce 前与每轮 `before_agent_start` 强校验 `shell.sourceInfo.source !== "builtin"`），并将 WAN 零 TTL FUSE 启动超时由 `30s` 提至 `90s` |
| 2 | `internal/runtime/remoteworkspace/pi_session_state_linux.go` | Ubuntu/Debian 默认 UPG `umask 0002` 下 Pi 新建 JSONL 权限为 `0664`（含同组写位 `0020`），在 `f.Chmod(0600)` 前被 `Perm()&0022 != 0` 拒绝，导致所有 Ubuntu 机器首轮即报 `unsafe or oversized Pi transcript` | 首轮新建文件在已校验的 `0700` 私有目录内仅对 `Gid == egid` 放行 `0020` 并立即收紧为 `0600`；仍严格拒绝全局可写（`0002`）、异组可写及已提交回合（`Turns > 0`）任何非 `0600` 权限 |
| 3 | `internal/runtime/remoteworkspace/dsh_session_state_linux.go` | `dshRuntimeDigest` 仅在 `<dsh>/node_modules/@deepseek-ai/*` 查找受审组件，无法识别标准 `npm install --prefix` 扁平提升（hoisted）到父 `node_modules/@deepseek-ai/*` 的安装布局 | 按 Node 解析优先级先查嵌套目录，未命中时仅当包位于 `.../node_modules/@deepseek-ai/dsh` 才回退父 `node_modules`，保持全部常规文件、非软链、属主、权限与大小检查不变 |
| 4 | `internal/runtime/remoteworkspace/dsh_linux.go` | `@deepseek-ai/dsh` `0.2.1-rc.5` 的 `session/list` 刻意排除当前活跃会话（仅列已关闭可恢复会话），新建持久化会话后立即调用 `verifyListedSession` 必然返回 `exact persisted ACP session not found for workspace` | `RequireSessionList` 仅在 `--dsh-resume`（调用 `session/resume` 之前）启用，`RequireSessionClose` 仍对新建与恢复双生效；同时显式设置 ACP `Handshake: 120s` 与 `boot` `120s` |
| 5 | `internal/transport/http/openaichatcompletionsapi/thinking_continuity.go` & `handler.go` | SSE 流式模式下 `c.finalize()` 在 `sink(ResponseCompletedEvent)` 写出 `data: [DONE]` 之后运行且复用 `request.Context()`；客户端读到 `[DONE]` 立即断连或发第 2 轮时会取消 SQLite 写入或与 `lookup` 竞态，导致 `thinking_continuity` 落库偶发丢失（`rows=0`） | 在 `ResponseCompletedEvent` 写往客户端前先执行 `c.observe` 与 `c.finalize()`，并使用 `context.WithTimeout(context.WithoutCancel(request.Context()), 5s)` 保证 `[DONE]` 到达客户端前密文记录已持久落盘 |

## 2. 跨机与实机验证证据

### Suite 1：AWS ARM64 `Pi 1.4.0` + `DSH 0.2.1-rc.5` 共用同一 Mac mini M4 APFS 项目（5/5 PASS）

- **设备：** Mac mini M4（macOS ARM64，APFS 权威项目 + 隔离 `aih-server-darwin-arm64` + 内存回环 Gateway 转发器）↔ AWS Ubuntu ARM64（`16.178.55.97`，`/dev/fuse`，SSH 反向转发，真实 `Pi 1.4.0` 与 `DSH 0.2.1-rc.5`）
- **模型与账号：** `claude` #25（`acct_2201899337de7bbcdd9e`，`deepseek-v4.1-flash`，`deepseek-unsigned`）；全程 **20/20** 次上游调用 HTTP `200`（`non_200=[]`），无真实凭据离开 Mac。
- **回执：** `.test-artifacts/r01-r18-r07-multi-harness/suite1_aws_pi_dsh_mac_apfs.json`（`run_id=r07-s1-1796741310-92eedf`）

| 场景 | 结果 | 关键实测指标 |
|---|---|---|
| `PI.1` AWS `Pi 1.4.0` 原生 `/dev/fuse` 改写 + Mac 执行审批 | **PASS**（72.64s） | 读取 Mac 独占 `spec_pi.txt`，改写 `app.py` 输出 `PI_1=PI1-D9B7832D`，经 `pi-native.ts` + 人工 `APPROVE` 在 Mac 执行 `python3 app.py && uname -sm` 返回 `Darwin arm64`；`/exit` `rc=0`、`still_mounted=False`、`watchFailures=0`、`verifiedReadFailures=0`、`lookupBatchFailures=0`；检查点 `Turns=1, Dirty=False, MessageCount=10, digest_match=True`（11,016 B） |
| `PI.2` Mac Server 真实重启 + 全新 AWS Pi `--pi-resume` | **PASS**（61.02s） | Mac 隔离 `aih-server` 重启（PID `16409` → `17139`，同 `ws_id=wc-3c93d6a6719d7c18c8`）并新建 Mac 独占 `pi_turn2.txt`；全新 AWS Pi 进程 `--pi-resume` 不重读 `spec_pi.txt` 即回忆 `PI1-D9B7832D` 并合并 `PI2-7973EF72`，人工 `APPROVE` 验证 `Darwin arm64`；`Turns=2, Dirty=False, MessageCount=18, digest_match=True`（15,593 B），`watchFailures=0` |
| `DSH.1` AWS `DSH 0.2.1-rc.5` ACP 接入同一 Mac APFS 项目 | **PASS**（84.88s） | 接入已被 Pi 改写的同一 Mac 项目，经 `dsh-native.mjs`（`aih_replace_file` + `aih_run_command`）保留 `PI_1`/`PI_2` 并追加 `DSH_1=DSH1-4CA38983`，人工 `APPROVE` 执行输出 `Darwin arm64`；`/exit` `rc=0`、`still_mounted=False`、`watchFailures=0`；检查点 `Turns=1, Dirty=False, SessionID=0edfa6c0-9417-4262-8528-3b7ac8b6d4a2, PackageVersion=0.2.1-rc.5` |
| `DSH.2` 全新 AWS DSH `--dsh-resume` + 人工 `DENY` 拦截 | **PASS**（132.43s） | `--dsh-resume` 经 `session/list` + `session/resume` 精确复接同一 ACP 会话 `0edfa6c0-9417-4262-8528-3b7ac8b6d4a2`，回忆 `DSH1-4CA38983` 并合并 `dsh_turn2.txt`（`DSH2-30D837CB`），更新 `app.py` 输出全部 4 个令牌；`python3 app.py && uname -sm` 人工 `APPROVE` 通过，`touch denied_dsh.txt` 人工 `DENY` 拦截（`denied_absent=True`）；`Turns=2, Dirty=False, watchFailures=0` |
| `S1.cleanup_zero_leftovers` | **PASS** | `aws_dir_absent=True, aws_mounts_left=0, mac_dir_left=0` |

> 结合 R03 已闭环的 AWS `AGY 1.5.20` + AWS `Codex 0.174.0`（同 Mac APFS 项目接力产出 3 个 Darwin ARM64 Mach-O），以及 12-07 的 `OpenCode 2.4.2`、`Gemini CLI 0.72.0`、`CodeBuddy` 国内外版回执，同一非 Mirror 底座现已由 **AGY / Codex / Pi / DSH** 四款原生 Linux FUSE 适配器完成跨物理机 Mac APFS 开发闭环。

### Suite 2：多 Provider 真实 BYOK、`SIGKILL` Thinking 连续性、5-Harness 协作与跨机 Ubuntu `canonical-bridge`、无头 Chrome WebUI 审计（5/5 PASS）

- **设备：** Mac mini M4（隔离 `aih-server-darwin-arm64` + 真实 Chrome 无头浏览器 + 本地 `Claude Code 2.1.337` / `Pi 1.4.0`）↔ 实体 Ubuntu Desktop x86_64（`MacBookPro12,1`，隔离 `aih-server-linux-amd64`）
- **回执与截图：** `.test-artifacts/r01-r18-r07-multi-harness/suite2_collab_thinking_webui.json`（`run_id=r07-s2-1796743075-8857c1`）、`.test-artifacts/r01-r18-r07-multi-harness/webui_collab_topology.png`

| 场景 | 结果 | 关键实测指标 |
|---|---|---|
| `F06.1` 多 Provider / 多协议 / 多 Harness 真实 BYOK 推理 | **PASS**（5/5 子项） | ① Gateway OpenAI 协议 `claude` #25 `deepseek-v4.1-flash`（`200`、`CLD-4AE208BA`）；② Gateway OpenAI 协议 `codebuddycn` #1 `glm-5.3-flash`（`200`、`CBCN-11450E64`）；③ Gateway Anthropic `/v1/messages` 协议（`200`、`ANT-20FCDFFD`）；④ 真实 `Claude Code 2.1.337 --print` 经临时令牌代理调用 `Read` 工具读出 Mac 哨兵 `CC-CANARY-AA259873`（`rc=0`, `proxy_200=2`）；⑤ 真实 `Pi 1.4.0 --print` 绑定 `codebuddycn` `glm-5.3-flash` 读出 Mac 哨兵 `PI-GLM-CA808DBC`（`rc=0`, `proxy_200=2`） |
| `F07.1` 隔离 Gateway `SIGKILL` 跨崩 Thinking 连续性 + Fail-Closed | **PASS** | 隔离 `aih-server`（PID `28057`）在工具回合 Turn 1 输出 `reasoning_len=142` + `tool_calls=1` 且在 `[DONE]` 到达前落库 `thinking_continuity`（`rows=1`）；随后真实 `SIGKILL` 进程并重启新实例（PID `28257`），Turn 2 回传工具结果 HTTP `200` 准确复述 `VAULT-96BD5D4BDE` 且落库 `rows=2`；3 项负例（非法 scope / 缺 `X-Account-Ref` 固定绑定 / `X-AIH-Chat-Reasoning: none` 冲突）全部 fail-closed 返回 HTTP `400` |
| `F05.1` 5-Harness 协作室 + 防伪造 + 跨机 Ubuntu `canonical-bridge` 断链幂等 | **PASS** | `r07-multi-harness-room` 注册 `pi`/`dsh`/`claude`/`codex`/`codebuddy` 5 个 Harness；`watch-pi` 与 `watch-dsh` 持有 2 条在线原生租约；非绑定 `aih collab mcp` 冒充原生绑定成员被 fail-closed 拒绝（`native-bound membership requires the active harness endpoint`）；`mcp-live` 重复 `request_id` 幂等返回同一 `msg_id`（`2f13d64f-...`）且 `collab_reply_ack` 原子回执成功；Mac `aih collab canonical-bridge` 投递至实体 Ubuntu Desktop 隔离 `aih-server` 会话 `session-f4c0e2d8-...` 首投 `duplicate=false`（`queue-f30c5ba2-...`），刻意切断 SSH 隧道后 fail-closed 报错（`rc=1`）不提前 ACK，恢复隧道重投返回 `duplicate=true`（同 `queueId` 与 `commandId`），Ubuntu 快照仅 1 条队列项 |
| `F09.1` WebUI `[协作拓扑]` 管理 API + 无头 Chrome 视觉审计 | **PASS** | `/rooms`、`/topology`（5 节点、5 边）、`/messages`（5 条）、`POST /ack`（操作员确认 `#6`）全返回 HTTP `200`；真实无头 Chrome 访问 `/ui/projects/office` 切换至 `协作拓扑`，5 成员、2 条在线原生租约倒计时、5 条边与 ACK 延迟、5 条邮箱账本均完整渲染；视觉约束零违规（`alertCount=0`、`thickLeftBarCount=0`、`runtime_exceptions=0`、`collab_network_failures=0`；无账号隔离 Server 上无关的 `/v0/webui/global-sessions` 返回 `503` 如实记录） |
| `S2.cleanup_zero_leftovers` | **PASS** | `mac_dir_absent=True, ubuntu_dir_absent=True`（且最终 3 端清理确认 `MAC_DIRS=0 AWS_DIRS=0 AWS_MOUNTS=0 UBUNTU_DIRS=0`） |

## 3. 代码质量检查

- `GOOS=darwin GOARCH=arm64 go vet` / `GOOS=linux GOARCH=amd64 go vet` / `GOOS=windows GOARCH=amd64 go vet`：均通过，0 告警。
- `go test -count=1 -race ./internal/runtime/remoteworkspace/... ./internal/transport/http/openaichatcompletionsapi/... ./internal/runtime/collaboration/... ./internal/transport/http/webuicollaborationapi/... ./internal/adapters/agy/acpclient/...`：通过。
- `go run ./cmd/provider-manifest --check` 与 `go run ./cmd/provider-lint`：通过（`provider directory lint: ok`）。

## 4. 诚实限定范围与剩余边界

1. **网络与部署口径：** 本轮在隔离 `aih-server` + SSH 转发下验证，不包含公网原生 P2P（受 B06 协调器入站限制）或生产常驻切换（归属 R18）。
2. **已实测 Harness 与长尾边界：** 本轮及既有 12-07/12-08 证据已覆盖 4 款跨机原生 Linux `/dev/fuse` 适配器（`AGY 1.5.20`、`Codex 0.174.0`、`Pi 1.4.0`、`DSH 0.2.1-rc.5`）、本地实机 `Claude Code 2.1.337`、`OpenCode 2.4.2`、`Gemini CLI 0.72.0`、`CodeBuddy`（国内外版）及 5-Harness 协作室；其余目录长尾 Harness（`Kiro`、`Qoder`、`Grok`、`Cline`、`ZCode`、`Kimi`）的跨机原生工具长闭环不在本轮“已通过”宣称内。
3. **Thinking 连续性边界：** 本轮实测的是显式绑定账号的 `deepseek-unsigned` 无签名连续性（跨 `SIGKILL` 持久恢复与 3 项 fail-closed 400）；依赖上游签名块的原生 Anthropic signed thinking 取决于对应上游账号开放签名能力，不能跨 Provider 伪造或混用。
4. **物理掉电与 24/48h 长跑：** 归属 `R17` 与 `E06`（全 Harness 崩溃/升级 Hook 矩阵）。

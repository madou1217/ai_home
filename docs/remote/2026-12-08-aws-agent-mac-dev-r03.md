# 2026-12-08 R03 AWS Agent 直接开发 Mac 项目（非 Mirror）闭环验收

- **对应原始需求：** `R03`（AWS Agent 直接开发 Mac 项目，不做 Mirror）· 关联子项：`D01`、`F02`（同步扩展 `F03` 跨 Harness 同项目接力实证）
- **结论：** `R03` 推进至 **`已通过（限定范围）`**，`D01` 与 `F02` 推进至 **`闭环（限定范围）`**
- **证据目录：** `.test-artifacts/r01-r18-r03-aws-mac-dev/`（`suite1_nonmirror_git_watch_results.json`、`suite2_aws_multi_agent_mac_dev_results.json`、`agy_session_transcript.txt`、`codex_turn1_transcript.txt`、`codex_turn2_resume_transcript.txt`）

## 1. 本轮实测暴露并修复的 3 处生产缺陷

在 Mac mini M4（APFS 权威项目目录）↔ AWS Ubuntu 26.04 ARM64（Linux 7.0 `/dev/fuse` + 真实 `AGY 1.5.20` / `Codex 0.174.0` 账号模型推理）跨洋真实开发联调中，捕获并修复了 3 处真实生产缺陷：

1. **托管 Hook 卸载删除空父目录时的陈旧元数据冲突（[`internal/runtime/remoteworkspace/hook_lifecycle_linux.go`](../../internal/runtime/remoteworkspace/hook_lifecycle_linux.go)）：**
   - `ManagedHook.cleanupLocked` 在 unlink `.agents/hooks.json` 后，将 unlink 之前获取的旧父目录元数据直接传给 `tryRemoveEmptyParentLocked` 执行 `MutationRmdir`。APFS / ext4 / NTFS 在删除子文件后必然更新父目录 `mtime`，导致 `MutationRmdir` 稳定触发 `version_conflict`，不仅残留空 `.agents/` 目录，还触发 `WriteConflictTracker` 误隔离。
   - **修复：** 在 `tryRemoveEmptyParentLocked` 确认目录为空后，重新 `lookup` 获取最新 `freshParent` 元数据并校验 `freshParent.Kind == "directory" && freshParent.Identity == r.ParentIdentity` 后再提交 `MutationRmdir`。实测退出后 `hook_cleaned=True`、`conflicts=0`。
2. **跨洋零 TTL FUSE 场景下原生 ACP 握手默认超时过紧（[`internal/runtime/remoteworkspace/session_linux.go`](../../internal/runtime/remoteworkspace/session_linux.go)）：**
   - `startACPOnWorkspace` 原默认 `Handshake` 超时为 `120s`，在约 300ms 悉尼 RTT 零 TTL `/dev/fuse` 挂载的 Git 仓库上，`AGY 1.5.20` 启动 `session/new` 时会串行探测 `.git` 与工作区配置，易在 120s 处被中断。
   - **修复：** 仅对原生远端工作区将默认 `Handshake` 预算提高至 `300s`（仍尊重显式传入预算，不影响普通本地 ACP 会话）。实测 `AGY 1.5.20` 稳定完成握手与真实编码。
3. **单次 RPC 取消意外撕毁共享复用 Connector WebSocket（[`internal/runtime/workspaceconnector/hub.go`](../../internal/runtime/workspaceconnector/hub.go)）：**
   - `Connection.Send(ctx, message)` 此前直接用单次 HTTP RPC 调用方的 `ctx` 派生 `writeCtx` 传入 `coder/websocket` 的 `ws.Write`。在 `coder/websocket` 中，任意 `Write` 上下文取消都会强制关闭底层 WebSocket。当用户 `/exit` 退出原生工作区、`NativeWorkspace.Close()` 取消 `lifetime` 并打断后台在途 `watch`/`renew` HTTP 请求时，可能竞态触发 `connection.Close("write_failed")`，导致紧随其后的 `MountLeaseClose` 返回 `connector_disconnected: connector write failed`（退出码 `1`）。
   - **修复：** 在 `Connection.Send` 加锁前后双重检查连接关闭状态与 `ctx.Err()`（若调用方在写帧前已取消则安全返回未派发/取消错误而不触碰共享 socket）；实际写帧改用独立于单次调用方 `ctx` 的 `context.WithTimeout(context.Background(), connectorWriteWait)`。复验后 `AGY` `/exit` 退出码稳定 `rc=0`，`watchFailures=0`，`still_mounted=False`。

## 2. AWS Agent 非 Mirror 开发 Mac 项目架构与数据流

```mermaid
flowchart LR
  subgraph AWS["AWS Ubuntu ARM64 (Agent + 登记模型账号，零项目副本)"]
    A1["AGY 1.5.20 (ACP + .agents/hooks.json)"]
    A2["Codex 0.174.0 (App Server + 持久 checkpoint)"]
    FUSE["/dev/fuse (fuse.aih-remotefs，零 TTL 挂载)"]
    BRIDGE["aih-remote-command / AuthorityTerminalHost"]
    A1 -->|"原生文件读写"| FUSE
    A2 -->|"read_file / replace_file"| FUSE
    A1 -->|"托管 Hook 拦截壳命令"| BRIDGE
    A2 -->|"run_command"| BRIDGE
  end

  subgraph MAC["Mac mini M4 (APFS 唯一权威源码盘 + Apple 工具链)"]
    SRV["aih-server (Workspace Hub + 审批门禁)"]
    CONN["Mac Native Workspace Connector (APFS + RemoteWatch + WriteConflictTracker + SQLite permission_broker.db)"]
    PROJ["~/macforge (权威 Git 项目 + Apple cc/make -> Darwin arm64 Mach-O)"]
    SRV <-->|"复用 WebSocket"| CONN
    CONN -->|"RemoteFS / RemoteExec / RemoteWatch"| PROJ
  end

  FUSE <-->|"SSH 反向转发 / HTTP RPC"| SRV
  BRIDGE -->|"逐次人工 APPROVE / DENY"| SRV
```

## 3. 跨物理机真实端到端验收结果

所有实测均基于本轮源码在 Mac mini M4（`darwin/arm64`，APFS）与 AWS Ubuntu 26.04 ARM64（`Linux 7.0`，`/dev/fuse`）间经 SSH 转发连接隔离 `aih-server`（`AIH_ENABLE_NATIVE_WORKSPACE=1`）真实执行；Mac 权威目录为唯一磁盘副本，AWS 无任何项目镜像或复制目录。结束后两端临时目录、FUSE 挂载与测试进程均验证归零（`LOCAL_DIRS=0 LOCAL_PROCS=0`、`AWS_CLEAN: DIRS=0 MOUNTS=0 ZERO_R03_PROCS`）。

### 3.1 Suite 1：非 Mirror 数据面、真实 FUSE Git、Watch 归因/冲突隔离与 Server `SIGKILL` 恢复

回执：`.test-artifacts/r01-r18-r03-aws-mac-dev/suite1_nonmirror_git_watch_results.json`

| 编号 | 验收项 | 结论 | 关键实证 |
|---|---|---|---|
| `R03.1` | 非 Mirror `/dev/fuse` 挂载与 Mac 独占哨兵 SHA-256 | **PASS** | `/proc/mounts` 确认为 `fuse.aih-remotefs`；AWS 无本地副本，直读 Mac 独占哨兵与 SHA-256 逐字节一致 |
| `R03.2` | 双向变更实时可见与写源归因 | **PASS** | Mac→AWS 与 AWS→Mac 文件改写实时可见（`mac_to_aws=True`、`aws_to_mac=True`），写回事件归因 `aih_remotefs`，`conflicts=0` |
| `R03.3` | 外部并发覆写冲突保护与单路径隔离 | **PASS** | Mac 端外部修改被追踪文件后，AWS 句柄写入返回 `ERRNO=11 (EAGAIN)` 并保全 `EXT_STOMP` 磁盘内容；`WriteConflictTracker` 仅隔离单路径 `['tracked.txt']` 且可通过管理 API 显式清除至 `0` |
| `R03.4` | 经 AWS `/dev/fuse` 直接执行 Git 提交 + Mac `git fsck` | **PASS** | 挂载点直跑 `git add`（`68.3s`）与 `git commit --no-status`（`295.7s`，符合 ~300ms 悉尼零 TTL FUSE 往返特征），两端 `HEAD=889ca06d24e7` 一致，Mac 端 `git fsck --full --strict` 退出码 `0` |
| `R03.5` | 会话中途 Mac `aih-server` `SIGKILL` 后同 FD 续写零重复 | **PASS** | Mac 端 `aih-server` 被 `SIGKILL`（PID `75832`→`78815`）重启后，Connector 自动以原 `connectorId` 重连，AWS 侧同一未关闭读写 FD 继续写入并回读，Mac 磁盘字节完全一致、无重复写入 |
| `R03.6` | 卸载后租约退休与 Watch 统计核对 | **实证说明** | 正常卸载（`still_mounted=False`），`verifiedReadFailures=0`、`lookupBatchFailures=0`、`watchEvents=71`、`watchInvalidations=163`、`watchResets=5`；其中 `watchFailures=14` 系 `R03.5` 刻意 `SIGKILL` 停服约 21 秒期间 `watchLoop` 按 1.5s 间隔轮询失败并自动恢复的预期遥测（脚本断言原要求 `==0` 标为 false，已如实保留原始回执不篡改） |
| `R03.7` | AWS 清理零残留 | **PASS** | `DIRS=0 PROCS=0` |

### 3.2 Suite 2：真实 AWS 多 Harness（`AGY 1.5.20` + `Codex 0.174.0`）同 Mac 项目接力开发与重启续接（**6/6 PASS**）

回执：`.test-artifacts/r01-r18-r03-aws-mac-dev/suite2_aws_multi_agent_mac_dev_results.json`

测试项目为 Mac APFS 上的真实 C 语言工程 `macforge`（`Makefile`、`calc.h`、`calc.c`、`main.c`、`secret_spec.txt`），由 AWS 上两个不同 Harness 依次接力开发，并在 Mac 本地独立执行编译产物验证与 `file` 架构校验：

| 编号 | 验收项 | 结论 | 关键实证 |
|---|---|---|---|
| `AGY.1` | AWS `AGY 1.5.20` 非 Mirror 挂载与修复后干净退出 | **PASS** | 真实挂载 `fuse.aih-remotefs`（`/tmp/aih-r03-s2-fuse-5c4aa385`），`/exit` 退出码 **`rc=0`**，`still_mounted=False`，`watchEvents=14`、`watchInvalidations=18`、`watchDeleteNotifications=1`、`watchFailures=0` |
| `AGY.2` | `AGY`（`acct_0ea957d4866d74953fcd`，`gemini-4-neon-low`）直改 Mac 源码并经 Mac 工具链编译出真实 Darwin ARM64 Mach-O | **PASS** | `AGY` 通过原生文件工具读取 Mac 独占 `secret_spec.txt` 并改写 `calc.h`/`calc.c`/`main.c`，通过托管 `.agents/hooks.json` + `aih-remote-command` 经人工二次确认（Harness + Authority 审批，`approvals=2`）在 Mac 权威端执行 `make build && ./macforge && uname -sm`；输出 `Darwin arm64`，Mac 独立校验产物 `Mach-O 64-bit executable arm64`、执行输出 `AGY-CANARY-0A66B13D7F mul_add=47`（SHA-256 前缀 `d8d451b75824bd96`） |
| `AGY.3` | 人工 `DENY` 阻断、Hook 干净退休、零误冲突与 SQLite Broker 审计 | **PASS** | 第 2 轮要求执行 `touch denied_marker.txt` 被人工 **`DENY`** 阻断（`denials=1`、`denied_absent=True`）；退出后 `.agents/hooks.json` 与空目录 `.agents/` 完整卸载（`hook_cleaned=True`）；`WriteConflictTracker` 零误冲突（`conflicts=0`）；Mac 持久化 `permission_broker.db` 落盘不可变审计记录 `broker_audit=3` |
| `CODEX.1` | 同一 Mac 项目交由 AWS `Codex 0.174.0`（`acct_f543b2bf61e6241b1f72`，`gpt-6.2-sol`）接力开发并落盘干净检查点 | **PASS** | `rc=0`、`still_mounted=False`、`watchFailures=0`；Codex 读取 Mac 独占 `turn1_task.txt` 并为 `main.c` 新增 `--tag` 参数，经审批在 Mac 编译生成第 2 个 Darwin ARM64 Mach-O（SHA-256 `f73fb1c905c7e7f1`），Mac 执行 `./macforge --tag` 输出 `AGY-CANARY-0A66B13D7F mul_add=47\nt1=T1TOK-0193EC23`；`--state-dir` 原生 checkpoint 干净提交（`Turns=1`、`Dirty=False`、`HistoryDigest=5c460adbcc81461e...`） |
| `CODEX.2` | Mac Server 真实重启 + 写入新 Mac 文件 + 新 AWS Codex 进程 `--codex-resume` 跨重启续接并构建第 3 个 Mach-O | **PASS** | Mac `aih-server` 真实重启（PID `22936`→`29203`，Connector 以原 `connectorId` 自动重连并换发新 `sessionId`），Mac 写入新文件 `turn2_task.txt`；全新 AWS Codex 进程携带 `--codex-resume` 接回原 controller `b412b989-28f1-4e08-872b-b7764b28430f`，未重读 `turn1_task.txt` 即准确回忆 `T1TOK-0193EC23` 并读取新 `turn2_task.txt`（`T2TOK-583A90E6`），在 Mac 构建第 3 个 Darwin ARM64 Mach-O（SHA-256 `05e3b3abc11f1723`），执行输出 `AGY-CANARY-0A66B13D7F mul_add=47\nt1=T1TOK-0193EC23\nt2=T2TOK-583A90E6`；checkpoint `Turns=2`、`Dirty=False`、`Rollout` 文件 SHA-256 与 `HistoryDigest` 精确一致（`rollout_sha_match=True`）；Mac `git fsck --full --strict` 退出码 `0`、`conflicts=0`、`watchFailures=0` |
| `S2.cleanup` | AWS 清理零残留 | **PASS** | `DIRS=0 PROCS=0` |

**静态与并发回归检查：**
- `go vet`（Darwin ARM64、Linux ARM64 含 `remotefsmount`、Windows AMD64 三端零告警）PASS。
- `go test -count=1 -race ./internal/runtime/workspaceconnector/... ./internal/adapters/workspaceconnector/... ./internal/runtime/remoteworkspace/... ./internal/adapters/agy/acpclient/... ./cmd/aih/...` PASS（11s）。
- `go run ./cmd/provider-manifest --check` 与 `go run ./cmd/provider-lint` PASS。

## 4. 如实边界与非目标说明

- **传输与部署口径：** 本次验收采用隔离 `aih-server` 与 SSH 反向转发（非 AIH 原生公网 P2P，该项受 `B06` 外部安全组限制；未启用生产常驻可写 FUSE 挂载注册）。
- **性能特征（零 TTL 跨洋 FUSE）：** 当前实验性零 TTL `/dev/fuse` 挂载在 ~300ms 悉尼往返延迟下，直接在挂载点运行高元数据扇出命令（如全量 `git commit`）仍显著慢于权威主机本地执行（Suite 1 中 `git add` 68.3s、`git commit` 295.7s）；构建与重型 Git 操作应通过 `RemoteExec`（托管 Hook / `run_command`）在 Mac 权威端原生执行（耗时 <0.2s）。性能超越 VS Code Remote SSH 归属 `R16`。
- **多 Harness 覆盖边界：** 本轮闭环实测了 AWS 上的 `AGY 1.5.20`（`F02`）与 `Codex 0.174.0`（`F03`）对同一 Mac 项目的完整非 Mirror 接力开发；其余 Harness（`Claude`、`Pi`、`DSH`、`OpenCode` 等）的跨机原生工具长闭环归属 `R07`。
- **灾备边界：** 本轮覆盖了真实 Mac `aih-server` `SIGKILL` 后同 FD 续写与重启后 `--codex-resume` 跨进程恢复；物理主机掉电重启与 24h/48h 连续压测归属 `R17`。

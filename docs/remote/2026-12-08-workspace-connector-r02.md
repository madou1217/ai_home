# R02 本地 Workspace Connector 闭环验收（2026-12-08）

> 原始需求：**R02 — 本地 Workspace Connector：授权目录、文件工具、命令、后台 Job、审批**。
> 本轮针对 12-07 遗留缺口补齐三项代码闭环，并在 **4 台真实平台设备**（Local Mac ARM64、AWS Linux ARM64、Ubuntu Desktop x86_64、Windows 11 x64）与 **4 路 MCP Harness**（Codex、Claude、CodeBuddy、CodeBuddy CN）及真实无头 Chrome 页面上完成端到端实测。

## 1. 本轮代码闭环

1. **真实 Connector 接入持久化 SQLite `permissionbroker`**：
   - 修改 [approval.go](../../internal/adapters/workspaceconnector/approval.go) 与 [client.go](../../internal/adapters/workspaceconnector/client.go)：`Dial` 按工作区隔离打开 `<stateDir>/approvals/<workspaceId>/permission_broker.db`（WAL + `synchronous=FULL` + 不可变审计触发器），`cleanup()` 释放数据库句柄，收到 `workspace_revoked` 时立即撤销本地未决授权；`DecideWithScope` 校验 `grant.WorkspaceID == manager.workspaceID`，防止跨工作区审批串用。
   - 修复 [handler.go](../../internal/transport/http/webuiworkspaceconnectorapi/handler.go)：将 `CodePermissionDenied` 映射为 HTTP `403 Forbidden`（此前落入默认 `500`）。
2. **工作区撤销即时回收全部活跃桥接终端**：
   - 在 [connector_terminal_session.go](../../internal/transport/http/webuisshapi/connector_terminal_session.go) 新增 `RetireWorkspaceSessions(ctx, workspaceID)`，通过 [handler.go](../../internal/transport/http/webuiworkspaceconnectorapi/handler.go) `OnRevoke` 回调接入 [webuiroutes.go](../../internal/host/aihserver/webuiroutes.go)。
   - 执行 `DELETE /v1/management/webui/workspace-connectors/{workspaceId}`（或 `aih workspace revoke`）时，在持久化撤销和 Hub 断连后**立即**停止该工作区名下所有活跃 `connector-ai:` 终端、删除 `connector-tools-*.json`、释放 tool token 并将 `remotesessions` 置为 `stopped`，无需等待用户再次打开 UI 页签。
3. **扩展 Connector MCP Bridge 至 CodeBuddy / CodeBuddy CN**：
   - 在 [strategies.go](../../internal/host/worknative/strategies.go) / [service.go](../../internal/host/worknative/service.go) 注册 CodeBuddy 家族 `GatewayStrategy` 与 `codebuddymodels` 投影；
   - 在 [connector_agent_terminal.go](../../internal/transport/http/webuisshapi/connector_agent_terminal.go)、[connector_terminal_session.go](../../internal/transport/http/webuisshapi/connector_terminal_session.go)、[remote_agent.go](../../internal/transport/http/webuisshapi/remote_agent.go) 补齐 `codebuddy` / `codebuddycn` 桥接启动（`--mcp-config` + `--strict-mcp-config` + `--tools ToolSearch,DeferExecuteTool` + `--disallowedTools` 禁用含 `PowerShell` 在内的本机文件/Shell 工具 + `custom-local:<model>` + `CODEBUDDY_CUSTOM_HEADERS` 携带 `X-AIH-Remote-Session` 归集用量）；
   - 在 [WorkspaceConnectorPanel.tsx](../../web/src/features/workspace-connectors/WorkspaceConnectorPanel.tsx) 与 [api.ts](../../web/src/services/api.ts) 的 Agent 选择器加入 `CodeBuddy` 与 `CodeBuddy CN`（保持语义化功能图标，无 `Alert` 块、无粗左边框）。

```mermaid
flowchart LR
  User["操作员 / WebUI / CLI"] -->|enroll / revoke / approvals| Hub["AIH Server Hub"]
  Agent["Server 侧 Agent 终端<br/>Codex / Claude / CodeBuddy / CodeBuddy CN"] -->|stdio MCP| Bridge["__mcp-remote-tools"]
  Bridge -->|X-AIH-Remote-Tools-Token| Hub
  Hub <-->|WebSocket RPC| Conn["本地 Workspace Connector<br/>Mac / Linux ARM64 / Linux x86_64 / Windows x64"]
  Conn --> FS["受限根目录 FS / Job Runner"]
  Conn --> Broker["SQLite permission_broker.db<br/>grants + 不可变 audit_log"]
  Hub -->|OnRevoke 即时回收| Retire["RetireWorkspaceSessions<br/>停终端 / 删 launch-context / 置 stopped"]
```

## 2. 真实端到端验证结果

所有验证均运行于实时编译的 `aih` / `aih-server` 二进制（未新增单测文件）；完整 JSON 证据与截图保留于 `.test-artifacts/r01-r18-r02-connector/`。

### 2.1 Suite 1 — 本机 Mac（Darwin ARM64）命令、持久化审批、后台 Job 与安全边界（44/44 PASS）

- 证据：`.test-artifacts/r01-r18-r02-connector/suite1_local_results.json`
- **授权与文件面**：一次性 enrollment code 复用拒绝 `enrollment_used`；`list_directory` / `read_file` / `write_file` 落盘权威 SHA-256 一致（`2b11bd30f6...`）；旧版本写入拒绝 `version_conflict`（HTTP 409）；`search` 内容检索通过。
- **fail-closed 安全负例**：`../../outside-secret.txt` 与外部 symlink 均返回 `path_outside_workspace`（HTTP 400）；`cwd: "../"`、`sudo id`（`CommandDeny`）、`cat .env`（`PathDeny`）全部直接返回 `permission_denied`（HTTP 403）且不进入审批队列；错误 `serverId` / `connectorId` 与 `agent: "agy"` 均返回 HTTP 409。
- **持久化 SQLite `permissionbroker` 跨 `SIGKILL` 重连**：
  - `--approval=all` 拦截命令并入队 `ap-5751fd44d715bb92d7` / `ap-e2f79eacaaf788021b`；`aih workspace approvals ls/deny/approve` 全流程通过；
  - 篡改命令文本或 `cwd` 均返回 `approval_not_found`（HTTP 404）；
  - 验证 `<stateDir>/approvals/<workspaceId>/permission_broker.db` 含 `permission_grants`（2 条）与 `permission_audit_log`（10 条），执行 `DELETE FROM permission_audit_log` 触发不可变保护拒绝；
  - **`SIGKILL` 强杀 Connector 后重连**（同一 `workspaceId`/`connectorId`，新 `sessionId` `ss-fa3584a3...` → `ss-f8eeb727...`）：已批准授权仍保留并成功在权威目录执行（`exitCode=0`），重放返回 `approval_used`（HTTP 409），已拒绝授权重连后仍返回 `approval_denied`（HTTP 409）。
- **后台 Job 跨重连续传与零孤儿清理**：`start_job` 经审批启动 `job-9604bddfa2de5d8b77`（子进程 PID `27883`），`watch_job` 消费至游标 `26`；`SIGKILL` 强杀并重连 Connector 后，从游标 `26` 续读增量 `tick-3`（游标推进至 `33`，`job-starts.log` 行数 `1`，零重复启动）；`interrupt_job` 返回 `interrupted`，OS `kill -0 27883` 确认子进程已死亡（零孤儿）。
- **`--approval=destructive` 与跨工作区隔离**：普通命令直接放行，`rm -rf doomed_dir` 拦截入队；通过另一工作区 ID 审批返回 `approval_not_found`（HTTP 404）。
- **撤销清理**：`aih workspace revoke` 后 Connector 立即退出无重连循环，本地 SQLite 未决授权状态更新为 `revoked`（`reason=workspace_revoked`），后续 RPC 返回 HTTP 409 `workspace_revoked`。

### 2.2 Suite 2 — 4 路 Harness 桥接、真实模型 MCP 读写、即时撤销与 Chrome UI 审计（21/21 PASS）

- 证据：`.test-artifacts/r01-r18-r02-connector/suite2_harness_revoke_results.json`、`.test-artifacts/r01-r18-r02-connector/suite2_ui_audit_results.json`、`.test-artifacts/r01-r18-r02-connector/ui_workspace_connector.png`
- **4 路桥接启动**：`POST .../agent-terminal/bridge` 成功同时拉起 `codex`、`claude`、`codebuddy`、`codebuddycn` 四路 `connector-ai:` 终端，各自签发独立 `connector-tools-<sid>.json`（含全部 9 项工作区工具），`codebuddy-gateway/models.json` 自动投影（61,443 字节）。
- **跨工作区 tool token 隔离**：`ws-h1` 的 `X-AIH-Remote-Tools-Token` 读取 `ws-h1` 返回 HTTP 200，访问 `ws-h2` 拒绝 HTTP 401 `invalid_token`。
- **真实模型推理 + `aih_remote` MCP 闭环**（隔离 Server 网关 + 真实账号）：
  - **CodeBuddy CN**（官方签名 2.189.0，账号 `acct_07644750f320a68061a4`，模型 `custom-local:glm-5.3-flash`，26.0s）：模型自主执行 `ToolSearch` → `DeferExecuteTool` → `mcp__aih_remote__read_file` → `mcp__aih_remote__write_file`，权威盘写入 `VERIFIED:R02-NONCE-078427116cfb`（SHA-256 `3068047c...`），`X-AIH-Remote-Session` 归集 `40,016` totalTokens（`39,797` in / `219` out / `38` reasoning）。
  - **Claude**（账号 `acct_4ef02fbd4e53db9091f4`，模型 `MiniMax-M3.1-Flash`）：完成同工作区 `aih_remote` 读写，权威盘写入 `CLAUDE_VERIFIED:R02-NONCE-078427116cfb`（SHA-256 `e854b600...`）。
- **即时撤销清理（零 UI 回访）**：4 路终端活跃状态下执行 `DELETE .../workspace-connectors/{ws-h1}`，返回 HTTP 200 `sessionsRetired: true`；Connector 退出、4 份 `connector-tools-*.json` 立即全部删除、`remote-execution/sessions` 4 条记录全部立即变为 `stopped`、旧 tool token 立刻 `401 invalid_token`，同时另一工作区 `ws-h2` 保持 `online` 不受影响。
- **真实无头 Chrome 页面审计（`/ui/ssh-hosts` →「本地工作区」）**：`sectionPresent: true`、`rowCount: 1`、`alertCount: 0`、`thickLeftBorders: []`、3 个操作按钮均使用 Ant semantic icon 且无厂商 Logo、Agent 下拉完整展示 `Codex` / `Claude` / `CodeBuddy` / `CodeBuddy CN`。

### 2.3 Suite 3 — 跨平台 4 真机全生命周期矩阵（19/19 PASS + Mac 44/44）

- 证据：`.test-artifacts/r01-r18-r02-connector/suite3_cross_platform_results.json`

| 平台设备 | 系统与架构 | 在线 & 权威盘 SHA-256 读写 | 越界 / 策略 fail-closed | 审批命令 + SQLite Broker DB | 撤销退出 & 残留进程 |
|---|---|---|---|---|---|
| Local Mac | macOS Darwin `arm64` | PASS (`2b11bd30...`) | PASS (`400`/`403`) | PASS (`r02-approved-ok`, 不可变审计) | PASS (`0` 残留) |
| AWS EC2 | `Linux 7.0.0-1018-aws aarch64` | PASS (`fc9dc0c8...`) | PASS (`trav`/`symlink`/`sudo` 403) | PASS (`aarch64`, `brokerDbPresent=true`) | PASS (`0` 残留) |
| Ubuntu Desktop | `Linux 7.0.0-28-generic x86_64` | PASS (`5e614c1a...`) | PASS (`trav`/`symlink`/`sudo` 403) | PASS (`x86_64`, `brokerDbPresent=true`) | PASS (`0` 残留) |
| Windows 11 | `10.0.26300.10075 AMD64` | PASS (`28065990...`) | PASS (`..\`/`../`/`cwd=..` 403) | PASS (PowerShell `WIN-R02-OK`, `brokerDbPresent=true`) | PASS (`0` 残留) |

## 3. 边界与说明

- 本轮验收使用隔离 `aih-server` 与 SSH 反向转发连接远端真机，不代表生产服务切换或公网原生 P2P。
- Connector MCP 桥接现已覆盖 `codex`、`claude`、`codebuddy`、`codebuddycn`（AGY 仍明确返回 `409 agy_remote_workspace_unsupported`），其余 Harness 按原生工具协议持续扩充。
- Windows 11 权威端对 NTFS symlink/reparse/hardlink 仍保持既有 fail-closed 边界。
- 实测中观测到宿主本机 `~/.local/bin/codebuddy` 在 10:41 被上游自动更新覆盖为签名损坏的 `2.190.0`（macOS `invalid signature`）；测试未改动宿主文件，而是使用本地缓存中签名完好的官方 `2.189.0` 副本完成验证。

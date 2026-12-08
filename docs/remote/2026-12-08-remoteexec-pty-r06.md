# R06 RemoteExec / PTY 跨平台闭环验收（2026-12-08）

> 原始需求：**R06 — RemoteExec / PTY：命令在正确设备执行，输出可观察、可恢复**（覆盖子项 `E01`–`E05`、`E07`）。
> 本轮先对 RemoteExec、隔离 PTY、跨平台进程族生命周期与权限 Broker 进行源码审计，修复三项真实运行期/内存安全/协议语义缺口，随后使用新鲜交叉编译的 `aih` / `aih-server` 二进制在 **4 台真实物理设备**（Local Mac ARM64、AWS Ubuntu ARM64、Ubuntu Desktop x86_64、Windows 11 x64）完成 **193/193** 端到端实测。

## 1. 本轮代码修复

1. **结构化 RemoteExec / RemotePTY 补齐声明式 `permissionbroker` 策略检查**：
   - 修复前，[remote_exec.go](../../internal/adapters/workspaceconnector/remote_exec.go) 与 [remote_pty.go](../../internal/adapters/workspaceconnector/remote_pty.go) 仅将 JSON 摘要串传给 `approvalManager.Require`，导致 `permissionbroker.Request` 的 `Executable` 与 `Args` 为空，`CommandDeny`（如 `sudo`）、`ArgvDeny`（如 `--no-preserve-root`）和 `PathDeny`（如 `.env`）无法在结构化调用路径生效。
   - 在 [approval.go](../../internal/adapters/workspaceconnector/approval.go) 新增 `RequireStructured(summary, executable, args, cwd, approvalID)`，在保留原有审批摘要与指纹兼容性的同时填充显式 `Executable` 与 `Args`，并接入 [remote_exec.go](../../internal/adapters/workspaceconnector/remote_exec.go) 与 [remote_pty.go](../../internal/adapters/workspaceconnector/remote_pty.go)。
2. **修复 Windows ConPTY `PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE` 非指针句柄误入 `unsafe.Pointer` 切片**：
   - 修复 [native_windows.go](../../internal/runtime/pty/native_windows.go)：原先 `attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, unsafe.Pointer(console), ...)` 将非指针 OS 句柄 `HPCON` 强转为 `unsafe.Pointer` 并追加至 `ProcThreadAttributeListContainer.pointers`（不仅触发 `GOOS=windows go vet` 持续报错，还使非 Go 堆整数暴露在 GC 扫描切片中）。
   - 改为新增 `updateProcThreadAttributeHandle` 直接调用 `kernel32.dll!UpdateProcThreadAttribute` 传入 `uintptr(console)`。修改后 Darwin / Linux / Windows 三端 `go vet` 全部零告警通过，并在真实 Windows 11 x64 上通过 3 轮 ConPTY 实测。
3. **补齐已撤销结构化启动的 HTTP 状态码映射**：
   - 修改 [handler.go](../../internal/transport/http/webuiworkspaceconnectorapi/handler.go)：将 `CodeRemoteExecCancelled` 映射为 HTTP `409 Conflict`（此前落入默认 `500`）。

```mermaid
flowchart LR
  Op["操作员 / CLI / 管理 API"] -->|start_owned / watch / cancel_owned<br/>open_owned / lease_* / attach-*| Hub["AIH Server Hub"]
  Hub <-->|WebSocket RPC| Conn["本地 Workspace Connector<br/>Supervise 持有 ptyPlane + SQLite broker"]
  Conn --> Broker["SQLite permission_broker.db<br/>RequireStructured 策略拒止(403) + 审批 + 不可变审计"]
  Conn --> Mac["macOS Darwin ARM64<br/>SBPL sandbox-exec + PGID 进程族 + runner_crash_darwin"]
  Conn --> Lin["Linux ARM64 / x86_64<br/>Delegated cgroup v2(cgroup.kill) + bwrap + runner_crash_linux"]
  Conn --> Win["Windows 11 x64<br/>Named Job Object(KILL_ON_JOB_CLOSE) + ConPTY + recoverWindowsRunnerCrash"]
```

## 2. 跨四平台真实端到端验证结果

所有测试均使用新鲜编译的 `aih` / `aih-server` 二进制在真实主机执行（未新增任何单测文件），全部 JSON 证据保存在 `.test-artifacts/r01-r18-r06-remoteexec-pty/`，远端与本机临时目录及进程已在验收后彻底清理并独立复核清零。

| 套件 | 目标平台与设备 | 实测结果 | 证据文件 |
|---|---|---|---|
| Suite 1 | Local Mac mini M4（macOS Darwin ARM64） | **53/53 PASS** | `.test-artifacts/r01-r18-r06-remoteexec-pty/suite1_macos_sbpl_results.json` |
| Suite 2a | AWS Ubuntu 26.04 ARM64（Linux 7.0.0-1018-aws `aarch64`） | **48/48 PASS** | `.test-artifacts/r01-r18-r06-remoteexec-pty/suite2_linux_cgroup_pty_results.json` |
| Suite 2b | Ubuntu Desktop x86_64（Linux 7.0.0-28-generic `x86_64`） | **48/48 PASS** | `.test-artifacts/r01-r18-r06-remoteexec-pty/suite2_linux_cgroup_pty_results.json` |
| Suite 3 | Windows 11 x64 Build 26300（`Windows - MeaDeo`） | **44/44 PASS** | `.test-artifacts/r01-r18-r06-remoteexec-pty/suite3_windows_job_pty_results.json` |
| **合计** | **4 台真实物理主机（macOS / Linux ARM64 / Linux x86_64 / Windows x64）** | **193/193 PASS** | — |

### 2.1 Suite 1 — macOS Darwin ARM64（SBPL RemoteExec + 隔离租约 PTY + Runner 崩溃恢复，53/53 PASS）

- **结构化 `permissionbroker` 策略拒止**：`sudo id`（`command_denied`）、`cat .env`（`path_denied`）、`rm --no-preserve-root -rf /`（`argv_denied`）以及 `RemotePTY` `sudo sh` 全部直接返回 HTTP `403 permission_denied`，不进入审批队列。
- **SBPL 沙箱与环境变量清洗**：在 Connector 进程注入 `ANTHROPIC_API_KEY` / `OPENAI_API_KEY` / `AWS_SECRET_ACCESS_KEY` 哨兵；获批执行返回 `Darwin`、真实工作区目录与文件且三大凭据均为 `UNSET`；读取工作区外文件返回非零退出码与 `Operation not permitted`（零泄露）。
- **Journal 幂等与冲突保护**：同 UUID 重放返回原 `jobId`（`job-e21b7d8da8bd4524bfd6d1167a1e5c45`）不重复执行；同 UUID 篡改参数返回 HTTP `409 version_conflict`；`cancel_owned` 封存后重提返回 HTTP `409 remote_exec_cancelled`。
- **多进程族清理与真实 `__job-runner` `SIGKILL` 崩溃恢复**：
  - `cancel_owned` 终止含多子进程的 PGID `1226` -> `termination_confirmed`，残留进程 `0`；
  - 对运行双 `sleep 95` 子树任务的独立 `__job-runner`（PID `1238`，PGID `1239`）直接发送 `SIGKILL`，Connector 经 `runner_crash_darwin.go` 清理整个 PGID，落盘 `status.json`（`FamilyConfirmed: true, State: "failed"`），残留进程 `0`。
- **隔离 Owned PTY、租约围栏与真实 Server 重启续接**：
  - 原生注册拒绝传统无租约 `workspace.remote_pty.input`（`capability_not_allowed`）；
  - 租约 gen 1 并发抢占被围栏拒绝（`409 version_conflict: PTY already attached`）；输入序列 1 原字节重放幂等放行、改字节返回 `409 version_conflict`；PTY 内读取外部文件被 SBPL 拒绝；`resize 40x120` 经 `stty size` 实测返回 `40 120`；
  - **真实停止并重启隔离 Server**：Connector 自动重连（`ss-e419ac9f...` → `ss-31274368...`），租约交接至 gen 2 后旧 gen 1 被围栏拒绝（`409 version_conflict`），**原 PTY Shell PID `1257` 跨重启持续存活**；`cancel-owned` 返回 `termination_confirmed`，Shell PID 消失且 `pty-scratch` 残留目录为 `0`。
- **持久化 SQLite 审计核验**：`<stateDir>/approvals/<wsId>/permission_broker.db` 完整记录 `deny:command_denied=2`、`deny:path_denied=1`、`deny:argv_denied=1`、`allow:grant_matched=10` 与 `grants.used=5`。

### 2.2 Suite 2 — AWS Ubuntu ARM64 & Ubuntu Desktop x86_64（Delegated cgroup v2 + `bwrap` PTY + 6 轮 Runner 崩溃清理压测，96/96 PASS）

两台真实 Linux 7.0 主机（`aarch64` 与 `x86_64`）运行在真实 `ext4` 上（先独立验证 `tmpfs` `/tmp` 会被 `InspectNativeStorage` 拒绝），逐项完成以下 48 项检查（合计 **96/96 PASS**）：

- **未委托 cgroup fail-closed**：在普通 SSH session scope 启动 Connector，结构化 `start_owned` 在审批前直接返回 HTTP `403 capability_not_allowed`（`Linux native execution requires a delegated cgroup-v2 subtree with cgroup.kill`）。
- **委托 cgroup v2 + `bwrap` 隔离**：经 `systemd-run --user --collect --property=Delegate=yes` 启动，通过 `sudo`/`.env`/`--no-preserve-root` HTTP `403` 拒止；获批命令运行于 `bwrap` `/workspace` 根视图，主机凭据 `UNSET`、外部文件不可见，幂等重放与 `409 version_conflict` 均通过。
- **`E04` 关键门禁 — 连续 3 轮/机（合计 6 轮）独立 `__job-runner` `SIGKILL` 崩溃清理压测**：
  - AWS ARM64（Runner PID `3373277` / `3373469` / `3373673`）与 Ubuntu x86_64（Runner PID `3925134` / `3925349` / `3925536`）每轮均在独立子 cgroup 内拉起含 4+ 进程的子树，确认 `runner.family.json` `Phase: "armed"` 后对 `__job-runner` 直接 `kill -9`；
  - Connector 触发 `runner_crash_linux.go` -> 写 `cgroup.kill`、确认 `populated=0`、更新 `Phase: "closed"`、删除作业 cgroup 目录并落盘 `FamilyConfirmed: true`；
  - 独立 SSH 复核全部 6 轮：`cgExists=false`、`alivePids=[]`（零孤儿），随后第 4 个作业顺利获得准入槽并经 `cancel_owned` 确认终止（零槽位泄漏）。
- **Linux 原生 `aih workspace pty attach-*` 持久化检查点控制器 + 跨 Server 重启续接**：
  - 在 Linux 真机本地执行 `attach-init` / `attach-input` / `attach-read` / `attach-resize`（`36x110` 实测 `SZ_VAL=36 110`）/ `attach-status`；
  - **真实重启本机 Mac Server 后**：两台远端 Linux Connector 自动重连，通过磁盘持久化 `pty-checkpoint-v1.json` 恢复续接同一 `bwrap` Shell（重启前导出的环境变量标记 `CONT_MK=SURVIVED_89c67ecd` 与 `CONT_MK=SURVIVED_8df11e97` 原样读回）；
  - `cancel_owned` 确认终止，独立复核 `bwrapProcs=[]`、`sleepProcs=[]`、`scratchLeftovers=[]`，SQLite `permission_broker.db` 审计账本完整。

### 2.3 Suite 3 — Windows 11 x64 Build 26300（ConPTY 修复实测 + Job Object 三路径清理 + WSL2 边界，44/44 PASS）

- **真实 Windows ConPTY 3 轮生命周期（直接验证 `native_windows.go` 修复）**：
  - 在 Windows 11 上直接运行新鲜编译的 `aih-server-windows-amd64.exe`，连续 3 轮通过 `/v1/management/webui/terminal/{open,resize,input,close}` 启动真实 `C:\WINDOWS\system32\cmd.exe` ConPTY（`110x32` resize），在伪终端内执行命令落盘验证标记 `R06_CONPTY_R1_OK` / `R2` / `R3`，每轮关闭后 `/sessions` 清零且 Server 持续健康。
- **Windows Named Job Object 3 进程树三路径清理 + `permissionbroker`**：
  - `sudo whoami` 与 `type .env` 直接返回 HTTP `403 permission_denied`；
  - **`interrupt_job`**：3 个 PowerShell 进程（`51776, 38248, 14648`）在中断后全部清零（`aliveAfter=[]`），磁盘 `status.json` `FamilyConfirmed: true`；
  - **`timeout`（5s）**：3 个 PowerShell 进程（`47852, 26948, 4976`）超时后状态 `timed_out` 且全部清零（`aliveAfter=[]`），`FamilyConfirmed: true`；
  - **真实 `__job-runner` 强杀崩溃恢复（`recoverWindowsRunnerCrash`）**：命名 Job Object `Global\AIH-Workspace-job-4b8c63e46d03b8fa1e-...`（`Policy: "kill-on-job-close"`）挂载 3 个子进程（`49440, 19944, 5188`）；直接 `Stop-Process -Id 12420 -Force` 强杀 `__job-runner` 后，`KILL_ON_JOB_CLOSE` 清除全部子进程（`aliveAfter=[]`），`watch_job` 确认 Job Object 为空并落盘 `FamilyConfirmed: true, State: "failed"`，且保留崩溃前 `WIN_CRASH_ARMED` 输出；
  - SQLite `permission_broker.db`（含 WAL 合计 `383,168` 字节）持久化落盘核验通过。
- **Windows 原生隔离 fail-closed 与 WSL2 Debian 只读预检**：
  - Windows 不带 `--wsl-distribution` 启动 `--native --isolated-pty` 明确 fail-closed 拒绝（要求 `--wsl-distribution`）；
  - 只读执行 `aih workspace wsl list` 与 `inspect --distribution Debian` 确认本机存在 WSL 2 `Debian`（`Stopped`），未改动用户 WSL 配置；Debian 原生受管 PTY 与 cgroup 实测沿用 12-07 证据（[WSL2 真机记录](./2026-12-07-wsl-workspace.md)）。

## 3. 回归验证与如实边界

- **静态与竞态回归**：
  - `go vet`（Darwin ARM64 + `GOOS=linux GOARCH=arm64` + `GOOS=windows GOARCH=amd64`）全零告警 PASS；
  - `go test -count=1 -race ./internal/adapters/workspaceconnector/... ./internal/runtime/pty/... ./internal/runtime/terminalsession/... ./internal/transport/http/webuiworkspaceconnectorapi/...` 全绿 PASS；
  - `go run ./cmd/provider-manifest --check` 与 `go run ./cmd/provider-lint` 全绿 PASS。
- **明确限定范围（不夸大覆盖）**：
  - 本轮验收运行于隔离 `aih-server` 与 SSH 反向/本地转发通道（非公网原生 P2P，也未变更生产常驻服务）；
  - 宿主机整机断电/重启后的恢复、全 Harness Hook 崩溃升级矩阵（`E06`，归属 R07 推进）、`WriteConflictTracker` 实时全平台非受管文件竞争矩阵（`E07` 剩余项），以及 Windows→WSL2 跨桥执行（受该主机发行版既有 interop 配置限制）保留为后续明确范围，不计入本次已闭环宣称。

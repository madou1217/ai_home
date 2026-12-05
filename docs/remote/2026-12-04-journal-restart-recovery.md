# 2026-12-04 RemoteFS Journal 重启安全验收

**需求：R04 / R17 · 设备：Mac mini M4 · macOS 27.2.1 · Go 1.27.3 · arm64**

## 验收目标

确认 Connector 进程重新打开同一私有 Journal 后，不会把未决写入当作新任务重放，也不会丢失已确认结果。

## 结果

| 场景 | 结果 |
|---|---|
| Intent 写入后关闭并重新打开 Journal | 原 Intent 保留，Journal instance 不变 |
| 相同 ID、相同内容再次提交 | 返回 `ErrUnresolved`，不重新执行 |
| 相同 ID、不同内容再次提交 | 返回 `ErrIdentityConflict` |
| 存在未决 Intent 时提交另一笔写入 | 被全局写入门禁拒绝 |
| Committed 结果在重开后重试 | 返回原结果，`Execute=false` |
| Ambiguous 结果在重开后恢复 | 保留为未决状态，继续阻止新写入 |
| 用不同 Workspace / Authority 打开原 Journal | `ErrScopeConflict`，拒绝串用状态 |

## Linux FUSE 客户端：写入已提交但响应丢失

新增 `internal/adapters/remotefsmount/mutation_recovery_linux_test.go`，用故障注入 authority 覆盖两种结果：

- Authority 已提交写入、响应返回 timeout：客户端查询同一 operation ID，取得 `committed` 后返回原结果；写入只执行一次。
- Outcome 为 `unknown` / `ambiguous`：客户端不重放，并关闭写入门禁；后续写请求不会再发出 RPC。

PR #32 已合并（`bbb1f9ba`）；Linux 原生 Test/Race/Vet/CLI+Server Build 均 PASS。该测试使用 fake authority，不是 Mac↔AWS 真实网络故障注入。

## 验证

在独立 worktree 中新增 Journal close/reopen 回归及 authority helper-process 退出/重开回归：

```sh
go test -count=1 ./internal/adapters/remotefs/journal
go test -race -count=1 ./internal/adapters/remotefs/journal
go vet ./internal/adapters/remotefs/journal
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -run '^$' -c ./internal/adapters/remotefsmount
```

Mac mini M4 Journal 测试、race、vet 均 PASS；authority helper-process 退出/重开与 before-Finish crash-window 测试、race×3/vet PASS；Linux ARM64 / Windows AMD64 测试包交叉编译 PASS；PR #32 的 Linux 原生 Test/Race/Vet/CLI+Server Build、Windows / Web CI PASS；本轮 crash-window 原生 CI 待 PR 验证；`git diff --check` PASS。

## Authority 独立进程退出：已提交 mutation 的响应丢失

新增 `internal/adapters/remotefs/mutation_outcome_restart_test.go`，在真实 APFS 文件与 SQLite Journal 上由测试父进程启动一个独立 authority helper：

1. Helper 打开 `NewMutator` 并执行真实 `MutationWrite`，确认提交后直接 `os.Exit(0)`；不调用 `Mutator.Close`，也不向父进程返回 mutation 结果。
2. Helper 退出后，父进程在原文件 inode 写入 `external-change` 标记，再作为重启后的 authority 打开同一 Workspace / Journal。
3. 父进程调用 `MutationOutcome` 查询原 ID；同 ID `Execute` 返回原结果但不覆盖外部标记；同 ID 不同 payload 被 `ErrIdentityConflict` 拒绝。

Mac mini M4 原生测试 PASS；`go test -race -count=3` PASS；`go vet` PASS。该测试证明 authority 子进程退出后的 Journal 恢复，不是实际 Connector / Hub / AWS Server / FUSE 生产服务重启。

## Connector write-plane dispatch：MutationOutcome 的 Lease 门禁

新增 `internal/adapters/workspaceconnector/write_plane_test.go`，通过真实 `mountLeasePlane.dispatch` 和 `dispatchWritePlane` 路由验证：

- writable Mount Lease 可查询原 mutation outcome，并把原 ID 传给 write plane。
- read-only Lease 被拒绝，不能触达写平面。
- 缺少 Mount Lease 的请求被拒绝，不能绕过 managed-lease 门禁。

Mac mini M4 的 `workspaceconnector` adapter 测试、race、`workspaceconnector` runtime 测试及对应 `go vet` 均 PASS。此测试覆盖 Connector 内部 dispatch/Lease 门禁，不是 WebSocket/Hub/AWS 跨设备 RPC E2E。

## Crash window：文件已写入，Journal terminal outcome 尚未提交

新增 `internal/adapters/remotefs/mutation_intent_crash_window_test.go`，通过仅供 package test 使用、生产默认 nil 的 `afterApplyForTest` 故障注入点，在真实 APFS 文件写入、fsync 和 read-back 完成后、Journal `Finish` 前退出独立 helper 进程：

1. 子进程实际写入并验证文件内容，随后在 `Finish` 前 `os.Exit(0)`。
2. 父进程确认文件已经改变，再向同一 inode 写入外部标记。
3. 新 Mutator 进程重新打开 Journal，看到原 operation 仍为 `Intent`；`WriteReady`、同 ID 重试和新 ID 写入全部返回 `ErrUnresolved`。
4. 外部标记保持不变，证明系统没有猜测结果，也没有自动重放。

Mac mini M4 原生测试、race×3、vet PASS；Linux ARM64 与 Windows AMD64 测试包交叉编译 PASS。原生 Linux/Windows CI 待 PR 验证。


## Connector / Hub / WebSocket：commit 后响应丢失

新增 `internal/adapters/workspaceconnector/connector_hub_crash_test.go`：真实 HTTP enrollment handler、Workspace Store、Hub、WebSocket Connector 与独立 helper 进程组成 loopback 集成测试。

1. Connector 执行真实 `MutationWrite` 并提交 Journal。
2. 在写出 WebSocket response frame 前，helper 进程通过测试专用 hook 直接 `os.Exit(0)`；Hub 观察到 Connector 断连，父进程核对目标文件确已写入。
3. 第二个 Connector 使用 recoverable enrollment 重新接入同一 Workspace；`MutationOutcome` 返回原 committed receipt。
4. 同 ID / 同 payload replay 返回原结果且不覆盖随后写入的外部 marker；同 ID / 不同 payload 被拒绝为 `version_conflict`。

Mac mini M4：workspaceconnector adapter 全包 Test、Race PASS；目标 E2E Race ×3 PASS；runtime workspaceconnector Test、`go vet` PASS。Linux ARM64 与 Windows AMD64 测试包交叉编译 PASS。GitHub 原生 Linux / Windows runner 仍需对最终 PR head 验证。

该测试是真实 Connector 子进程退出 + HTTP/WebSocket/Hub loopback 故障注入；不是 AWS↔Mac 跨设备网络测试，不代表生产 Hub / AWS Server / FUSE 服务重启，也不代表掉电恢复。R04 / R17 仍为“部分完成”。



## 独立 Server / Hub 进程退出：commit 后、响应帧前重启恢复

新增 `internal/adapters/workspaceconnector/connector_server_restart_test.go`。测试启动独立 HTTP/Hub Server 子进程与独立 Connector 子进程；Server 通过真实 Hub 派发 `MutationWrite`。Connector 在文件与 Journal 已提交、WebSocket response frame 尚未写出时进入测试屏障。父测试进程随后强制终止拥有 HTTP endpoint 与 Hub 的 Server 进程，再释放 Connector 退出；这保证 Hub 的 RPC 确实处于 pending 状态时 Server 已经退出。

新 Server 进程使用同一 SQLite `appstate` 数据库、创建新的 Hub 和 HTTP handler。Connector 使用原 recovery secret 重新 enrollment；测试确认 Workspace ID / Connector ID 不变，`MutationOutcome` 返回原 committed receipt，同 ID replay 不覆盖外部 marker，同 ID 不同 payload 返回 `version_conflict`。

Mac mini M4：目标 E2E Race ×5 PASS；workspaceconnector adapter 全包 Test/Race PASS；workspaceconnector runtime Test、`go vet` PASS；Windows AMD64 / Linux ARM64 test binary cross-build PASS。PR #45（`ec887f4`）已于 12-05 合并；原生 Windows/Linux package tests 与 Linux race、build/vet 均 PASS。

**边界：** 这是独立进程、真实 HTTP/WebSocket/Hub、SQLite Store 的 loopback crash/restart 集成测试；不是 AWS↔Mac WAN 故障注入，也不代表生产 AWS Server/FUSE 部署重启、整机掉电、SQLite commit 中途 SIGKILL 或 24/48 小时 soak。R04 / R17 仍为“部分完成”。

### Windows 首次绑定顺序回归

PR #40 的第一轮原生 Windows CI 发现首次写入初始化失败：Windows `NewAuthorityWithState()` 会先创建空的 `namespace-retained`，随后 writer binding review 将其误判为已有未绑定状态并拒绝启动。Linux 原生 CI 已通过。

修复仅允许经过当前用户私有 ACL 与目录身份验证、且内容为空的预创建 retained 目录参与首次绑定；已有 `operations.sqlite3` / WAL / SHM、非空 retained 目录或不安全目录仍必须走离线检查与显式 adoption，不能自动接管。

新增回归覆盖：Windows read-authority 先创建空 retained 目录后首次绑定成功；非空 retained 目录与已有未绑定 Journal 继续拒绝。Mac mini M4 RemoteFS 全包、绑定回归 Race ×10、Connector 全包/Race、Vet、Windows AMD64 与 Linux ARM64 测试包交叉编译均 PASS。PR #42 最终 head 的原生 Windows RemoteFS/Connector 与 Linux build/test/vet 均 PASS。

## 边界

这是 SQLite Journal 的进程关闭/重新打开测试，不是突然断电或 `SIGKILL` 的硬件持久化证明；也没有重启真实 Connector、Hub、AWS Server 或 FUSE 客户端。Linux FUSE lost-response 只由 fake authority 单测模拟，尚未进行真实跨机网络故障注入。本轮验证的是安全底线：**结果不确定时不重放，先保留证据并阻止后续写入。**

因此 R04 / R17 仍为“部分完成”；生产 Connector / Hub / Server / FUSE 服务进程崩溃、跨机在途响应丢失、`SIGKILL` 落在 syscall/SQLite commit 中间、掉电恢复和跨机故障注入仍需独立验收。before-Finish 测试是受控故障注入，不等于掉电或生产服务全链路恢复。


## CI matrix added for native recovery tests

The Go workflow now executes the RemoteFS and workspaceconnector package suites on native Linux and Windows runners. Linux also runs the race suite; both platforms run vet. The native Windows job runs the RemoteFS and workspaceconnector package suites, including the Windows-specific private-directory fixture for this Connector/Hub E2E. PR #38 merged after its Windows NTFS native tests passed. PR #40 first passed Linux but exposed a Windows first-binding order conflict. PR #42 contains the verified-empty-private-retained fix and negative adoption tests; its final native Linux and Windows jobs both passed, including the Connector/Hub lost-response E2E.


## 2026-12-05 Mac ↔ AWS 真实 Connector/FUSE Server 重启补充验收

本节补充 Journal 与 loopback 故障测试之外的真实跨设备数据面证据：Mac mini M4 APFS 权威目录经 Native Workspace Connector 暴露给 AWS Ubuntu ARM64 Linux FUSE；在同一打开的文件描述符保持存活时，真实停止并重启隔离 AWS Server/Hub 进程。Connector 自动重连，Workspace/Connector 身份保持，Session 更新；原 FUSE mount 进程未重启，同一 FD 在 Server 重启后继续追加、fsync、seek/read，Mac 端 SHA-256 一致。另验证文件/目录 fsync、双向 Watch 与文件操作矩阵。

完整设备版本、构建哈希、命令边界、Watch sequence、文件哈希及未覆盖场景见 [2026-12-05 Mac ↔ AWS Native Workspace E2E 验收](./2026-12-05-mac-aws-native-workspace-e2e.md)。本测试使用 SSH 转发和隔离 Server，不是公网 P2P、生产部署重启或掉电恢复；R04 / R17 仍为“部分完成”。

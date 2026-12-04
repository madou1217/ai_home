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

Mac mini M4 Journal 测试、race、vet 均 PASS；authority helper-process 退出/重开测试及 race×3/vet PASS；Linux 原生 Test/Race/Vet/CLI+Server Build PASS；Windows / Web CI PASS；`git diff --check` PASS。

## Authority 独立进程退出：已提交 mutation 的响应丢失

新增 `internal/adapters/remotefs/mutation_outcome_restart_test.go`，在真实 APFS 文件与 SQLite Journal 上启动两个独立测试子进程：

1. 第一个进程执行真实 `MutationWrite`，确认 authority 已提交后直接 `os.Exit(0)`；不调用 `Mutator.Close`，也不向父进程返回结果，模拟 RPC 响应丢失与 authority 进程退出。
2. 父进程在原文件 inode 写入 `external-change` 标记。
3. 第二个进程重新打开同一 Workspace / Journal，`MutationOutcome` 返回原 `committed` 回执；同 ID `Execute` 返回原结果，文件标记保持不变，证明没有重复执行。

Mac mini M4 原生测试 PASS；`go test -race -count=3` PASS；`go vet` PASS。该测试是真实子进程退出/重开，不是实际 Connector / Hub / AWS Server / FUSE 生产服务重启。

## 边界

这是 SQLite Journal 的进程关闭/重新打开测试，不是突然断电或 `SIGKILL` 的硬件持久化证明；也没有重启真实 Connector、Hub、AWS Server 或 FUSE 客户端。Linux FUSE lost-response 只由 fake authority 单测模拟，尚未进行真实跨机网络故障注入。本轮验证的是安全底线：**结果不确定时不重放，先保留证据并阻止后续写入。**

因此 R04 / R17 仍为“部分完成”；生产 Connector / Hub / Server / FUSE 进程崩溃、跨机在途响应丢失、`SIGKILL` 落在 syscall/SQLite commit 中间、掉电恢复和跨机故障注入仍需独立验收。

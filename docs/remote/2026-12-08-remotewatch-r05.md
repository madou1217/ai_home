# 2026-12-08 R05 RemoteWatch 与实时写冲突追踪跨四平台闭环验收

- **对应原始需求：** `R05`（RemoteWatch：文件变化双向实时可见）· 关联子项：`D05`、`E07`
- **结论：** `R05` 推进至 **`已通过（限定范围）`**，`D05` 与 `E07` 推进至 **`闭环（限定范围）`**
- **证据目录：** `.test-artifacts/r01-r18-r05-remotewatch/`（`suite1_macos_apfs_watch_results.json`、`suite2_linux_watch_fuse_results.json`、`suite3_windows_ntfs_watch_results.json`）

## 1. 本轮代码闭环

1. **实时 `WriteConflictTracker` 接入 Workspace Connector（`E07` / `R05`）：**
   - 新增 [`internal/adapters/workspaceconnector/conflict_tracker.go`](../../internal/adapters/workspaceconnector/conflict_tracker.go)，将已通过 H07 独立安全审查的 `permissionbroker.WriteConflictTracker` 接入真实运行的 `Supervise` / `Connector` 生命周期（按平台自动启用大小写不敏感键：macOS/Windows 为 `true`，Linux 为 `false`）。
   - 通过 `trackedWritePlane` 装饰器统一追踪 `OperationMountMutate`、`OperationMountWriteOpen`、`OperationMountWriteHandle`、`OperationMountWriteRelease`、`OperationWriteFile` 以及 `mountLeasePlane` 租约到期释放；通过 `remoteExec`、`jobs` 与 `ptyPlane` 追踪活跃及 2 秒宽限期内的 `RemoteExec`/`RemotePTY` 执行窗口。
   - **真机实测暴露并修复在途写竞争窗口：** 首次 Mac APFS ↔ AWS `/dev/fuse` 实测（`FUSE.9`）暴露了背景 `watchLoop` 在权威端系统调用完成与 SQLite Journal `Finish` 返回之间被内核事件唤醒，导致 AIH 自身 FUSE 写入被误判为 `external_unmanaged` 并隔离的真实竞态；新增 `BeginInFlightMutation` 在途路径计数覆盖 `Execute`/`WriteHandle`/`OperationWriteFile` 全程并在 `RecordRemoteFSMutation` 后释放，复测全部 6 条 FUSE 事件准确归因 `aih_remotefs`、`conflicts=0`。
2. **向后兼容的 Watch 事件归因与冲突对账接口：**
   - [`internal/remoteconnector/watch.go`](../../internal/remoteconnector/watch.go) 在 `MountWatchEvent` 增加可选字段 `origin`（`aih_remotefs` / `aih_remoteexec` / `external_unmanaged`）与 `quarantined`（旧客户端忽略未知字段，旧服务端省略时仍通过 `ValidateMountWatchResult`），并新增 `OperationWatchConflicts` 与 `OperationClearWatchConflict`（归入 `CapabilityMountWatch` 及 `experimentalMountOperations`）。
   - [`internal/transport/http/webuiworkspaceconnectorapi/handler.go`](../../internal/transport/http/webuiworkspaceconnectorapi/handler.go) 与 [`internal/host/aihserver/webuiroutes.go`](../../internal/host/aihserver/webuiroutes.go) 暴露管理面接口：
     - `GET /v1/management/webui/workspace-connectors/{workspaceId}/conflicts`（只读查询当前按路径隔离的冲突列表）
     - `DELETE /v1/management/webui/workspace-connectors/{workspaceId}/conflicts[?path=<relPath>]`（对账后显式清除单路径或工作区隔离状态）

## 2. 数据流与冲突归因流程

```mermaid
flowchart LR
  A["权威端文件变化 (APFS / ext4 / NTFS)"] --> B["remotefs.Watch (kqueue / inotify / ReadDirectoryChangesW)"]
  W["RemoteFS 写入 (BeginInFlightMutation + RecordRemoteFSMutation)"] --> C["conflictPlane (WriteConflictTracker)"]
  E["RemoteExec / RemotePTY 活跃窗口"] --> C
  B --> C
  C -->|"Origin + Quarantined (按 generation+seq 去重)"| D["OperationMountWatch 游标流"]
  D --> E1["aih workspace watch CLI / WatchSubscription"]
  D --> E2["Linux /dev/fuse watchLoop (verifiedReadCache + NotifyDelete/NotifyEntry/NotifyContent)"]
  C --> F["GET / DELETE /v1/management/webui/workspace-connectors/{id}/conflicts"]
```

## 3. 四物理机真机实测结果（合计 101/101 PASS）

所有测试均使用当前源码新编译的独立二进制与隔离 `aih-server`（`AIH_ENABLE_NATIVE_WORKSPACE=1`）在物理主机上真实执行，结束后四端临时目录与测试进程均验证归零（`DIRS=0 PROCS=0`）。

| 套件 | 物理主机与文件系统 | Watch 后端 | 结果 | 关键实证 |
|---|---|---|---|---|
| **Suite 1** | Mac mini M4 (`darwin/arm64`, APFS) | `darwin-fsnotify-v1` | **31/31 PASS** | `aih workspace watch --once --require-source` 正反验；create/in-place write/atomic replace/chmod/rename/unlink；子目录 `topology_changed` 与空叶目录删除不触发重建；`WriteConflictTracker` 实测 RemoteFS 回声 `aih_remotefs`、未追踪本地文件 `external_unmanaged` 不隔离、RemoteExec 与隔离 RemotePTY 窗口归因 `aih_remoteexec`、开放写句柄期间外部覆写仅隔离 `managed.txt`（`sibling.txt` 可继续写入且不隔离）+ `DELETE /conflicts` 清除；真实 Server 重启保留同一 `generation`（`bb522f39-...`）并重放离线文件（`seq 26..28`，`aih workspace watch` 流式自动续接 + `SIGINT` 退出 0）；1,600 文件突发触发 `ring_overflow`（`seq 2180`）并于 `seq 2181` 连续恢复；根目录替换返回 HTTP `409 stale_handle` 且 Watch CLI 立即终止退出 |
| **Suite 2 Part A** | AWS Ubuntu 26.04 ARM64 (`Linux 7.0`, `ext4`) | `linux-inotify-mutation-v1` | **19/19 PASS** | 真实 `NativeMask`（`0x100`/`0x2`/`0x8`/`0x4`）与原子替换/重命名成对 `RenameCookie`（`2265549`/`2265582`）；空叶目录删除零 reset；`WriteConflictTracker` 外部覆写单路径隔离与清除；真实 Mac Server 重启保留同一 `generation`（`4e184faa-...`）并重放 6 条离线 `ext4` 事件；`ring_overflow`（`seq 6436`）及 `seq 6437` 恢复；根目录替换 `stale_handle`；清理 `DIRS=0 PROCS=0` |
| **Suite 2 Part B** | Mac mini M4 APFS ↔ AWS Ubuntu ARM64 `/dev/fuse`（跨机真实挂载） | `darwin-fsnotify-v1` + `remotefsmount/watch_linux.go` | **10/10 PASS** | `aih workspace native --mount-only --ack-experimental` 挂载 Mac APFS 到 AWS `/dev/fuse`；Mac→AWS 创建、就地改写、原子替换、重命名、删除经 FUSE 重读 SHA-256 即时一致；活子目录 `live_dir` 内进程 `getcwd()` 在 Mac 写入及 `topology_changed` 重置后仍保持有效；AWS `/dev/fuse`→Mac APFS 写入、原子替换、重命名在 Mac 端 SHA-256 逐字节一致，且全部 6 条事件准确归因 `aih_remotefs`、`conflicts=0`；`SIGTERM` 正常卸载（`still_mounted=False`），`MountStats` 记录 `watchEvents=19`、`watchInvalidations=13`、`watchDeleteNotifications=2`、`watchResets=1`、`watchFailures=0` |
| **Suite 2 Part C** | Ubuntu Desktop x86_64 (`Linux 7.0`, `ext4`) | `linux-inotify-mutation-v1` | **19/19 PASS** | 真实 `NativeMask` 与成对 `RenameCookie`（`3786670`/`3786690`）；空叶目录删除零 reset；`WriteConflictTracker` 外部覆写单路径隔离与清除；真实 Mac Server 重启保留同一 `generation`（`f27de662-...`）并重放 6 条离线 `ext4` 事件；`ring_overflow`（`seq 5953`）及恢复；根目录替换 `stale_handle`；清理 `DIRS=0 PROCS=0` |
| **Suite 3** | Windows 11 x64 Build 26300 (`NTFS`, 私有 DACL) | `windows-fsnotify-v1` | **20/20 PASS** | `windows-fsnotify-v1` 正反 source 验；create/in-place write/`ReplaceFileW` 原子替换/rename/unlink/子目录 `topology_changed`/空叶目录删除零 reset；`WriteConflictTracker` 实测 RemoteFS 回声 `aih_remotefs`（`createPermissionMode=inherit-native-acl`）、Windows NTFS 开放写句柄内核共享锁保护、释放后以小写 `managed.txt` 外部覆写触发大小写不敏感隔离 `['Managed.txt']` 且小写 `DELETE /conflicts?path=managed.txt` 清零；真实 Mac Server 重启保留同一 `generation`（`7d9921d6-...`）并重放 4 条离线 NTFS 事件（`seq 29->33`）；`ring_overflow`（`seq 2307`）及恢复；Windows `ReadDirectoryChangesW` 句柄物理阻止监控中根目录被替换；清理 `DIRS=0 PROCS=0` |

**回归与静态检查：**
- `go vet`（Darwin ARM64、Linux ARM64 含 `remotefsmount`、Windows AMD64 三端零告警）PASS。
- `go test -count=1 -race ./internal/remoteconnector/... ./internal/adapters/remotefs/... ./internal/adapters/workspaceconnector/... ./internal/runtime/workspaceconnector/... ./internal/runtime/remoteworkspace/... ./cmd/aih/...` PASS。
- `go run ./cmd/provider-manifest --check` 与 `go run ./cmd/provider-lint` PASS。

## 4. 如实边界与非目标说明

- **传输与部署口径：** 本次实测使用隔离 `aih-server` 与 SSH 反向转发（非公网原生 P2P，未改动生产常驻服务）。
- **Linux FUSE 对第三方 watcher 的内核边界：** 如 [2026-12-07 三方观察记录](./2026-12-07-workspace-editor-watch.md) 已实测证明，权威端发生的外部修改会经 RemoteWatch 实时失效 FUSE 缓存（任意重读及 Vim `:checktime` 均立即见权威字节），且 `aih workspace watch` / `WatchSubscription` 为跨平台官方实时事件流；Linux FUSE 内核机制无法向挂载点上的第三方 `inotify`/`GIO monitor` 合成远端改写事件（本机 FUSE 自身发起的写入则正常触发）。
- **有界事件环定位：** `remotefs.Watch` 采用 2,048 条有界事件环，超出时显式发出 `reset: true, resetReason: "ring_overflow"` 要求消费端整树重扫，不宣称无损文件系统审计日志。
- **多 Harness 消费端适配：** 其余 Agent/Harness 各自原生 watcher 消费 `WatchSubscription` 与冲突 UI 展示仍归属 `R07` / `J03` 后续跟踪。

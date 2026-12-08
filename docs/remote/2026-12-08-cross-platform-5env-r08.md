# 2026-12-08 R08 五环境跨平台完整支持（Mac / Windows 11 / Ubuntu Desktop / WSL2 / AWS Linux）闭环验收

- **对应原始需求：** `R08`（Mac、Windows、Ubuntu Desktop、WSL2、AWS Linux 完整支持）· 关联子项：`D08`、`D09`、`D10`、`J02`（含 `J01` 同基线四平台五产物构建核对）
- **结论：** `R08` 推进至 **`已通过（限定范围）`**，`D08`、`D09`、`D10`、`J02` 推进至 **`闭环（限定范围）`**
- **代码基线：** `2dade32ba4decd7228fb40dde2c2cb3c7697c24a`（全部 5 个环境运行同一主线源码新编译产物，`CGO_ENABLED=0 -trimpath -ldflags="-s -w"`）
- **证据目录：** `.test-artifacts/r01-r18-r08-cross-platform/`（`binary_sha256.txt`、`suite1_windows_and_wsl2_results.json`、`suite1_wsl4_recovery_receipt.json`、`suite2_ubuntu_desktop_and_5env_matrix_results.json`、`five_env_matrix_summary.json`、`doctor_*.json`、`windows_wsl_inspect.json`）

## 1. 五环境实机角色拓扑（三 Linux 双角色 + 双桌面权威端）

```mermaid
flowchart LR
  subgraph AUTH["五环境真实原生权威端 (Authority)"]
    MAC["Mac mini M4 (darwin/arm64, APFS, sandbox-exec)"]
    WIN["Windows 11 x64 Build 26300 (NTFS 私有 DACL, WinFsp, Job Object)"]
    WSL["WSL2 Debian 13 (Linux 6.6 x86_64, ext4, bwrap + cgroup v2)"]
    UBU["Ubuntu Desktop MacBookPro12,1 (Linux 7.0 x86_64, ext4, bwrap + cgroup v2)"]
    AWS["AWS Ubuntu 26.04 (Linux 7.0 arm64, ext4, bwrap + cgroup v2)"]
  end

  subgraph FUSE["三 Linux 真实 /dev/fuse 客户端"]
    AWS_C["AWS ARM64 /dev/fuse"]
    UBU_C["Ubuntu Desktop x86_64 /dev/fuse"]
    WSL_C["WSL2 Debian x86_64 /dev/fuse"]
  end

  WIN -->|"NTFS <-> AWS FUSE + 10x 原子替换 + SIGKILL 续写"| AWS_C
  WSL -->|"WSL2 ext4 <-> AWS FUSE + 10x 原子替换 + SIGKILL 续写"| AWS_C
  UBU -->|"Ubuntu ext4 <-> AWS FUSE + 0444/symlink + SIGKILL 续写"| AWS_C
  MAC -->|"Mac APFS <-> Ubuntu Desktop /dev/fuse + 10x 原子替换 + SIGKILL 续写"| UBU_C
  MAC -->|"Mac APFS <-> WSL2 Debian /dev/fuse + 5x 原子替换 + watchFailures=0"| WSL_C
```

## 2. 同基线四平台构建清单（`2dade32ba`）

| 二进制产物 | 目标平台 | SHA-256 |
|---|---|---|
| `aih-darwin-arm64` | macOS ARM64（Mac mini M4） | `12c37975fc86a984e8b6c793b3af43548bc64f188cef0053a320b322c96d7b4b` |
| `aih-server-darwin-arm64` | macOS ARM64 隔离 Server | `91d703334d8690b9e6f77de7fc827a2c39b9e0eac23dcd657545eb7e8a7eb7ae` |
| `aih-linux-arm64` | AWS Ubuntu 26.04 ARM64 | `c5ff26d5193ced91b2850cbb42b5aa767f18517cee65917e6991efa68c36c5e6` |
| `aih-linux-amd64` | Ubuntu Desktop x86_64 & WSL2 Debian 13 x86_64 | `ce81e40434e7d7a90c3232ad4674e3bb9cfa3739f87e720cd1c6e81453d61f70` |
| `aih-windows-amd64.exe` | Windows 11 x64 Build 26300 | `7d33a7d861fb7f996638d372aafcf5080a98fb2b2505a966565dde036e39c37e` |

## 3. 五环境端到端验收结果（合计 18/18 PASS）

所有验收均在独立隔离目录与隔离 `aih-server`（`AIH_ENABLE_NATIVE_WORKSPACE=1`）下真实跨机运行；结束后全部 5 个环境均验证临时目录、挂载与进程归零（`MAC_ZERO_PROCS/DIRS=0`、`AWS_ZERO_PROCS/DIRS=0/MOUNTS=0`、`UBU_ZERO_PROCS/DIRS=0/MOUNTS=0`、`WIN: DIRS=0`、`WSL_DIRS=0/WSL_MOUNTS=0`）。

### 3.1 Suite 1：Windows 11 NTFS（`D08`）与 WSL2 Debian 13 双角色（`D09`）

回执：`suite1_windows_and_wsl2_results.json` + `suite1_wsl4_recovery_receipt.json`（**11/11 全部通过**）

| 编号 | 平台与场景 | 结论 | 关键实证 |
|---|---|---|---|
| `WIN.1` | Windows 11 `doctor` / `storage` / 原生客户端边界 | **PASS** | `doctor` 报告 `windows/amd64`、`healthy=True`、`WinFsp.Launcher running, wsl.exe ready`；`workspace storage` 返回 `native-windows/ntfs`；`workspace native --mount-only` 按平台契约退出 `1` 并提示需要 Linux FUSE |
| `WIN.2` | Windows `workspace wsl list/inspect` 与互操作 fail-closed 门禁 | **PASS** | 枚举 `Debian (WSL 2)`；`inspect` 验证 `drvfsVerified=True`、`workspaceBindProbe=True`、`workspaceFilesystem=9p`、`bubblewrapSandbox=True`；因该发行版开启 Windows interop，返回 `executionBoundaryReady=False` 且 `workspace connect --native --isolated-pty --wsl-distribution Debian` 明确退出 `1` 拒绝 |
| `WIN.3` | Windows 11 NTFS 权威端 ↔ AWS ARM64 `/dev/fuse` 跨机读写、10× 原子替换与 Watch | **PASS** | 未显式开启 `--allow-native-acl-inherit` 时 `0644` 建档按 NTFS ACL 契约安全拒绝 `EOPNOTSUPP`；显式携带 `--allow-native-acl-inherit` 挂载 `fuse.aih-remotefs` 后，Windows 哨兵与 AWS 写回双端 SHA-256 一致、10 次连续 `os.replace` + `fsync` 落盘 NTFS SHA-256 一致、`windows-fsnotify-v1` 归因 `aih_remotefs`、`conflicts=0` |
| `WIN.4` | Windows NTFS 两层写冲突防护 + 跨 Mac Server `SIGKILL` 开放读写 FD 续写 | **PASS** | **第 1 层**：AWS 持有开放写句柄期间，Windows 权威端以 `FILE_SHARE_READ` 独占保护文件，外部 PowerShell 写大小写变体 `Tracked.txt` 被内核直接拦截（`ntfs_excl_blocked=True`）；**第 2 层**：关闭写句柄后外部覆写 `Tracked.txt`，`WriteConflictTracker` 大小写不敏感隔离单路径 `['tracked.txt']` 且 `DELETE .../conflicts` 清除至 `0`（HTTP `200`）；**故障恢复**：开放读 FD + 写 FD 跨越真实 Mac `aih-server` `SIGKILL`（PID `63635`→`64940`）续读续写，Windows 独立 SHA-256 与挂载侧逐字节一致（`b0c9139c...`） |
| `WIN.5` | Windows `--native` 命令边界拒止、干净卸载与标准 Connector 审批执行 | **PASS** | `--native` 无 WSL 绑定下 `workspace.run_command` 返回 HTTP `403` 安全拒止，AWS FUSE 卸载归零（`still_mounted=False`）；标准 Windows Connector（`--approval=all`）经人工审批执行 PowerShell 返回 `rc=0`、`WIN-R08-OK` / `Microsoft Windows NT 10.0.26300.0`，持久化落盘 `permission_broker.db` |
| `WSL.1` | WSL2 Debian `doctor` + `storage`（WSLg 只读别名共存与拒写） | **PASS** | `doctor` 报告 `healthy=True`、`devFuseRW=True`、`bwrap=/usr/bin/bwrap`；`workspace storage` 在 WSLg 只读视图 `/mnt/wslg/distro` 共存下正确放行 `runtime=wsl2 / backend=native-linux / filesystem=ext4`，同时拒绝 `/mnt/wslg/distro` 只读路径（`ro_rc=1`） |
| `WSL.2` | WSL2 Debian `ext4` 权威端 ↔ AWS ARM64 `/dev/fuse` 跨机读写、冲突与 `SIGKILL` 续写 | **PASS** | 委托 cgroup v2 下挂载 `fuse.aih-remotefs`：哨兵 SHA-256 一致、10× 原子替换 SHA-256 一致、`linux-inotify-mutation-v1` 归因 `aih_remotefs`、外部覆写 `ERRNO=11 (EAGAIN)` 与单路径隔离 `['wsl_tracked.txt']`、开放读写 FD 跨 Mac Server `SIGKILL`（PID `64940`→`66495`）续写 SHA-256 一致且正常卸载 |
| `WSL.3` | WSL2 委托 cgroup v2 + `bwrap` 隔离 `RemoteExec` / 策略 `403` / `RemotePTY` / `__job-runner` `SIGKILL` 清理 | **PASS** | `sudo id` 触发 `permissionbroker` 返回 HTTP `403`；审批通过的 `bwrap` `RemoteExec` 返回 `rc=0`、`6.6.87.2-microsoft-standard-WSL2 x86_64` 与 `/workspace`；隔离 `RemotePTY` 返回 `isolated=True` 与 `termination_confirmed`；强杀 `__job-runner` 后 `cancel_owned` 返回 `termination_confirmed` 且 `orphans=0` |
| `WSL.4` | WSL2 崩溃 `Intent` HTTP `409` 阻断与离线全套恢复闭环 | **PASS** | 向 `operations.sqlite3` 注入 pre-`Finish` 未决 `Intent`（`4a33813c...`）后，带租约 `write_status` 返回 HTTP `409 mutation_unresolved`；离线执行 `recovery inspect`（`rangeMatches=True`）→ `ack --accept-uncertain` → `audit` → `journal compact --accept-format-v2` → `journal reclaim --accept-vacuum` 后重启 Connector，带租约 `write_status` 恢复 HTTP `200`、`ready=True` 且包含 `wsl2-native-linux-filesystem-v1` |
| `WSL.5` | **WSL2 Debian x86_64 首次作为真实 `/dev/fuse` 客户端直接挂载 Mac mini M4 APFS** | **PASS** | WSL2 内核 `/dev/fuse` 直接挂载 Mac APFS：Mac 哨兵 SHA-256 一致、5× 原子替换写回 Mac APFS SHA-256 一致、`conflicts=0`、正常卸载（`still_mounted=False`）且卸载统计 `watchFailures=0` |
| `S1.cleanup` | Windows / WSL2 / AWS 清理零残留 | **PASS** | `AWS=0/0 WSL=0/0 WIN=0` |

### 3.2 Suite 2：Ubuntu Desktop x86_64 双角色（`D10`）与五环境统一 `doctor` 矩阵（`J02`）

回执：`suite2_ubuntu_desktop_and_5env_matrix_results.json` + `five_env_matrix_summary.json`（**7/7 PASS**）

| 编号 | 平台与场景 | 结论 | 关键实证 |
|---|---|---|---|
| `UBU.1` | 实体 Ubuntu Desktop x86_64（`MacBookPro12,1`）`doctor` 与 `storage` | **PASS** | `linux/amd64`、`healthy=True`、`devFuseRW=True`、`bwrap` 就绪；`storage` 放行 `native-linux/ext4` 并拒绝 `tmpfs`（`tmpfs_rc=1`） |
| `UBU.2` | Ubuntu Desktop x86_64 权威端 ↔ AWS ARM64 `/dev/fuse` + 委托 `bwrap` `RemoteExec` + `SIGKILL` 续写 | **PASS** | 委托 cgroup v2 下完成 `0444` 只读对象、相对软链放行与越界软链拒绝（`errno=13 EACCES`）、5× 原子替换 SHA-256 一致、`linux-inotify-mutation-v1` 归因 `aih_remotefs`、外部覆写 `ERRNO=11 (EAGAIN)` 隔离清除、`sudo` HTTP `403`、审批 `bwrap` `RemoteExec` 输出 `Linux x86_64` + `/workspace`（`rc=0`）、开放读写 FD 跨 Mac Server `SIGKILL`（PID `70589`→`72959`）续写 SHA-256 一致与正常卸载 |
| `UBU.3` | **实体 Ubuntu Desktop x86_64 首次作为真实 `/dev/fuse` 客户端直接挂载 Mac mini M4 APFS** | **PASS** | Ubuntu Desktop `/dev/fuse` 直接挂载 Mac APFS：Mac 哨兵 SHA-256 一致、10× 原子替换 SHA-256 一致、APFS 仅大小写重命名（`CaseUbu.txt`→`caseubu.txt`）、`conflicts=0`、开放读写 FD 跨越 Mac Server `SIGKILL`（PID `72959`→`73622`）续写 SHA-256 一致与正常卸载 |
| `J02.1` | Mac mini M4 `doctor` 进程身份分辨与原生客户端边界 | **PASS** | 空 Home 报告 `server.reachability=warn`，运行中隔离 Home 报告 `pass` 且精确匹配实时 `pid=73622`；`apfs=True`、`sandboxExec=True`；`workspace native --mount-only` 按契约退出 `1` 并提示 Linux FUSE |
| `J02.2` | AWS Ubuntu ARM64 `doctor` | **PASS** | `linux/arm64`、`healthy=True`、`devFuseRW=True`、`bwrap=/usr/bin/bwrap` |
| `J02.3` | 同基线五环境 `doctor` 汇总矩阵 | **PASS** | 全部 5 套真实环境（Mac `10/2/0`、AWS `8/4/0`、Ubuntu Desktop `9/3/0`、Windows 11 `8/4/0`、WSL2 Debian `9/3/0`）均 `healthy=True`、`fail=0` |
| `S2.cleanup` | AWS / Ubuntu Desktop 清理零残留 | **PASS** | `AWS=0/0 UBU=0/0` |

## 4. 如实边界与非目标说明

- **传输与部署口径：** 本次跨五环境验收均使用隔离 `aih-server` 与 SSH 反向转发（WSL2 经 Windows SSH 跳板转发），非公网原生 P2P（受 `B06` 安全组权限限制），亦未注册生产常驻可写挂载。
- **平台能力明确边界（fail-closed）：**
  - **Linux（AWS ARM64 / Ubuntu Desktop x86_64 / WSL2 Debian x86_64）**：完整支持 **权威端** 与 **`/dev/fuse` 客户端** 双角色及 `bwrap` + 委托 cgroup v2 隔离执行。
  - **macOS（Mac mini M4）与 Windows 11**：完整支持各自原生文件系统（APFS / NTFS）**权威端**、Watch、恢复与命令/终端能力；当前 Go CLI 不在 macOS/Windows 上提供原生 FUSE 客户端挂载入口（执行 `aih workspace native --mount-only` 明确退出 `1` 并引导在权威端运行 `workspace connect --native`）。
  - **Windows 11 NTFS 边界**：明确拒绝 NTFS reparse points / directory junction、`readlink`/`symlink` 与 `link count > 1` 的多硬链接；经 Linux FUSE 挂载 Windows NTFS 执行非私有 POSIX 模式（如 `0644`）建档时，须显式传入 `--allow-native-acl-inherit`；Windows→WSL2 `--isolated-pty --wsl-distribution` 桥接明确要求目标发行版在 `/etc/wsl.conf` 禁用 Windows interop（本轮保持用户发行版原状，未私自修改 `/etc/wsl.conf`）。
- **整机断电与长期稳定性：** 物理断电重启后的 Job Object / cgroup / 挂载恢复与 24h/48h soak 归属 `R17` / `R18`。

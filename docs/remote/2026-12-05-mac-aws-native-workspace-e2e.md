# 2026-12-05 Mac ↔ AWS Native Workspace 真实数据面验收

**结论：隔离环境真实跨设备 E2E 通过；R03 / R04 / R05 / R17 仍为“部分完成”，不代表生产放行。**

## 1. 验收环境

| 角色 | 设备与版本 |
|---|---|
| 权威文件系统 / Connector | Mac mini M4，macOS 27.2.1（Build 26B131），Darwin arm64 |
| RemoteFS 客户端 / Server | AWS ARM64，Ubuntu 26.04.1 LTS，Linux 7.0.0-1018-aws |
| 构建工具 | Mac Go 1.27.4；AWS Go 1.27.3 |
| 测试代码树 | `a7751a2f5888c2a61b5ad9a1d0250a880afae491` |

验收当时 main 为 `b86327e292a9488e2fd46f92445aea8068a8ef80`；差异审计的 main 代码基线为 `55da9e53869b6832bb0169b4b2f73051876495d6`，比测试代码树 `a7751a2` 前进 10 个提交。GitHub compare 显示差异包括 Clipboard E2EE（R15/C08）、文档、Windows 原生边界/原子替换测试及 CI workflow；没有 RemoteFS / Workspace Connector 生产实现代码变更。

Server 与 CLI 在 Mac 上交叉构建为 Linux ARM64，传输后 SHA-256 一致：

- `aih-server`：`7093986bdfd3c1ee38bc1729e5b878c0939d76542103b10da88c3ad2aeda313c`
- `aih`：`fdb20b2150b60f8ff5576de6b1ee180d5f99798599b20bc0ee37012e4f8be243`

## 2. 隔离拓扑与安全边界

- Mac 权威目录是合成测试目录 `/private/tmp/aih-closure-20261205/mac-fixture`，不是项目工作目录。
- AWS 使用独立测试 Server、独立 `AIH_HOME_DIR` 和测试数据库；Server 仅监听 `127.0.0.1:19527/19528`。
- Mac Connector 经 SSH 本地转发连接测试 Server；本轮不是 AIH 原生公网 P2P。
- AWS FUSE 挂载点：`/tmp/aih-closure-20261205/mount3`，类型 `fuse.aih-remotefs`，权限 `rw`。
- Workspace ID：`wc-499a56d6168687e6bc`；Connector ID：`cn-714b42f152e2f036c5`。
- Connector 能力包含 `mountWrite` 与 `mountLeaseRequired`；远程命令执行保持关闭（`command=off`）。
- `AIH_ENABLE_NATIVE_WORKSPACE=1` 仅设置在隔离测试 Server 进程。生产 `com.meadeo.ai_home.service` 保持 active，生产进程的该变量为 unset。
- 默认 AppArmor 策略拒绝在 `/var/tmp` 下挂载；改用允许的 `/tmp` 测试挂载点，没有关闭 AppArmor 或修改策略。
- 未修改生产服务、生产数据库、生产凭据、安全组、防火墙或系统安全策略。

## 3. 实测结果

### 3.1 双向文件数据面

- AWS 读取 Mac APFS 权威目录中的文件。
- AWS 通过 FUSE 创建/写入文件，Mac 原目录出现相同内容。
- Mac 创建/修改文件，AWS 通过 FUSE 读取到相同内容。
- 双端 SHA-256 一致。

### 3.2 文件操作矩阵

以下操作均在真实 AWS Linux FUSE → Mac APFS 数据面执行，全部通过：

| 操作 | 结果 |
|---|---|
| `mkdir` | PASS |
| 创建、写入、追加 | PASS |
| `rename` | PASS |
| `truncate` 后重写 | PASS |
| `chmod 640` | PASS |
| `stat` 读取权限/大小 | PASS |
| `unlink` | PASS |
| `rmdir` | PASS |

### 3.3 fsync 与持久化

AWS 对同一测试文件执行文件 `fsync`，对子目录和 FUSE 根目录分别执行目录 `fsync`：

- 文件大小：11,308 bytes
- SHA-256：`8e103270fc6ba1da15203f7713b9e156683da788dc34729bdb0f0b8c3eaf1ba8`
- 文件 fsync：PASS
- 子目录 fsync：PASS
- FUSE 根目录 fsync：PASS
- Mac APFS 独立读取的 SHA-256 与 AWS 完全一致。

### 3.4 Watch 双向事件

Watch source 为 `darwin-fsnotify-v1`，generation：

`585b68d2-9fd0-4f61-8330-578eb31d46e0`

完成初始 cursor 建立后，连续事件如下：

| Sequence | 变更来源 | 事件 |
|---:|---|---|
| 56 | Mac 创建文件 | `create` |
| 57 | AWS 经 FUSE 创建文件 | `create` |
| 58 | AWS 经 FUSE 写入文件 | `write` |

后两次查询均为 `reset=false`，cursor 连续推进，没有 generation 重置。

### 3.5 AWS 测试 Server 进程重启与同一 FD 恢复

这是本轮关键故障注入：

1. AWS 测试 Server PID `2518604` 被真实 SIGTERM 停止，并重新启动为 PID `2519583`。
2. Mac Connector 自动重连；Workspace ID 和 Connector ID 保持不变，Session ID 更新。
3. AWS FUSE mount 进程 PID `2516522` 与原挂载点保持运行。
4. Server 停止前，AWS Python 进程打开 `held-fd-across-server-restart.txt`，写入并 fsync，然后保持同一个文件描述符打开。
5. Server 重启、Connector 恢复后，原 Python 进程通过**同一个未关闭的 FD**继续追加、fsync、seek、read。
6. 进程回读内容为：

```text
before-server-restart
after-server-restart
```

- 文件大小：43 bytes
- SHA-256：`6502a17b535e61f97209603cdf81df2947b79077b058ec60d9d19938d7ca97ac`
- 同一 FD 跨 Server 进程重启继续读写：PASS
- Mac APFS 独立读取的内容、大小和 SHA-256 全部一致。
- 重启后再打开新文件并经 FUSE 写入也通过；Mac 侧 SHA-256 为 `0285e761e81476b5b0fb236414897bde40f3f159d4082badcf6ea10387561c74`。

## 4. 失败注入与测试限制

- 测试期间曾主动终止临时 SSH 转发器；Connector 按退避策略重连。Connector 离线时，Server 对未派发的挂载操作返回 `MountNotDispatched`（HTTP 503），不会把该请求伪报为已提交。
- 临时转发器随后改为每个新连接重新建立 SSH 通道，Connector 恢复后继续测试。该转发器只存在于 `/private/tmp`，没有改动仓库代码。
- 本轮验证的是 SSH 转发路径，不是公网 P2P、QUIC 直连或 Relay 自动择优。
- 未测试 Windows NTFS、WSL2、Ubuntu Desktop、symlink/ACL/原子替换完整矩阵、多个独立写者竞争、磁盘满、整机掉电、FUSE 客户端自身崩溃和 24/48 小时 soak。
- 没有调用 AGY 或其他 Harness 的真实模型推理；本轮是 Connector/FUSE 数据面和 CLI 驱动验收，不等同于 R07 多 Harness 真实 Agent 闭环。

## 5. 对原始需求的影响

| 需求 | 本轮新增证据 | 状态 |
|---|---|---|
| R03：AWS Agent 使用 Mac 权威目录、非 Mirror | 真实跨设备 APFS ↔ Linux FUSE 读写 | 部分完成 |
| R04：RemoteFS 读写、目录语义、持久化 | 文件操作矩阵、文件/目录 fsync、同一 FD 跨测试 Server 重启 | 部分完成 |
| R05：RemoteWatch 双向可见 | Mac 与 AWS 变更均通过 Connector Watch 到达对端 | 部分完成 |
| R17：断线/进程重启后的恢复 | Connector 重新连接、同一 FUSE mount 与同一打开 FD 跨隔离 Server 进程重启继续读写 | 部分完成 |

**不能升级为“已完成”的原因：** 这仍是隔离测试 Server、SSH 转发和合成目录；生产可写挂载、Windows/WSL/Ubuntu Desktop 权威端、并发写一致性、掉电/磁盘故障和长时恢复仍未验收。R03 / R04 / R05 / R17 继续保持“部分完成”。

## 6. 2026-12-05 SSH 转发中断后的原挂载恢复补验

- 隔离测试转发器在清理时被误停，期间出现 `Transport endpoint is not connected`；恢复的是 Mac 侧本地 SSH 正向转发（`127.0.0.1:29527` → AWS `127.0.0.1:19527`），并非公网 P2P。
- 经用户授权重新启动转发器后，AWS 原测试 Server PID `2519583` 保持运行，原 Workspace `wc-499a56d6168687e6bc`、Connector `cn-714b42f152e2f036c5` 恢复 online，Session 更新为 `ss-de64734f559f7588bf58220b58b835d7`。
- 原 `/tmp/aih-closure-20261205/mount3` 仍是 `fuse.aih-remotefs`、`rw`，未重新挂载；`stat` 成功，原 durable.bin 大小 11308 bytes、mode 0640，SHA-256 `8e103270fc6ba1da15203f7713b9e156683da788dc34729bdb0f0b8c3eaf1ba8` 与第 3.3 节一致。
- 已通过 `rmdir` 安全清理上轮遗留的空并发测试目录。六写者、1200 条追加记录的实际测试尚未执行，Windows 主机及 WSL2 E2E 仍未执行；不升级 R04/R08/R17 的完成状态。保留当前有效转发器及测试挂载，避免清理误断活跃测试链路。

## 7. 2026-12-06 六写者并发实测与 Windows 主机预检（KST）

测试仍使用 `a7751a2` 的隔离 AWS Linux FUSE / Mac APFS 数据面，经 SSH 转发，未变更生产服务或写入门禁。

| 实测项目 | 结果 | 证据 |
|---|---|---|
| 6 个独立线程，同时 `O_APPEND` 打开同一文件，每线程 200 条 | FAIL（目标未达） | 进程 76039，运行 85.53s，`os.open` 返回 EAGAIN；Mac 权威端最终仅 worker 00 的 200/1200 条，200 条无重复 |
| 6 个独立线程，各自文件，分批追加 200 条、文件 fsync、rename、chmod、精确内容回读 | PASS | 进程 81569，6/6，1200/1200 条，目录 fsync PASS，工作负载 66.527s |
| Mac APFS 独立核验六个文件 | PASS | 进程 82361，1200/1200 条唯一记录，6/6 SHA-256 与 AWS FUSE 输出一致 |
| 用户 Windows 真机 SSH / 基础环境检查 | PASS（仅预检） | 已授权进程 75972，exit 0；Windows 11 x64 build 26300、C 盘剩余 51,150,102,528 bytes、WinFsp.Launcher/sshd Running、WSL2 默认、Debian 可见 |
| Windows NTFS Connector / FUSE 双向数据面 | 尚未验收 | 下一步传输已交叉构建的 CLI，独立临时目录；本次未执行二进制传输、启动 Connector 或 WSL guest |

失败文件 Mac APFS SHA-256: `ffb173b6d0be89c632d23e79b55629ff7f12c6610a96285795eaef2276582492`。成功的六个独立文件 SHA-256（AWS 与 Mac 一致，按 0..5）：

```text
c546b643169e26848caf260ad296208d03b7dacfd1d9ab496eeaac45bb9c11d7
c5f50a9c07a7eadc5fef112e19efc7458afb796ffbc6a120be3d01a1e2bb80dc
dedde8f27c4a14b964f6abe7e8da7d144a402fdf74eff480a03f1b0b71abed4e
a2f3cb1b45fb40c4e65deca0ed65bb47713e72c95fd3d66f942f2f5919c12cc4
2c70d1247a9a1292303686d3a900032405c284eee1daf086e932ad2cd021485d
049424f30b8f14e551af412a364d394d17e0fe2b286a1a9a8f42755b8a9955f9
```

**源码核对（main `7714f2d`）：** `remotefsmount/mount_linux.go` 将 `CodeVersionConflict` 映射为 EAGAIN；`write_linux.go` 的 openWriter 在 lookup 后携带具体版本执行 openWrite；`remotefs/write_handle_unix.go` 的 OpenWritable/checkWriter 严格校验版本，WriteHandle 依据该 descriptor 的 expected version 记录 journal 并验证实际 append offset 与最终大小。因此当前行为符合既有文档对独立过期写句柄的限制，不代表透明多写者 POSIX 追加已实现。此次没有记录失败 RPC 的原始 protocol code，不能断言具体冲突发生于哪个服务端检查。不能取消版本保护、盲目重放或把独立文件测试当作共享文件测试。后续需要同一 authority 下可证明的协作写者顺序、journal/Outcome 与重连一致性，以及任意外部写入的 fail-closed 边界和真实复验。

R04/R08/R17 保持部分完成；R16 尚未完成同条件性能对照。保留两个小型隔离数据目录及有效测试链路供复验，未改动其他 agent worktree；没有新增或修改生产代码。

## 8. 2026-12-06 协作追加实现与分段真机复验（KST）

- 源码 PR [#53](https://github.com/madou1217/ai_home/pull/53)，head `6aeb08f`，尚未合并。Unix authority 在同一真实路径、parent identity、完全相同 preimage 的 live append descriptors 间，仅于已校验追加、fsync、终态 Journal 持久化后传播版本；仍验证 peer descriptor，不自动重放，不改变非 append 写者、Windows 独占写和 reconnect 严格 witness。Linux FUSE fresh lookup/open 与本挂载 mutation 串行，明确 EAGAIN 有界重试；旧 descriptor 恢复不使用此路径。
- 在 Mac M4 独立 worktree `a7751a2` + PR 精确两文件 patch 成功编译 Darwin ARM64 CLI 和 Linux ARM64 CLI，改动 blob 与 PR head 一致（`68d2937e2f81b77bbe29706df820f07bdda14b31` / `87366af57b55385a36f011a75c5c91a8fb951e98`）；并非完整 main tree build。Darwin SHA-256 `dc1aeb0e529abfae17426a2e56357c814b7e8b64c120aa42505b2e6d0cdf6776`；Linux SHA-256 `a2e9fc4539c7137333e3b6aba68c7bdf117a91ee97f3151c16980187df2c24ca`。PR Go Tests run 47555384058（Windows/Linux build/test/vet PASS）、Web Build 47555384090、Provider Contract 47555384151 PASS；relocated dirs matrix 按路径范围跳过。
- 新 Mac Connector `coappend-fixture-20261206` / Workspace `wc-1d9698f4c88d8fc021` 在原隔离 AWS Server 上单独上线，no-command。旧 AWS FUSE client 实际挂载新 Mac APFS authority 到 `/tmp/aih-closure-20261205/coappend-authority-only`。顺序预打开六个 O_APPEND FD 后，6 个线程分别并发追加 200 条，每 10 条一批 syscall。1200/1200 条均唯一、每写者 200、文件 fsync/目录 fsync PASS、42.706s。AWS/Mac 独立 SHA-256 均为 `5b05797440689cd3be7305bdd2b83b0e4a2031e17a183c7834382b5c64591654`（46577/47183 进程 exit 0）。
- 旧非 append 写句柄在协作追加之后尝试覆盖：EAGAIN，原始与追加内容完整（47289 exit 0）。外部 APFS 写者的第一次双端协调在 45s 等待 marker 超时（47443），未获得冲突保护结论；不将其归因于 Watch 缺陷。新协调测试待执行确认。
- 新 Linux FUSE 二进制传输至隔离 AWS 目录待用户确认；真正同时 open、原逐条写入工作负载、非协作外部写者、跨 session 多写者恢复均未完成。Windows 预检已通过，但之前传输 CLI 无执行回执。保留本次活跃隔离 Connector/mount、待合并 patch worktree 和必要证据，不清理其他 agent 状态。R04/R08/R17 保持部分完成；生产未变更。

**外部写者冲突复验通过（2026-12-06 KST）：** AWS 真机 FUSE 两个 O_APPEND FD 预先打开，写入就绪 marker 后，由 Mac APFS 原生文件操作将 `ORIGINAL\n` 改为等长 `EXTERNAL\n`、fsync 并创建 done marker。AWS 两个过期句柄分别尝试追加，均 EAGAIN，最终读回 `EXTERNAL\n`，无旧数据覆盖。AWS PID 49180 exit 0 / 53.13s，Mac PID 49627 exit 0。替代第一次协调超时的未决结果。仍使用旧 FUSE 客户端 + 新 Mac authority；新 FUSE 完整同时打开/逐条追加、跨 session 多写者恢复及 Windows NTFS 真机仍未验。此结论仅覆盖已观察的等长外部修改，不证明任意外部写者竞态安全。

## 9. 2026-12-06 完整六写者并发、Server SIGKILL 恢复、Git/原子保存压缩与多平台权威端验收

本轮在四台物理设备（Mac mini M4 APFS、AWS Ubuntu 26.04.1 ARM64 Linux 7.0 `/dev/fuse`、Ubuntu Desktop x86_64 ext4、Windows 11 x64 Build 26300 NTFS）上，使用完整新版代码树（最终交付基线 `06270f4f6`，含 PR #54 修复、P02 RemoteFS 加固、20 项安全审查修复及 3 项真机 POSIX/FUSE 缺陷修复）完成全量跨设备数据面验收，隔离临时端口、未改动生产服务与安全组。所有原始日志与 JSON 证据归档于 `.test-artifacts/r01-r18-delivery-20261206/`。

### 9.1 Mac APFS ↔ AWS ARM64 `/dev/fuse` 六大真机门禁（Suite 1 / 1B / 1E）

| 门禁 | 实测项目 | 结果 | 关键证据与核验数据 |
|---|---|---|---|
| Gate 1（#54） | 6 个并发线程同时打开并逐条无批量 `O_APPEND` 写同一文件（每线程 200 条） | **PASS** | `suite1-mac-aws-fuse-e2e.log`：`1200/1200` 唯一记录，`404.30s`，AWS 与 Mac APFS 独立 SHA-256 均为 `f247d4508bb5c64b6209e5cba4a1af132428d6b814b243329cea9b5018afcd16` |
| Gate 2（R17） | 保持同一 6 个打开 FD，`SIGKILL` 隔离 AWS Server 并重启，继续每线程追加 20 条 | **PASS** | AWS Server PID `2751893`→`2761563`，Session `ss-d2dfa94d...`→`ss-3879a098...`；最终 `1320/1320` 唯一记录（`486.57s`），双端 SHA-256 均为 `3b38648524fb901a8a66e501bcfa0c5ff3364417da047c057b9fed68ef29a8c3` |
| Gate 3（冲突） | Mac APFS 外部等长覆写为 `EXTERNAL` 后，旧 FD 连续两次写入 | **PASS** | `attempt1: ERRNO=11(EAGAIN)`、`attempt2: ERRNO=11(EAGAIN)`，Mac 内容保持 `EXTERNAL` 不被覆写 |
| Gate 4a（压缩） | 6 线程共 270 次原子替换（超过旧 256 quarantine 上限） | **PASS** | `suite1e-git-and-270atomic-06270f4f6.log`：`ATOMIC_270_PASS`（`1245.69s`），6/6 终值 `w0..w5-gen-0044` Mac 核验一致；Mac `state/namespace-retained` 仅剩 **220** 项（验证在线压缩低于 256 上限） |
| Gate 4b（Git + 安全） | 链式 symlink 逃逸拒绝 + `cd` + `git init`/`config`/`add`/2×`commit` + Mac `git fsck --full` | **PASS** | `SYMLINK_ESCAPE_REJECTED_PASS`；`git init`（`cwd=.../gitproj`）、`config`、`add`（`0444` loose object）、`commit 1`（`dbfc92f`）、`commit 2`（`5b86e93`）全过；Mac APFS 独立 `git fsck --full` 零错零警 |
| Gate 4c（Darwin 语义） | `futimens` 精确时间戳、`chmod 640`、APFS 仅大小写重命名、相对 symlink | **PASS** | `suite1b-mac-aws-fuse-gates456.log`：`CaseFile.txt` mode `640`、`mtime=2026-01-15T18:20:30Z`、`atime=2026-02-20T19:22:33Z`、`link-rel.txt -> CaseFile.txt` 双端一致 |
| Gate 5（R05 Watch） | RemoteWatch 双向事件、子目录删除与 FUSE 读缓存失效 | **PASS** | `darwin-fsnotify-v1` seq 9/10/13/15 + 缓存 `mac-cache-check-v2`→`v3` 实时可见；AWS Linux 7.0 真实 `/dev/fuse` 内核 `-race`（`AIH_TEST_FUSE_MOUNT=1`）`TestWatchedFUSEKernelInvalidationRoundTrip` 0.07s PASS |
| Gate 6（R16 对照） | 活 FUSE 挂载 `aih bench fs` vs 同链路 SSH ControlMaster 对照 | **如实记录（未超越 SSH）** | 零 TTL FUSE（305ms 悉尼 SSH 转发）：`statCold` p50 `2238ms`/p95 `2556ms`/p99 `2622ms`、`dirEnum`(20) p50 `1944ms`、`write4kFsync` p50 `3939ms`、`read4k` p50 `2365ms`、`seq 2MiB` W=`0.087`/R=`0.031 MiB/s`（SHA-256 `0c115d64...` `integrityOk:true`）、`atomicSave` p50 `13545ms`；并发 4×512KiB 遇真实 WS 断连 15.3s 安全返回 `EIO`。同链路 SSH ControlMaster：`stat` p50 `621.65ms`、`2MiB` W=`0.317`/R=`0.535 MiB/s`。根因为零 TTL 路径逐级 `MountLookup` 串行往返 |

### 9.2 真机 Git 测试发现并闭环的三项实战缺陷

1. **路径级 `chmod/times` 导致同租约存活写描述符误报冲突（`5d0988e2d`、`a73401e1c`）：** `git` 打开 `.git/config.lock` 后调用路径级 `fchmodat`，旧逻辑未推进同租约存活 `writeDescriptor.expected`，导致随后的 `write()` 返回 `EAGAIN` 并触发 `xwrite()` 死循环。已实装带 `applied` 重放守卫的 `advanceMetadataPeers`（严格限定同 scope、同 path/parentIdentity、同 Identity/Size、精确前驱版本）。
2. **断连重开时客户端写描述符未同步 metadata witness（`4d694c516`）：** 若在 `fchmodat` 与 `write` 之间发生真实 WebSocket 断连重连，`reopenLocked` 会发送旧的 pre-chmod 版本触发 `OpenWritable` `CodeVersionConflict`。已在 `remotefsmount` 增加严格受 `v.mutationMu` 保护的 `writeWitnesses` 与 `acceptMetadataWitness`。
3. **Watch reset/create 误撤活目录 dentry 破坏 Linux `getcwd()`（`06270f4f6`）：** `mkdir gitproj` 触发 Darwin `topology_changed` reset 后，`watch_linux.go` 对活目录调用 `FUSE_NOTIFY_INVAL_ENTRY`，导致 Linux VFS unhash 该目录 dentry，使目录内 `git` 的 `getcwd()` 返回 `ENOENT`。已修正为对活目录仅调用 `NotifyContent(0, 0)`（零 `EntryTimeout` 仍按需重验 lookup），仅对文件/符号链接/已删或身份已替换的目录执行 `NotifyEntry`/`NotifyDelete`。

### 9.3 多平台权威端真机验收（Suite 4 / 4B / 6）

- **Ubuntu Desktop x86_64 (`ext4`) ↔ AWS ARM64 `/dev/fuse`（Suite 4，D10）：** `suite4-windows-ubuntu-authority-fuse-e2e.log`，Workspace `wc-f656c100bc6d620e4d`，AWS 读入 Ubuntu 种子文件并回写 `aws-to-ubuntu.txt`，双端独立 SHA-256 均为 `32b3ea0228d8eba0a00e1a3b92e4f6d3116dd376af54ff6fc644088d4cdea7f0`。
- **Windows 11 x64 Build 26300 (`NTFS`) ↔ AWS ARM64 `/dev/fuse`（Suite 4B，D08）：** `suite4b-windows11-ntfs-authority-fuse-e2e.log`，私有 DACL（`icacls /inheritance:r`）目录上线 Workspace `wc-78dba8601b85dc7f50`，AWS 通过 `/dev/fuse` 完成双向读写、10× NTFS 原子替换 + 文件/目录 fsync，双端 SHA-256 均为 `f57866130114fe74165125bca52f3b0031df53a8796d5d57d70918945640c450`；`windows-fsnotify-v1` Watch 实时送达 seq 50–51（`create`/`write`，`reset=false`）；Windows 11 原生 `remotefs`/`workspaceconnector`/`networkfabric` 回归全部 PASS。
- **收紧版 macOS SBPL 隔离 PTY（Post-Security-Fix，`post-security-fix-live-checks.log`）：** 移除 `/dev/ttys*` 通配后的 `sandbox-exec` 配置经真实人工审批门禁（`ap-f12497899e75bf8362`）成功执行 `uname -a`（`isolated:true, end:146, exitCode:0, leftover pty-scratch: 0`）。
- **剩余边界（未宣称闭环）：** 生产可写挂载未注册；实验性零 TTL FUSE 尚未超越 SSH 延迟/吞吐；Windows authority 仍对 NTFS reparse/symlink/hardlink fail-closed；WSL2 原生权威端 FUSE、真实掉电与 24/48h soak 仍待后续专项验证。

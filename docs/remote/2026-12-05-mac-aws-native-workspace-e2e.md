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

## 9. 2026-12-06 同挂载协作追加的 Session 恢复见证

基线：远端 main `0dfb8b36b`；本分支保留 PR #53 的两文件实现并扩展协议/客户端恢复。尚未合并。

- Authority 在已验证追加字节、fsync、终态 Journal 记录中返回 `appendPrevious`，与新版本一起持久化；旧响应缺少此字段时不传播 peer 见证。
- FUSE 同一挂载、同路径、同父目录及文件身份的活跃 append 描述符，仅依据匹配 operation ID 的 committed 回执及完全匹配的前版本推进内存见证。串行化回执处理、打开、重绑和释放；不以新 lookup 版本替代旧描述符见证，EAGAIN 后禁止自动复活，未知结果保持原有拒绝门禁。
- 范围：FUSE 进程存活、同挂载且已观察连续协作回执；不承诺跨挂载、FUSE 进程重启、遗漏回执、任意外部竞态或 Windows 多写者恢复。非协作变更仍需严格匹配 authority 版本。
- Mac mini M4 / Go 1.27.4：真实 APFS 私有 scratch、生产 Mutator/Authority/SQLite Journal 接口（无 mock），六写者 Session reset 前后各 60 条，120/120 唯一记录，120 条前后版本链及 Journal 重开回执全部一致。旧句柄返回 STALE、原操作 ID 为 unknown；等长原生外部修改后旧见证 EAGAIN、外部字节保全。原生探针 exit 0（PID 77819，9.65s），SHA-256 `d3c28140f9296660130b68a5725997f6bad87e6ff7f5d1cbc62f784a7b59b158`。
- 目标模块 Darwin ARM64 build、Mac 原生现有四包回归/vet、Linux ARM64 cross-build/vet、Windows AMD64 cross-build 均 PASS。证据 `.test-artifacts/append-session-witness-20261206/{build-validation,native-probe}.log`；一过性 native probe 不进入版本库。
- 源码自审通过限定范围（锁顺序、同身份/路径/前像匹配、仅 committed 结果推进、旧协议退化、无盲重放）；未获独立 reviewer 结论。新 FUSE 客户端真实 AWS↔Mac 同 FD 多写者断线、完整 1200 条同时打开逐条写入及用户 Windows/WSL 真机仍未通过，不允许据本次 APFS probe 合并放行。R04/R08/R17 保持部分完成；未改生产。

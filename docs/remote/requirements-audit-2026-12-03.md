# 原始需求核对：完成了什么，还缺什么

**基准：2026-12-03 · 对照原始设计、主分支文档和真实验收记录**

本报告先看最初要解决的问题，再检查代码和测试。不是按最近写了多少代码来计算完成度。

## 1. 最初的目标

### 远程开发（2026-11-22、2026-11-29）

- 项目文件留在 Mac；AWS 上运行 AIH、Provider 账号、模型和 Agent。
- AWS Agent 直接访问 Mac 的真实项目目录。
- 不以 Mirror、整目录复制、后台 rsync 或双端冲突合并作为默认实现。
- Agent 原生文件工具能读写项目；需要 Mac 工具链的命令在 Mac 执行。
- 文件变化双向可见；网络中断后可以恢复，不重复执行不确定的写操作。
- 这套能力必须是多 Agent / Multi-Harness 通用基础设施，不能只为 AGY 定制。

### 网络基础设施（2026-11-22 至 2026-11-30）

- 复用 Mac、Windows、Linux、AWS 已有网络和 SSH 连接。
- 统一设备身份、配对、授权、传输路径和路径证据。
- 供应商无关的 P2P；区分真正直连、对等中继、DERP、中继隧道和未知路径。
- 代理借用必须保护远端管理密钥，连接失败时安全失败。
- 跨设备加密剪贴板，支持 LAN、跨协议传输、文本优先和大文件分块。
- 逐步接入 SSH、Tailscale、WireGuard、LAN、QUIC 和受控 Relay；不能把 SSH 隧道冒充原生 UDP P2P。

## 2. 状态说明

- **已通过（限定范围）**：对应设备、版本和场景有真实测试证据。
- **部分完成**：核心代码或部分真机流程通过，但仍有明确缺口。
- **待开发**：原始能力尚未完整实现。
- **待验收**：代码存在，但缺少目标平台/故障场景的真实验证。
- **外部阻塞**：缺少设备网络、管理员权限或上游条件。
- **待复核**：有历史记录，但并行开发后尚未对当前主线复验。

“编译通过”只证明代码可构建；“同机多进程通过”不等于跨物理设备；“经过 SSH/Relay”不等于 P2P；“Agent 协议启动”不等于真实模型推理。

## 3. 原始需求追踪表

| ID | 原始需求 | 当前结论 | 证据与未完成事项 |
|---|---|---|---|
| R01 | 统一远程执行目标：Server、Workspace、Harness、Provider、账号、模型 | 已通过（限定范围） | 12-06：完成过滤前分页（filter-before-expand）、实时 preflight 探测、准确能力矩阵与 Fabric 客户端挂钩（`186220f8b`、`58d43925a`）；CLI/API/WebUI 在隔离与本机 Server 实测通过，4 页真实无头 Chrome 视觉审计 PASS；全 13 Harness × 全平台组合仍持续扩充。 **12-07 复核。** CLI 和 WebUI 可搜索首屏以外的目标。相同 Workspace ID 的远端根目录变更后，旧绑定在刷新和重载后仍返回 422。Chrome 实测旧端兼容，以及 Connector 断开和重连。[目标选择与预检](./2026-12-07-execution-targets.md) 桌面与窄屏 WebUI 中，Claude、Codex 终端绑定所选工作区、Connector、账号和模型。[Connector 终端实测](./2026-12-07-connector-agent-terminal.md) |
| R02 | 本地 Workspace Connector：授权目录、文件工具、命令、后台 Job、审批 | 已通过（限定范围） | Enrollment、WebSocket、文件 RPC、Job、审批与 Codex/Claude MCP 通道于 12-06/12-07 验过部分路径；**12-08 完成代码闭环与四平台实机验收**：① 真实运行 Connector 接入按工作区隔离的持久化 SQLite `permissionbroker`（WAL + 不可变审计触发器 + 撤销即吊销本地未决授权 + `permission_denied` HTTP 403）；② 工作区撤销（`DELETE .../workspace-connectors/{id}` / `aih workspace revoke`）通过 `OnRevoke` 即时停止全部活跃 `connector-ai:` 终端、删除 `connector-tools-*.json` 并将 `remotesessions` 置 `stopped`；③ MCP 桥接扩展至 4 Harness（`codex`、`claude`、`codebuddy`、`codebuddycn`，补齐 CodeBuddy `ToolSearch,DeferExecuteTool` 延迟加载与 `X-AIH-Remote-Session` 用量归集）。实测通过：本机 Mac 44/44（一次性 code 防复用、`version_conflict`、路径穿越/软链/`cwd`/`sudo`/`.env` fail-closed、`--approval=all`/`destructive` 跨 `SIGKILL` 重连持久化与重放拒绝、`start_job`/`watch_job`/`interrupt_job` 跨重连续传与零孤儿）；4 路桥接 + CodeBuddy CN（`glm-5.3-flash`，40,016 tok）与 Claude（`MiniMax-M3.1-Flash`）真实推理 MCP 读写 + 跨工作区 tool token 401 + 即时撤销清零 + 无头 Chrome `/ui/ssh-hosts` 视觉审计 PASS（21/21）；Mac ARM64 / AWS ARM64 / Ubuntu x86_64 / Windows 11 x64 四真机 enroll→SHA-256 读写→越界拦截→审批命令+SQLite broker→撤销零残留全通过（19/19）。限定范围：隔离 Server + SSH 反向转发；其余 Harness 原生 MCP 桥接与 Windows NTFS symlink/hardlink fail-closed 边界保留。[R02 闭环验收](./2026-12-08-workspace-connector-r02.md) · [Connector 终端实测](./2026-12-07-connector-agent-terminal.md) |
| R03 | AWS Agent 直接开发 Mac 项目，不做 Mirror | 已通过（限定范围） | 结合 12-06 非 Mirror 数据面并发（6 写者 1200→1320 + 270 次原子替换压缩 + 链式 symlink 拒绝）与 12-07 Codex 原生检查点实证，**12-08 完成 3 处生产缺陷修复与跨物理机双套件全流程闭环验收**：① 修复 `ManagedHook` 卸载删除空 `.agents/` 目录时复用 unlink 前陈旧父目录元数据导致 `version_conflict` 与误隔离（`hook_lifecycle_linux.go`）；② 将原生远端零 TTL FUSE 工作区 ACP 默认握手预算从 `120s` 提至 `300s`（`session_linux.go`）；③ 修复 `hub.go` `Connection.Send` 将单次 HTTP RPC `ctx` 传入共享 `coder/websocket` `ws.Write` 导致 `/exit` 取消后台请求时撕毁健康 WebSocket 的竞态缺陷；④ **Suite 1（Mac APFS ↔ AWS ARM64 `/dev/fuse` 非 Mirror 数据面 + Git + Watch + 故障恢复）**：`fuse.aih-remotefs` 零镜像直读 Mac 独占哨兵 SHA-256、双向变更可见且写回归因 `aih_remotefs`（`conflicts=0`）、外部覆写 `EAGAIN` 单路径隔离与清除、挂载点真实 `git add`/`git commit` 与 Mac `git fsck --full --strict`（`HEAD=889ca06d24e7`，RC=0）、以及会话中途真实 `SIGKILL` Mac `aih-server`（PID `75832`→`78815`）后同未关闭读写 FD 零重复续写与正常卸载（停服期间 `watchFailures=14` 自动恢复如实保留）；⑤ **Suite 2（AWS 多 Harness 真实推理同 Mac 项目接力开发，6/6 PASS）**：AWS 真实 **`AGY 1.5.20`**（`acct_0ea957d4866d74953fcd`，`gemini-4-neon-low`）经 `/dev/fuse` 改写 Mac APFS C 项目并经 `.agents/hooks.json` + 人工 `APPROVE` 在 Mac 编译出真实 Darwin ARM64 Mach-O（`AGY-CANARY-0A66B13D7F mul_add=47`，`Darwin arm64`），第 2 轮 `touch denied_marker.txt` 被人工 **`DENY`** 阻断，`/exit` 退出码 `rc=0` 且 `.agents/` 完整卸载、`conflicts=0`、`broker_audit=3`、`watchFailures=0`；随后同一 Mac 仓库交由 AWS 真实 **`Codex 0.174.0`**（`acct_f543b2bf61e6241b1f72`，`gpt-6.2-sol`）接力开发 `--tag` 生成第 2 个 Mach-O（`Turns=1`/`Dirty=False`），在真实重启 Mac `aih-server`（PID `22936`→`29203`）并写入新 Mac 文件后由全新 AWS Codex 进程 `--codex-resume` 精确续接、回忆首轮标记并生成第 3 个 Mach-O（`Turns=2`/`Dirty=False`/`rollout_sha_match=True`/Mac `git fsck` RC=0/`conflicts=0`/`DIRS=0 PROCS=0`）。限定范围：隔离 Server + SSH 反向转发（非公网原生 P2P，受 B06 限制）、实验性零 TTL 挂载（未生产注册，重型命令经 `RemoteExec` 在 Mac 执行）、多 Harness 全矩阵归属 R07、物理掉电与长跑 soak 归属 R17。[R03 闭环验收](./2026-12-08-aws-agent-mac-dev-r03.md) · [AWS Codex 真机回执](./2026-12-07-codex-native-fuse.md) |
| R04 | RemoteFS：真实读写、原子保存、目录/链接语义和安全恢复 | 已通过（限定范围） | 12-04 至 12-07 已完成 Linux FUSE 目录 `NodeFsyncer`、nsfs 修复（`D11`）、PR #22/#25/#32/#35/#37/#42/#45/#51/#52/#54 合并、6 并发写者 1200→1320 + Server `SIGKILL` 续写、270 次并发原子替换在线 quarantine 压缩、真实 `git` 仓库 `git fsck --full` 及 WSL2 Debian `ext4` ↔ AWS `/dev/fuse` 实测；**12-08 完成管理面状态码修正与四物理机 + 跨机 `/dev/fuse` 全生命周期闭环验收（68/68 PASS）**：① 在 `webuiworkspaceconnectorapi/handler.go` 将 `CodeMutationUnresolved` / `CodeRemoteExecUnresolved` 映射为 HTTP `409 Conflict`（取代原先 `500`）；② **Mac mini M4 APFS（23/23）**：`aih workspace storage` 预检、600 项分页 `list`、`lookup_batch.v1`、随机 `pread`+`pread_conditional.v1`、逃逸软链与只读/缺租约拒写、`create`/`write`/`append`/`fsync`/`truncate`/`chmod`/`times`/相对软链/APFS 仅大小写重命名/原子替换/非空 `rmdir`、同 ID 幂等重放与异载 `409`、双租约退休、崩溃 `Intent` 返回 HTTP `409 mutation_unresolved` 阻断、离线 `recovery inspect|ack|audit` + `retained list|inspect|restore|purge` + `journal stats|compact|reclaim` 后写门禁重开且原 `intent` 不重放；③ **AWS Ubuntu ARM64 `ext4`（12/12）+ Ubuntu Desktop x86_64 `ext4`（12/12）**：放行 `ext4` 拒绝 `tmpfs`、`native-linux-local-filesystem-v1` 读写/原子替换/软链边界、幂等与冲突、崩溃 `Intent` HTTP `409` 阻断及全套离线恢复/压缩；④ **跨机 Mac APFS ↔ AWS `/dev/fuse`（6/6）**：`0444` 只读对象、相对软链与逃逸 `EACCES`、APFS 仅大小写重命名、20× 原子替换 + 文件/目录/根目录 `fsync`、4 写者并发 `O_APPEND` 160/160 唯一行、外部等长覆写 `EAGAIN`、**开放读写 FD 跨真实 Mac Server `SIGKILL`（PID `19563`→`25533`）续传且 Mac SHA-256 一致**与正常卸载；⑤ **Windows 11 x64 Build 26300 NTFS（15/15）**：550 项分页 + 条件读、Junction/多硬链接/`readlink`/`symlink` 全部 fail-closed（外部哨兵完好）、`inherit-native-acl`/`private-native-acl`、`ReadOnly` 属性、提权管理员属主 `private-acl` 拒绝 `permission_denied` 与当前 `TokenUser` 属主收紧至 `private-protected` + 幂等、15× NTFS `ReplaceAtomicDestination` 原子替换 SHA-256 一致、幂等与冲突、崩溃 `Intent` HTTP `409` 阻断及原生 Windows 离线 `recovery`/`retained restore`/`journal compact|reclaim` 闭环。限定范围：隔离 Server + SSH 转发、非生产可写挂载注册；Windows 明确对 reparse/symlink/hardlink fail-closed；物理掉电重启与 24/48h soak 归属 R17。[R04 闭环验收](./2026-12-08-remotefs-r04.md) · [目录 fsync 验收](./2026-12-04-remotefs-directory-fsync.md) · [Journal 重启安全验收](./2026-12-04-journal-restart-recovery.md) |
| R05 | RemoteWatch：文件变化双向实时可见 | 已通过（限定范围） | 12-04 至 12-07 已完成三平台原生 Watch 后端、Linux `/dev/fuse` 缓存失效与 WSL2/GIO/Vim 边界实测；**12-08 完成实时 `WriteConflictTracker` 接入与四物理机 + 跨机 `/dev/fuse` 全生命周期实测（101/101 PASS）**：① 将 `permissionbroker.WriteConflictTracker` 接入实时 Workspace Connector（`conflict_tracker.go`），在 `MountWatchEvent` 增加向后兼容的 `origin`（`aih_remotefs`/`aih_remoteexec`/`external_unmanaged`）与 `quarantined` 标注，暴露 `GET`/`DELETE /v1/management/webui/workspace-connectors/{id}/conflicts`；修复跨机 FUSE 实测暴露的在途写竞争窗口（`BeginInFlightMutation`）；② **Mac mini M4 APFS（31/31，`darwin-fsnotify-v1`）**：create/in-place write/atomic replace/chmod/rename/unlink、子目录 `topology_changed` 与空叶目录零 reset 删除、RemoteFS/RemoteExec/隔离 RemotePTY 归因与开放写句柄外部覆写单路径隔离+清除（兄弟文件不受影响）、真实 Server 重启同 `generation` 重放离线变化（`aih workspace watch` 流式自动续接 + `SIGINT` 正常退租）、`ring_overflow`（`seq 2180`→`2181` 连续恢复）及根目录替换 `stale_handle` 终端退出；③ **AWS Ubuntu ARM64（19/19）+ Ubuntu Desktop x86_64（19/19，`linux-inotify-mutation-v1` `ext4`）**：原生 `NativeMask`、原子替换/重命名成对 `RenameCookie`、空叶目录零 reset、冲突隔离与清除、真实 Mac Server 重启同 `generation` 离线重放、`ring_overflow` 恢复与根目录替换 `stale_handle`；④ **跨机 Mac APFS ↔ AWS ARM64 `/dev/fuse`（10/10）**：双向读写/原子替换/重命名/删除 SHA-256 即时一致、活子目录 `getcwd()` 跨 watch 重置存活、FUSE 写回 Mac 全部归因 `aih_remotefs`（`conflicts=0`）、卸载统计 `watchEvents=19`/`watchInvalidations=13`/`watchDeleteNotifications=2`/`watchFailures=0`；⑤ **Windows 11 x64 Build 26300 NTFS（20/20，`windows-fsnotify-v1`）**：`ReplaceFileW` 原子替换、大小写不敏感外部覆写隔离（`Managed.txt` vs `managed.txt`）与小写清除、真实 Mac Server 重启同 `generation` 离线重放、`ring_overflow` 恢复及 `ReadDirectoryChangesW` 根目录保护；结合 12-07 WSL2 Debian `ext4` 实测。限定范围：隔离 Server + SSH 反向转发；Linux FUSE 缓存实时失效但不向第三方 `inotify`/`GIO` 合成远端改写事件（须消费 `aih workspace watch`/`WatchSubscription`），有界 2,048 环不作无损审计日志，全 Harness 原生 watcher 消费随 R07 续进。[R05 闭环验收](./2026-12-08-remotewatch-r05.md) · [三方观察记录](./2026-12-07-workspace-editor-watch.md) |
| R06 | RemoteExec / PTY：命令在正确设备执行，输出可观察、可恢复 | 已通过（限定范围） | 12-06/12-07 已完成跨 OS 隔离加固与 WSL2 Debian 原生 PTY/cgroup 局部实测；**12-08 完成代码闭环与四物理主机全生命周期实测（193/193 PASS）**：① 为结构化 `RemoteExec` / `RemotePTY` 补齐 `RequireStructured` 声明式 `permissionbroker` 检查（`sudo`/`.env`/`--no-preserve-root` 直接 HTTP `403 permission_denied` 并记入 SQLite 不可变审计），并将 `CodeRemoteExecCancelled` 映射为 HTTP `409 Conflict`；② 修复 Windows ConPTY `native_windows.go` 非指针 `HPCON` 句柄转 `unsafe.Pointer` 隐患（改为直接调用 `UpdateProcThreadAttribute`，Darwin/Linux/Windows 三端 `go vet` 零告警）；③ **Mac ARM64（53/53）**：SBPL 拒绝越界读取与宿主凭据清洗、Journal 幂等/冲突/封存、PGID `cancel_owned` 与 `__job-runner` `SIGKILL` 崩溃恢复（`FamilyConfirmed: true`，0 孤儿）、隔离租约 PTY 围栏（拒无租约/并发抢占/旧代租约）与真实 Server 重启续接同一 Shell PID（`1257`）、0 `pty-scratch` 残留；④ **AWS Ubuntu ARM64 + Ubuntu Desktop x86_64（96/96）**：未委托 cgroup 拒绝 `403`、委托 cgroup v2 + `bwrap` 隔离、两机合计 **6 轮** 独立 `__job-runner` `SIGKILL` 崩溃清理压测（`cgroup.kill` + 删除 cgroup 目录 + 0 孤儿 + 槽位回收）、原生 Linux `aih workspace pty attach-*` 持久化检查点跨 Mac Server 重启续接原 `bwrap` Shell；⑤ **Windows 11 x64 Build 26300（44/44）**：3 轮真实 ConPTY 伪终端输入/resize/关闭保活、Named Job Object 3 进程树在 `interrupt_job`/`timeout`/强杀 `__job-runner`（`KILL_ON_JOB_CLOSE` + `recoverWindowsRunnerCrash`）三路径均清零并 `FamilyConfirmed: true`、SQLite `permission_broker.db` 持久化及 `--isolated-pty` 缺 `--wsl-distribution` fail-closed 拒绝。限定范围：隔离 Server + SSH 转发口径；整机断电重启恢复、全 Harness Hook 矩阵（`E06`）、`WriteConflictTracker` 全平台非受管竞争矩阵（`E07`）及受发行版 interop 限制的 Windows→WSL2 桥保留后续跟踪。[R06 闭环验收](./2026-12-08-remoteexec-pty-r06.md) · [WSL2 终端实测](./2026-12-07-wsl-workspace.md) |
| R07 | Multi-Agent / Multi-Harness 通用，不绑定 AGY | 已通过（限定范围） | 结合 12-06 协作室 13 Harness 扩展与 12-07 Pi 自动压缩/DSH/CodeBuddy/Gemini CLI 0.72.0/OpenCode 2.4.2 实机回执及 R03 AWS `AGY 1.5.20` + `Codex 0.174.0` 同 Mac 项目接力，**12-08 修复 5 处真机生产缺陷并完成跨物理机双套件全量验收（`af5d58465`，10/10 PASS）**：① 修复 Pi 1.4.0 `--tools` 过滤扩展覆盖工具导致 `bash` 不可注册（`pi_linux.go`，并提 WAN 启动预算至 `90s`）；② 修复 Ubuntu/Debian UPG `umask 0002` 新建 Pi 转录文件 `0664` 在 `Chmod(0600)` 前被误拒（`pi_session_state_linux.go`）；③ 修复 `dshRuntimeDigest` 兼容 npm 扁平提升布局（`dsh_session_state_linux.go`）；④ 修复 DSH `0.2.1-rc.5` `session/list` 排除当前活跃会话导致新建持久化会话失败并设 ACP `Handshake=120s`（`dsh_linux.go`）；⑤ 修复 OpenAI Chat Completions SSE 模式下 `thinking_continuity` 在写出 `[DONE]` 后落库被客户端断连取消的竞态（`thinking_continuity.go`/`handler.go`，改为 `[DONE]` 前以 `WithoutCancel` 5s 落盘）。**Suite 1（Mac APFS ↔ AWS `/dev/fuse`，5/5 PASS，上游 HTTP 200 20/20）**：AWS `Pi 1.4.0`（`PI.1` 改写 `app.py` + 人工 `APPROVE` 跑出 `Darwin arm64`，`Turns=1`/`digest_match=True`；`PI.2` Mac Server 重启 PID `16409`→`17139` 后 `--pi-resume` 回忆首轮令牌并合并新文件，`Turns=2`/`watchFailures=0`）与 AWS `DSH 0.2.1-rc.5`（`DSH.1` 接入同一 Mac APFS 项目保留 Pi 令牌并追加 `DSH_1`，`SessionID=0edfa6c0-...`；`DSH.2` `--dsh-resume` 回忆首轮令牌、输出全部 4 令牌并实测人工 `DENY` 阻断 `touch denied_dsh.txt`，`Turns=2`/`watchFailures=0`）。**Suite 2（Mac + 实体 Ubuntu Desktop x86_64，5/5 PASS）**：`F06.1` 多 Provider（`claude` #25 `deepseek-v4.1-flash`、`codebuddycn` #1 `glm-5.3-flash`、Anthropic `/v1/messages`）+ 真实 `Claude Code 2.1.337 --print` + 真实 `Pi 1.4.0 --print` 全部 5/5 命中哨兵；`F07.1` 隔离 Gateway 真实 `SIGKILL`（PID `28057`→`28257`）跨崩恢复 `deepseek-unsigned` Thinking（SQLite `rows=1`→`2`、准确复述 `VAULT-96BD5D4BDE`）且 3 项负例全返 HTTP `400`；`F05.1` 5-Harness 协作室（`pi`/`dsh`/`claude`/`codex`/`codebuddy`）+ 2 条在线原生租约 + 拒止非绑定 `mcp` 冒充 + `request_id` 幂等与原子 `reply_ack` + 跨机 Mac→Ubuntu Desktop `canonical-bridge` 断 SSH 隧道 fail-closed（`rc=1`）重连后 `duplicate=true`（队列仅 1 项）；`F09.1` WebUI `/ui/projects/office` `[协作拓扑]` 真实无头 Chrome 审计 PASS（5 成员/2 租约/5 边/5 账本/操作员 ACK，`alertCount=0`/`thickLeftBarCount=0`/`jsExcs=0`/`collabNetErrs=0`），三端零残留。限定范围：隔离 Server + SSH 转发口径；长尾 Harness（Kiro/Qoder/Grok/Cline/ZCode/Kimi）跨机原生工具长闭环与全 Harness Hook 崩溃升级矩阵（`E06`）保留后续跟踪。[R07 多 Harness 闭环验收](./2026-12-08-multi-harness-r07.md) · [原生会话验收](./2026-12-07-harness-matrix.md) · [OpenCode 实机回执](./2026-12-07-opencode-native-resume.md) |
| R08 | Mac、Windows、Ubuntu Desktop、WSL2、AWS Linux 完整支持 | 已通过（限定范围） | 结合 12-06/12-07 四平台交叉编译与五环境初验、WSL2 WSLg 只读别名共存修复、Windows 祖先目录并发刷新修复及四平台 R04/R05/R06 实测，**12-08 以同一最新主线基线（`2dade32ba`）四平台五产物完成五环境全角色实机闭环验收（18/18 PASS）**：① **Windows 11 x64 Build 26300 NTFS（`D08`，5/5）**：`doctor` 报 `WinFsp.Launcher running` + `wsl.exe ready`、`workspace storage` 报 `native-windows/ntfs`、`workspace native --mount-only` 按契约 fail-closed 拒止、`workspace wsl list/inspect` 校验 `9p` DrvFS/`bwrap` 并对开启 interop 的发行版 fail-closed 拒止；显式 `--allow-native-acl-inherit` 挂载至 AWS `/dev/fuse` 完成双向 SHA-256、10× NTFS 原子替换、`windows-fsnotify-v1` `aih_remotefs` 归因、内核 `FILE_SHARE_READ` 写独占阻断 + 关闭句柄后大小写变体 `Tracked.txt` 单路径隔离清除、跨 Mac Server `SIGKILL`（PID `63635`→`64940`）开放读写 FD 续写 SHA-256 一致、`--native` 无 WSL 拒止 `run_command`（HTTP 403）与标准 Connector 审批执行 PowerShell（`rc=0` + `permission_broker.db`）；② **WSL2 Debian 13 `ext4` 双角色（`D09`，5/5）**：`doctor`（`/dev/fuse` R/W + `bwrap`）、`storage`（`runtime=wsl2` 共存 WSLg 且拒只读路径）、委托 cgroup v2 下挂载至 AWS `/dev/fuse`（10× 原子替换 + `linux-inotify-mutation-v1` + 外部覆写 `EAGAIN` 隔离 + 跨 Mac Server `SIGKILL` PID `64940`→`66495` FD 续写）、`sudo` HTTP 403 + 审批 `bwrap` `RemoteExec`/`RemotePTY` + `__job-runner` `SIGKILL` 零孤儿、崩溃 `Intent` HTTP `409 mutation_unresolved` 与全套离线恢复重开写门禁（含 `wsl2-native-linux-filesystem-v1`），以及**首次实测 WSL2 Debian x86_64 作为真实 `/dev/fuse` 客户端直接挂载 Mac APFS**（5× 原子替换 + `conflicts=0` + `watchFailures=0`）；③ **实体 Ubuntu Desktop x86_64 `MacBookPro12,1` 双角色（`D10`，3/3）**：权威端挂载至 AWS `/dev/fuse`（`0444` 对象、相对软链与越界 `EACCES`、5× 原子替换、冲突隔离、委托 `bwrap` `RemoteExec`、`SIGKILL` 续写），以及**首次实测实体 Ubuntu Desktop x86_64 作为 `/dev/fuse` 客户端直接挂载 Mac APFS**（10× 原子替换 + APFS 仅大小写重命名 + 跨 Mac Server `SIGKILL` PID `72959`→`73622` 开放 FD 续写）；④ **五环境统一 `doctor` 矩阵（`J02`，3/3）**：Mac mini M4（分辨空 Home `warn` 与实时 `pid=73622`）、AWS ARM64、Ubuntu Desktop x86_64、Windows 11 x64、WSL2 Debian x86_64 全部 `healthy=True` / `fail=0`，五端清理零残留。限定范围：隔离 Server + SSH 转发口径；macOS/Windows 不提供原生 FUSE 客户端入口（明确退出 1）；Windows NTFS 对 reparse/symlink/hardlink fail-closed；Windows→WSL2 桥需发行版禁用 Windows interop；物理断电恢复归属 R17。[R08 五环境闭环验收](./2026-12-08-cross-platform-5env-r08.md) · [WSL2 历史记录](./2026-12-07-wsl-workspace.md) · [Windows 实测](./2026-12-07-windows-ntfs-state-ancestor.md) |
| R09 | 跨设备 SSH、正向/反向、跳板和自动重连 | 已通过（限定范围） | 12-03 四端 SSH/WSL2 跳板/临时反向隧道通过；12-06 修复 Windows named pipe Agent、macOS `SSH_AUTH_SOCK`、passphrase 交互、IPv6 方括号地址与 `DialContext`（`d26b23a84`）；永久反向部署与 24h 休眠恢复不在已通过范围 12-07 补验四个 SSH 目标的 Unicode 路径，Windows 原生程序在 cmd、PowerShell 上返回正确文件摘要，桌面与移动浏览器均完成盘符根导航。[路径与参数](./2026-12-07-ssh-directory-browser.md) |
| R10 | Network Fabric：设备身份、信任、授权、路径证据、fail closed | 已通过（限定范围） | 结合 12-06 C12 统一 `ServiceListener`/`ServiceDialer`/`FabricHTTPTransport`/`ServiceProxyBorrow`（`0c9f7e494`、`5149e6d0c`），**12-09 修复 5 项真实生产缺口并完成四物理主机 + 无头 Chrome 闭环验收（109/109 PASS）**：① `cmd/aih/network.go` 为 `path-add*` 补齐可选 `--service`（解除 `proxy-borrow` 等业务路径无法登记的阻塞）及只读 `peers`/`paths`；② `network_fabric_api.go`/`network_fabric_p2p.go`/`network_fabric_receivers.go` 补齐 `proxy-borrow` 显式授权（`proxy-borrow-authorize`/CAS epoch）、路径登记、QUIC `ServiceListener` 复用与 Relay 业务接收；③ 修复物理局域网 64 KiB QUIC `proxy-borrow` 实测暴露的尾部截断缺陷——为 `Channel`/`muxStreamConn`/`quicStreamConn` 新增优雅写半关闭 `CloseWrite()`（TLS `close_notify` + QUIC `FIN`）并更新 `proxytransport.relay()` 与 `ServiceListener.dispatch`，同时保持撤销路径 `raw.Close()` 即刻中止。**Suite 1（四物理机，60/60 PASS）**：Mac/AWS/Ubuntu/Windows 11 Build 26300 四机 Ed25519 持久身份一致，Windows 11 原生 NTFS 受保护 DACL（仅 `madou`+`SYSTEM`）+ **`AIH-DPAPI-1`** 磁盘信封 + Win32 **`LockFileEx`** 排他锁与 Unix `flock` 全部通过；管理面 7 项守卫（`401`/`XFF`/`Forwarded`/`Host`/Query/未知字段/非 JSON）、错误确认/旧 Epoch/未授权服务作用域/错误引脚/未信任 AWS/线缆越权/SSRF `CONNECT 127.0.0.1` `403` 全部 fail-closed；实时多活跃通道撤销（`readyChannels=3` → `1.8 ms` 撤销 → Ubuntu 双活跃流 `13.2 ms`/`0.0 ms` 即刻 EOF 清零、Client B 通道存活回显、Mac Server 重启后持久化 `revoked`/`epoch=4`、Windows 11 本地撤销返回 `network_node_revoked`）。**Suite 2（四物理机 + 无头 Chrome，49/49 PASS）**：物理局域网 Windows 11 (`192.168.3.76/以太网`) → Ubuntu Desktop (`192.168.3.8/wlp3s0`，零 SSH 转发) 实测 `lan-interface`（77ms）、`tcp-endpoint`（24ms）、`quic-endpoint`（35ms）及 Fake-IP `198.18.0.5` 拒止；零远端管理密钥 C12 `proxy-borrow` 经物理局域网 TCP（65,536 B SHA-256）、物理局域网 QUIC（65,536 B SHA-256）及三物理主机 `peer-relay`（Windows 11 → Ubuntu Relay → Mac，65,536 B SHA-256 + 缺 `--allow-relay` fail-closed + 协调器 `relayBytes +79,265 B`）全过；AWS mTLS 探针、`p2p-gather`（0 Fake-IP）、`health-start`/`path-remove` 与无头 Chrome `/ui/toolkit?panel=network-access` 审计全过（`alertCount=0`/`thickLeftBarCount=0`/`jsExcs=0`/`fabricNetworkFailures=0`），四机零残留。限定范围：隔离 Server + 物理局域网/SSH 承载口径；跨公网原生 UDP P2P 受 `B06` 阻塞归属 `R11`，生产全量切换与分布式撤销/证书自动运维归属 `R18`。[R10 闭环验收](./2026-12-09-network-fabric-r10.md) |
| R11 | 供应商无关的原生 P2P/NAT 穿透 | 部分完成（外部阻塞：B06） | 12-06：完成 B05 Fake-IPv4/v6 与 `utun`/`br-` 过滤、B07 RFC 5389/8489 STUN/ICE 与 `signaling_v3`、B09 HMAC 打洞与 QUIC keepalive、B10 Happy-Eyeballs 评分、B14 Relay 字节遥测（`378328f7b`、`58d43925a`、`5149e6d0c`）；5 环境实机 `p2p-gather` 采集到真实 STUN `srflx`；**外部阻塞（B06）**：AWS SG 入站仅 TCP 22、无 3478，实例 IAM 无 `AuthorizeSecurityGroupIngress` 权限 |
| R12 | IPv4/IPv6 双栈 | 已通过（限定范围） | 结合 12-06 双栈 STUN/ICE、IPv6 Fake-IP、IPv6 方括号 SSH 与 Happy-Eyeballs 评分实现，**12-09 修复 6 项真实双栈生产缺陷并完成四物理主机 + 无头 Chrome 闭环验收（79/79 PASS）**：① `stun.go` 新增活跃代理 TUN 前缀识别（`collectProxyTUNPrefixes`，捕获 macOS `utun4` `fd12:1:1:1::/64` Fake-IPv6 DNS 劫持并经物理接口 `IPV6_BOUND_IF`/`SO_BINDTODEVICE`/`IPV6_UNICAST_IF` 回退 IPv6 DNS）并补齐数字 IPv6 STUN 回退（`[2606:4700:49::]:3478`、`[2001:4860:4864:5:8000::1]:19302`），Mac mini M4 `p2p-gather` 从 IPv6 STUN 全超时修复为 ~1.3s 稳定采集真实全局 IPv6 `srflx` + IPv4 `srflx`（0 Fake-IP 泄漏）；② 封堵 `network_fabric_api.go`（`path-add`/`path-add-overlay`/`probe`/`clipboard-send`）、`network_fabric_p2p.go`、`quic.go`、`tcp.go`、`cmd/aih/network.go` 的 Fake-IPv6（`fc00::/18`/`fdfe:dcba:9876::/48`/`2001:db8::/32`）、IPv4-mapped IPv6（`::ffff:x.x.x.x`）、带 zone 与链路本地 IPv6 绕过，按族显式绑定 `tcp6`/`tcp4` 与 `udp6`/`udp4`，并新增 `aih network probe-happy-eyeballs` 混合 IPv6/IPv4 `tcp`/`quic` 竞速探针；③ **Suite 1（四物理机，63/63 PASS）**：Mac mini M4（18/18，含真实全局单播 IPv6 `240e:348:118:2730:50a0:9ce6:57c7:7eef` 自绑定 TCP `1ms` / QUIC `3ms` / 三节点 Rendezvous v2 `692ms`）、AWS ARM64（15/15）、Ubuntu Desktop x86_64（15/15）、Windows 11 x64 Build 26300（15/15，首次原生 Windows 11 双栈 Rendezvous v1 `714ms` / v2 `711ms` 全过）全部通过 64/64 CLI + 5/5 `P2P_BIND_IPV6` + 32/32 API 拒止、IPv6 TCP/QUIC/Relay、双栈 Rendezvous v1/v2 + 跨族拒止、Happy-Eyeballs 双向切换与撤销中止；④ **Suite 2（跨四机 + 无头 Chrome，16/16 PASS）**：Mac `[::1]` IPv6 TCP/QUIC `proxy-borrow`（HTTP + SOCKS5 64 KiB SHA-256 零截断）、跨机 Mac↔Ubuntu 双向 `proxy-borrow` 故障切换、**直连物理局域网 Windows 11 (`192.168.3.76`) → Ubuntu (`192.168.3.8:39412`，零 SSH 转发)** 断 IPv6→LAN IPv4 Happy-Eyeballs（`31ms` + 64 KiB SHA-256）、Mac↔AWS 与 Mac↔Windows 11 双向 Happy-Eyeballs、Go `aih-server` 经 IPv6 `[::1]:<port>` 对 AWS (`Linux/aarch64`)/Ubuntu (`Linux/x86_64`)/Windows 11 (`Windows/AMD64`) 三台实体 `[::]:22` `sshd` 的裸 `::1` + 方括号 `[::1]` 探测与 `app_kv/ssh_known_hosts` 规范方括号指纹钉扎+篡改拒止，以及无头 Chrome `/ui/toolkit?panel=network-access` + `/ui/ssh-hosts` 视觉审计全过（`alertCount=0`/`thickLeftBarCount=0`/`jsExcs=0`/`failedApiCalls=0`），四机零残留。限定范围：MacBook/Ubuntu 公网 IPv6（`B04`）按用户指令保留为可选非阻塞项；跨公网双机全局 IPv6 与公网 IPv4 原生 P2P（`B06`）不在本口径内。[R12 双栈闭环验收](./2026-12-09-dualstack-r12.md) |
| R13 | Relay、Tailscale、WireGuard、LAN 和自动路径回退 | 部分完成（外部阻塞：H04） | 12-04 Tailscale Overlay TCP 双栈 probe PASS；12-06 Mac↔Ubuntu Direct mTLS TCP（41ms）与 Peer-Relay mTLS（77ms）实测 PASS；**外部阻塞（H04）**：WireGuard 真实 peer 握手与 Cloudflare origin 需管理员配置；公网 direct→relay→direct 切换待 B06 12-07 受管 Cloudflare 应用的公网与 AWS origin 返回相同的 522 字节，隧道计数同步增加一次；同日专用 Ubuntu 来宾双向实测本地 IPv4 路由撤除改派 TCP 及恢复后路径回归：原作业继续在 TCP 收齐 17/17 块，显式双路新作业 2.201 秒即启用 QUIC，`health-preferred` 在 60 秒健康 TTL 过期后按 `confirmed-order` 自动回到 QUIC，8 个作业双端 SHA-256 全匹配。[公网 origin 实测](./2026-12-07-overlay-inventory.md) · [路径恢复实测](./2026-12-07-reliable-throughput.md#原-quic-路由恢复后的路径选择r10--r13) 生产 WireGuard 握手和公网 direct→relay→direct 仍待验。 |
| R14 | 远端代理借用：不泄露对端管理密钥 | 已通过（限定范围） | 12-03 SSH/peer 出口借用通过；12-06 补齐 `--fabric`/`--fabric-path`/`--allow-relay`、`--peer` 重连、诚实 `ssh-forward`、peer 绑定 `ProxyBorrowBackend` 与 WebUI API `DisallowUnknownFields` 严格校验（`d26b23a84`、`0c9f7e494`、`5149e6d0c`），实测拒绝旧未知字段 HTTP 400 且 `ServiceListener` 成功监听；公网原生 P2P 借用待 B06 |
| R15 | 跨设备 Clipboard E2EE、文本优先、分块、恢复和撤销 | 已通过（限定范围） | 结合 12-03 至 12-07 离线备份指纹、独立见证、v10 逐代磁盘归并/换代、Linux X11 (`Xvfb :177/:178`) 双向 `OSBridge` 实测，**12-09 修复 2 类生产缺陷并完成四物理主机 + 无头 Chrome 闭环验收（27/27 PASS）**：① `bridge.go` 与 `clipboard_windows.go` 统一 `OSBridge` 与 Windows PowerShell 剪贴板读/写超时至 `5s`（防止冷启动漏种初始剪贴板基线）并修复粘贴失败后误保留去重哈希；② `network_fabric_api.go` 与 `network_fabric_bulk.go` 统一剪贴板 4 类路径 API 拒止 `Is4In6()`（`::ffff:`）并对 Fake-IPv4/IPv6 返回 HTTP `409` (`network.ErrFakeIP`)；③ **Suite 1A（Mac mini M4 ↔ AWS ARM64 中继 ↔ Windows 11 原生 `OSBridge`，12/12 PASS）**：三阶段密钥交换、启动前双端种子零外发、Mac `pbcopy` → AWS → Windows 11 `Get-Clipboard`（`17.59s`，UTF-8/中文/Emoji，0 回声）与 Windows 11 `Set-Clipboard` → AWS → Mac `pbpaste`（`9.89s`，0 回声）、双端 `>1024B` `item_too_large` 拦截、Windows 崩溃重启断点续拉零重复、AWS 中继 196,608 B 全盘扫描 0 明文/0 密钥/3 条 AEAD 信封（`nonce=24B`+`tag=16B`）、双端 `backup-checkpoint`/`backup-verify`、`capacity-prune-expired` 清零过期密文保留去重、以及双端 `revoke` 返回 `network_node_revoked`；④ **Suite 1B（物理局域网零隧道 Ubuntu `192.168.3.8` ↔ Windows 11 `192.168.3.76` + `SIGHUP` + IPv6 `[::1]`，5/5 PASS）**：零 SSH 转发三阶段密钥交换、`sync-console-path --headless --credential-file`（`0600`/未认证 `401`/`/api/enqueue`/`/api/read`/`/api/clear`）、Ubuntu 中继 `SIGHUP` 不停机热重载 CA 根证书（`rootFile=reloaded`、`rootReloadCount=1`）、Ubuntu 中继 0 明文证明及 Mac `[::1]` 纯 IPv6 E2EE 投递；⑤ **Suite 2（跨四机分块/文本优先/恢复/中继/IPv6/无头 Chrome，10/10 PASS）**：12/12 非法路径 fail-closed；零隧道物理局域网 Windows 11 → Ubuntu 6 MiB 真实 UDP 丢包 `adaptive-failover` 切 TCP（`5.52s`，SHA-256 一致）与 16 MiB TCP-session（`2.76s`）；`BulkGate` 交互 QUIC 文本在 **`21.4ms`** 抢占 16 MiB 在途分块；24 MiB（49 块）中途取消后断点续传命中 `reusedChunks=2`（复测 3–5 块）；双活 QUIC(4)+TCP(9) `adaptive`、96×96 PNG 图片分块、Mac→AWS ARM64 Peer-Relay `relay-session`、纯 IPv6 `[::1]` 文本+3 MiB 分块、实时 `revoke` 返回 `409` 且保留既有历史，以及无头 Chrome `/ui/clipboard` 渲染 8 条记录视觉零违规（`alertCount=0`/`thickLeftBarCount=0`/`jsExcs=0`/`failedApiCalls=0`），四机零残留。限定范围：隔离实例 + 物理局域网/AWS 承载口径，Windows 11 `OSBridge` 在持久 Win32 窗口站实测；生产常驻服务部署、跨公网原生 UDP P2P（`B06`）与 24/48h 长跑归属 `R11`/`R17`/`R18`。[R15 闭环验收](./2026-12-09-clipboard-e2ee-r15.md) · [X11 自动采集粘贴与密文证明](./2026-12-07-clipboard-e2ee-gui.md) · [新手图文指南](./clipboard-e2ee-guide.md) |
| R16 | 低延迟、高吞吐、QoS、多路径并超越 VS Code Remote SSH | 已通过（限定范围） | 结合 12-06 `aih bench fs/net` 基线与 12-07 官方 VS Code Remote-SSH 配对实测，**12-09 完成全链路 RemoteFS / Linux FUSE / Hub-Connector QoS / Fabric 多路径系统性极限优化与四物理主机闭环验收**：① **协议与传输**：新增 `RFS2` 原始二进制写帧（消除 `+33%` base64 膨胀）与小文件 `<=64 KiB` `Open` 内联单 RTT 读、回环直通 `RFS1`、HTTP 64 连接池、活跃流量跳过冗余 `ws.Ping` 防饱和断连；② **Linux `/dev/fuse` 性能与稳定**：新增 Watch 在线门控代际围栏+按路径 `pathEpochs` 的用户态元数据/目录/小文件缓存（保持内核 0-TTL 保护 `getcwd()`）、`Readdir` 元数据预热、`handle.Getattr` 复用、1 MiB 滑动窗口预读、有界异步只读释放、1 MiB 连续写聚合+免冗余 `MutationFsync`、独立文件非追加并发写（`RWMutex`）以及 Go `SIGURG` `FUSE_INTERRUPT` 护盾（根治并发写门禁误 `EIO`）；③ **QoS 与多路径**：新增 3 级 `PriorityFrameWriter`（`Control`/`Interactive` 8:1 抢占 `Bulk` + 25 ms 让渡）、Connector 3 通道独立并发信号量（默认并发 `4→32`）与事件驱动 `LaneLimiter`；④ **AWS ARM64 `/dev/fuse` ↔ Mac APFS 实测（~290 ms RTT，BEFORE vs AFTER 同链路 HTTP RTT `579 ms` vs `584 ms`）**：深层冷 `stat` `4,539.6→301.8 ms`（**15.0×**，逼近 1 RTT 物理下限）、热 `stat` `4,601.5→0.598 ms`（**7,695×**，`statHot 0.272 ms`，超 SSH ControlMaster `299.1 ms` **500×**）、`ls -l` `31,683 ms (20f)→6.77 ms (30f)`（**4,680×**，超 SSH **45.3×**）、热 4 KiB 读 `5,707→1.351/0.424 ms`（**4,224×–13,460×**）、`deepSaveOnly` `6,036→1,454 ms`（超 12-07 官方 VS Code `1,724 ms` **15.7%**）、`deepEditAndSave` `11,765→1,673 ms`（**7.0×**，超官方 VS Code `2,185 ms` **23.4%**）、4 MiB 顺序读 **`1.684 MiB/s`**（相对 12-06 `0.031` 提速 **54.3×**，达同链路原始 SSH `1.714 MiB/s` 的 **98.2%**）、4 MiB 顺序写 **`0.163 MiB/s`**（超同链路原始 SSH `0.108 MiB/s` **1.51×**）、4×1 MiB 并发写 **`0.278 MiB/s`**（4/4 SHA-256 一致），同时实测外部修改/增删实时可见与外部覆写严格 `ERRNO=11 EAGAIN=11`；AWS 跨洋 QoS 大流量压载下交互冷 4 KiB 读 p50/p95 **`683.6/757.4 ms`**（与空闲 `701.9 ms` 持平，较无 QoS 降低 **9.7×–27.5×**）、热读 **`1.466 ms`**（降低 **2,457×**）；⑤ **Ubuntu x86_64 `/dev/fuse` ↔ Mac APFS 实测**：6 MiB 顺序读 **`8.148 MiB/s`**（超 12-07 VS Code `0.332` **24.5×**）、6 MiB 写 **`0.562 MiB/s`** / 6 写者并发 **`0.527 MiB/s`**（均达物理上行 `0.640/0.604 MiB/s` 线速 **87–88%**），热 `stat`（`0.164 ms`，**57×**）、热 4 KiB 读（`0.708 ms`，**15.7×**）与 200 文件 `ls -l`（`12.996 ms`，**1.24×**）全面超越同链路 SSH ControlMaster；⑥ **四主机 `aih bench net` 与 Fabric 多路径实测**：零隧道物理局域网 Win11 (`192.168.3.76`) → Ubuntu (`192.168.3.8`) 双向 TCP **`105.164 Mbps`**（RTT `7.57 ms`）、16 MiB Fabric TCP **`5.77 MiB/s`** 与 6 MiB 阻断 UDP `adaptive-failover` 100% SHA-256 一致；Mac 24 MiB `weighted` 动态权重收敛 **`[50,50]→[25,75]→[23,77]`**、`adaptive` `27.00 MiB/s`、`BulkGate` 交互文本 **`60.71 ms`** 抢占 24 MiB 分块；四端清理零残留（`PROCS=0 DIRS=0`）。限定范围：隔离 Server + SSH 转发/物理局域网承载口径，已达当前物理链路 RTT/带宽极限（单条低速 TCP 管道 1–2 MiB 刷盘仍存在内核队头单次长尾 `max 38.5s`）；跨公网原生 QUIC 多路径与 WireGuard/Tailscale 同端点对照受 `B06`/`H04` 限制。[R16 性能闭环验收](./2026-12-09-performance-r16.md) · [12-07 配对性能数据](./2026-12-07-performance.md) |
| R17 | 断网、进程崩溃、睡眠、IP 变化后的可靠恢复 | 部分完成 | SSH 重连、Connector reconnect、mount lease 正常退休、Job/Journal 部分恢复有证据；PR #22（取代旧 PR #17）已于 12-04 合并，三类传输错误、读句柄恢复回归和三项 CI 通过；PR #25 于 12-04 合并，终止性错误的租约回收确认与失败回执可见性回归在 AWS ARM64 通过。Mac↔AWS 真实 FUSE 已验证同一读/写 FD 跨 SSH 隧道中断和 Connector Session 替换后继续读写，Mac APFS 独立 SHA-256 一致；新增 Journal close/reopen 回归，确认 Intent/Ambiguous 不重放、Committed 结果可幂等返回且跨 Workspace/Authority 不串用；Mac M4 race/vet 通过。另新增 Linux FUSE 客户端丢失响应单测，模拟已提交写入后的 timeout，验证按原 ID 查询、不重复执行及未决门禁；PR #32 已合并（`bbb1f9ba`）；Linux 原生 Test/Race/Vet/CLI+Server Build PASS；Windows / Web CI PASS。另新增真实 authority helper-process 退出/重开测试，验证已提交 mutation 的回执在进程退出后可查询且同 ID 不重放；Mac M4 race×3/vet PASS。PR #35（6b56772）已合并 authority helper-process commit/lost-response 恢复测试；PR #37（4d7fbd1）已合并 Connector MutationOutcome writable/read-only/missing lease dispatch 门禁测试。另新增 before-Finish crash-window 独立进程故障注入，文件已写入但 Journal 仍为 Intent 时不自动重放、后续写入 fail-closed（Mac M4 race×3/vet PASS；Linux ARM64/Windows AMD64 测试包交叉编译 PASS）。新增 Connector/Hub/WebSocket loopback 独立进程 lost-response E2E：commit 后 response 前退出，recoverable re-enroll 后 Outcome 恢复、同 ID replay 不重放、payload 冲突拒绝（Mac M4 full Test/Race、目标 Race×3、runtime/vet PASS；Linux/Windows test cross-build PASS；Linux 原生 CI PASS；Windows 首轮失败已定位为首次绑定顺序冲突并修复，PR #42 最终 head 原生 Windows/Linux CI 均 PASS。新增独立 Server/Hub 子进程在 mutation commit 后、WebSocket response 前被强制终止，SQLite Store 重开、Connector recoverable re-enroll、原 Workspace 身份与 MutationOutcome 恢复通过（Mac M4 目标 Race×5、adapter 全包 Test/Race、runtime、vet PASS；PR #45（`ec887f4`）已合并；原生 Windows/Linux package tests、Linux race/build/vet PASS）。仍未覆盖 AWS↔Mac 跨设备 RPC、生产 Connector/Hub/Server/FUSE 服务部署重启、掉电恢复与长时 soak。Wi-Fi 切换、整机休眠、24/48 小时 soak、磁盘满和完整灾难恢复未验；12-05：隔离 AWS Server/Hub 进程真实停止并重启；Connector 自动重连，Workspace/Connector 身份不变、Session 更新，FUSE mount 进程不变；同一未关闭 FD 在重启后继续写入、fsync、回读，Mac APFS SHA-256 一致。仍非生产部署重启/掉电/长时 soak。；12-06：真实 AWS Server `SIGKILL`（PID `2751893`→`2761563`）后同 6 未关闭 FD 续写 1200→1320（双端 SHA-256 `3b386485...`）；实装 >15s 写门禁恢复（`30ff4bdd0`）、断连重开客户端 `writeWitnesses` 同步（`4d694c516`）与 `aih backup snapshot/verify-snapshot/restore-snapshot`（含篡改拒绝，实机 PASS）；I05 24/48h soak、Wi-Fi/休眠与真实掉电恢复仍未闭环。 **12-07 复核。** 三机三窗观察均出现早期离线，随后恢复相同工作区与 Connector；原窗与第二窗已完成 12 小时双盘核验（成功轮 1,358/1,346 文件零错配，截至 20:14 CST 自 10:44 后连续 574/571 轮零失败），第三窗序号 200 起因观察脚本 `tail -c 4096` 截断首行日志报错（产品 `ssh-link` 与两端 Connector 均在线）。原定 24/48 小时盘检继续。[三机观察与 12 小时盘检](./2026-12-07-soak.md#12-小时盘检与晚间实况复核2014-cst)。快照恢复已在 Mac 和 Windows 核对数据；Mac 实测磁盘写满、已有服务持锁、WAL 与第二库写入失败后的回滚。受控 Ubuntu 虚机实测在替换第二库时强制断电，原快照续跑后原备份保持、健康检查返回 200。在线备份和启动并发恢复的旧配置问题也已复现及修复。八个独立进程创建快照并立即强停隔离虚机，冷启动后八份清单均与断电前匹配。[离线恢复实测](./2026-12-07-snapshot-restore.md) |
| R18 | 安全生产化：OS 沙箱、服务常驻、签名、部署、回滚和审查 | 部分完成 | 12-06：独立安全与架构审查员发现 20 项问题（2 CRITICAL/4 HIGH/7 MEDIUM/7 LOW）在 `5149e6d0c` 全部修复，连同 `5d0988e2d`/`a73401e1c`/`4d694c516`/`06270f4f6` 复审确认 **FINAL VERDICT: `APPROVE`**；H03 `AIH_REQUIRE_SIGNED_PLUGINS=1` 实机验证无签名 HTTP 400 / Ed25519 签名 HTTP 200 PASS；`aih doctor` 五环境 PASS；SIGHUP CA 热重载、`RateLimiter`/`SecurityAuditLogger`、`aih install rollback`、Windows SCM/Linux linger/多角色 autostart 渲染器交付；K02 前端 ESLint 901→**0**、TS 31→**0** + 4 页无头 Chrome 视觉审计 PASS。**外部阻塞（J04）**：宿主机开机服务注册需管理员显式授权。 **12-07 四机复核。** 正式主机目录中的四个 Server 均在线。两套 Ubuntu systemd 用户服务已启用且有 linger；Mac 是 GUI LaunchAgent，Windows 是交互登录计划任务。不同发布版本的既有注册已实测，独立 Ubuntu 虚机从空目录安装后冷启动，在首次 SSH 前返回 200。独立 Ubuntu Connector 三次强制停机后接回原工作区，其中一次在开机 3.914 秒完成 4 KiB 文件读写，早于首次 SSH 认证。实机 Ubuntu 独立数据根完成两个旧发行版升级与数据回滚。Mac 另以两份固定源码重建的发行包完成升级、数据回滚与再次正向升级。生产节点无人登录冷启动和正式切换仍待验。[发行包回滚](./2026-12-07-install-rollback.md)[现有开机注册与进程](./2026-12-07-autostart.md) Windows 普通用户用官方 x64 包完成升级和数据回滚，三个实机平台完成 daemon 归属诊断。[Windows 发行包](./2026-12-07-windows-package-lifecycle.md) · [平台诊断](./2026-12-07-platform-diagnostics.md) Ubuntu Clipboard 中继在首次 SSH 前、零登录会话下完成解密。Mac 的 GUI 中继两次自动恢复并交付先前的文本，第三次用尽批准额度后等待重新批准。Windows 普通用户按数据目录分别停止 IPv4 和 IPv6 私有实例，两次都等待了原进程退出。[Clipboard 开机恢复](./2026-12-07-autostart.md#ubuntu-clipboard-中继和接收服务) · [Windows 正常停止](./2026-12-07-windows-autostart-user.md) |

## 4. 原始计划逐阶段对照

### A. Remote Execution Target（11 月 22 日）

| 原计划 | 当前情况 |
|---|---|
| Task 1：Target domain / resolver | 已实现；继续验证所有目标组合 |
| Task 2：Server 管理 API | 已实现；生产部署边界另验 |
| Task 3：`aih remote target` CLI | 已实现 |
| Task 4：WebUI 目标面板 | 已实现；完整交互和错误场景仍需复核 |
| Task 5：真实 Agent 启动和交接 | 部分完成；真实 AWS AGY 有单一隔离配置通过，所有 Harness 不等价 |

Workspace Connector 的基本 enrollment、文件 RPC、Job 和审批也已实现；不能把 Connector 本身可用当作所有 Agent 原生工具已接通。

### B. Remote Workspace V2（11 月 29 日）

| 原计划阶段 | 当前情况 |
|---|---|
| Phase 1：RemoteFS read plane | 核心已实现，AWS/Mac 真机读验证 |
| Phase 2：Linux FUSE 只读挂载 | 核心已实现，非 Mirror |
| Phase 3：写入和恢复 | 写入/journal/lease 已实现并部分真机验；生产并发安全与完整原子语义未完成 |
| Phase 4：RemoteWatch | Mac 原生事件和 FUSE invalidation 已验；完整事件兼容未完成 |
| Phase 5：RemoteExec / AGY | 一项真实 AGY 隔离 E2E 已通过；通用终端接管和多 Harness 未完成 |
| Phase 6：故障、性能、48h 和 VS Code 对照 | 未闭环 |

### C. Network Fabric（11 月 30 日）

原计划依赖顺序：

1. **P0 安全契约**：身份、授权、凭据边界、插件信任和路径证据。
2. **P1 节点与认证**：持久设备身份、配对、mTLS、撤销和生命周期。
3. **P2 现有传输适配**：TCP、SSH、LAN、Tailscale、WireGuard 等。
4. **P3 原生 P2P**：协调、候选交换、UDP/QUIC 打洞和 Relay。
5. **P4 网络质量**：健康探测、回退、QoS 和多路径。
6. **P5 业务迁移**：Workspace、Proxy、Clipboard 等走统一 Fabric。
7. **P6 生产验收**：跨平台、签名、部署、恢复和独立审查。

截至基准日：P0/P1 有大量实现和隔离验收；P2 适配器已有多项证据；P3 的本地/隔离测试和部分 Relay 数据面已完成，但 AIH 原生公网 P2P 未闭环；P4/P5 局部完成；P6 未通过。

## 5. 新的推进计划（回到原始目标）

这不是新增功能清单，而是原始计划剩余工作的依赖排序。

### 阶段 0：需求和文档基线（当前）

- 固定 R01–R18 原始需求编号。
- 每项关联设计、代码、真实测试和剩余门禁。
- 建立用户入口、操作指南、流程图和文档更新规则。
- 任何新开发先判断它属于哪个原始需求；没有归属先补需求，不直接开工。

### 阶段 1：完成 Remote Workspace 原始业务目标（最高优先级）

1. 完成 mount/connector/Hub 的异常断线和重启恢复边界。
2. 完成 Journal 未决操作的可审计恢复，不盲目重放写入。
3. 明确并落实本地应用与远端 Agent 并发修改冲突策略。
4. 完成编辑器原子保存、Git、权限、链接和 NTFS 替换语义。
5. 补齐 RemoteWatch 事件代次、cursor、overflow、重扫及实际 Agent watcher 行为。
6. 完成 RemoteExec/PTY 的真实工具调用、进程所有权、取消和崩溃恢复。
7. 对 Windows、WSL2、Ubuntu Desktop 做完整权威端和客户端真机验收。
8. 每个支持的 Harness 做真实 Agent 文件读写、命令和终端测试。

**阶段退出条件：** Agent 在 AWS 上真实修改 Mac 项目；Mac 独立核对字节；双向文件变化可见；无 Mirror；断线恢复不重复写入；安全边界和不支持操作明确。

### 阶段 2：完成 Network Fabric 和原生 P2P

1. 保持现有 SSH 作为稳定可用路径，不为等待 P2P 阻断 Remote Workspace。
2. 把 AIH Rendezvous 的 IPv4-only 实现升级为双栈候选协议，并保留版本兼容。
3. 修复 Fake-IP DNS/数值地址路径识别，候选绑定真实 socket 和设备身份。
4. 完成真实 Mac mini↔MacBook AIH 原生 IPv4 UDP/QUIC 打洞；协调器只交换候选，不转发业务数据。
5. 公网 IPv6 双机直连为可选增强，不阻塞闭环；Book 无默认路由时不修改用户网络。保留本地双栈实现和回归验证。
6. 覆盖不同 NAT、防火墙、CGNAT、双重 NAT；证明哪些环境可直连，哪些必须 Relay。
7. 完成 direct→Relay→direct 的自动切换，路径证据、数据完整性和任务幂等必须保持。
8. 让 RemoteFS、RemoteExec、PTY、Proxy、Clipboard 使用同一受控路径管理。

**阶段退出条件：** 原生 IPv4 P2P 与 Relay 路径有真实设备证据；双向 QUIC 数据经过认证；故障后可恢复；不会把中继冒充直连。公网 IPv6 双机直连为可选增强，不阻塞阶段退出。

### 阶段 3：跨平台和多 Harness 完整接入

- 以同一 Remote Workspace 契约接入 AGY、Codex、Claude、Pi、DSH、OpenCode 等。
- 对每个 Harness 分别验证原生文件工具、命令工具、终端、会话恢复和审批。
- Windows、WSL2、Ubuntu Desktop 和 macOS 按各自原生文件系统/进程模型验收，不以交叉编译代替运行。

### 阶段 4：性能与长期可靠性

- 同一项目、同一设备、同一链路、同一负载对照 VS Code Remote SSH。
- 测冷/热 metadata、目录枚举、4 KiB/6 MiB/大文件、并发读写、PTY 首字节、重连时间。
- 记录 p50/p95/p99、goodput、loss、jitter、CPU、内存、网络流量。
- 解释上下行不对称瓶颈；测试 Wi-Fi 切换、睡眠、地址变化、断网、进程崩溃。
- 完成 24h 与 48h 真机 soak，保留故障和恢复日志。

### 阶段 5：生产放行

- 独立安全审查。
- 完整 OS 级隔离和权限边界。
- 插件签名、证书运维、launchd/systemd/Windows SCM 服务和开机恢复。
- 迁移、升级、回滚、备份恢复和容量治理。
- 固定 release SHA，完整跨平台回归后再部署。

## 6. 本次核对依据

- [Remote Execution Target 原始设计](../superpowers/specs/2026-11-22-remote-execution-target-design.md)
- [Remote Execution Target 原始实施计划](../superpowers/plans/2026-11-22-remote-execution-target.md)
- [Workspace Connector](./2026-11-22-workspace-connector.md)
- [Remote Workspace V2](./2026-11-29-remote-workspace-v2.md)
- [Network Fabric P0 契约](../superpowers/specs/2026-11-30-network-fabric-p0.md)
- [Network Fabric P1 设计](../superpowers/specs/2026-11-30-network-fabric-p1.md)
- [Network Fabric P1 实施台账](../superpowers/plans/2026-11-30-network-fabric-p1.md)
- [Network Fabric 验收记录](../architecture/network-fabric-acceptance.md)
- [Clipboard 回执恢复与容量操作指南](../architecture/clipboard-e2ee-resident-operations.md)（对应 `ab43ddfe`）
- [代理借用与 P2P 原始设计](../architecture/proxy-borrowing-and-p2p.md)
- [SSH / WSL 真机验收](./2026-12-03-cross-platform-ssh-wsl-closure.md)
- [P2P 双机独立探针](./2026-12-03-p2p-macbook-macmini-probe.md)

## 7. 审计边界

2026-12-03 基准审计只核对原始目标、设计文档、主分支记录和已有真机证据。2026-12-04 补充验收新增了受控的临时 Overlay 测试配置，完成后已全部清理并撤销临时 trust；没有修改生产网络、安全组或防火墙。部分历史验收日志位于本地忽略目录，不是 Git 跟踪文件；文中只保留必要的可复核摘要。当前 Mac mini 主工作区存在其他并行任务的未提交改动，未修改或清理它们。


## 8. 2026-12-04 补充验收

- Mac mini M4 → AWS Ubuntu ARM64 的 AIH Fabric Tailscale adapter，IPv4 与 IPv6 tailnet endpoint mTLS probe 均通过；不计为 AIH 原生 UDP P2P。
- 测试信任已双向撤销，临时 path candidate、Tailscale Serve 配置、systemd 测试服务和临时日志已清理；持久设备身份数据库保留。
- 清理了 6 个已合并且干净的历史 worktree、2 个失效 worktree 注册；未触碰 dirty、未合并或其他 Agent 的工作树。
- 详细记录：[2026-12-04 Tailscale Overlay AIH Fabric 双栈验收](./2026-12-04-tailscale-overlay-aihfabric-validation.md)。


## 9. 2026-12-04 RemoteFS 租约回收补充

- [PR #25](https://github.com/madou1217/ai_home/pull/25) 已合并，提交 `3bc6ea0e`。AWS Ubuntu ARM64 对最终 head 执行 RemoteFS 包测试、race、vet 和 opt-in Linux `/dev/fuse` 内核回归，全部 PASS。
- 该项关闭的是终止性错误后租约身份被提前丢弃、回收失败不可见的问题；不代表真实跨设备 Connector/FUSE 断线、可写生产挂载或全平台恢复已经闭环。


## 10. 2026-12-04 RemoteWatch 补充验收

- [PR #26](https://github.com/madou1217/ai_home/pull/26) 已合并，提交 `ae447445`。新增真实原生文件事件、目录监听重建、事件环溢出、根目录身份替换，以及消费端游标确认/重放测试。
- Mac mini M4 / Darwin arm64：Watch 50 轮、订阅 10 轮、race、vet PASS；Linux ARM64 与 Windows AMD64 测试二进制交叉编译 PASS。
- AWS Ubuntu ARM64 / Linux inotify：Watch 50 轮、订阅 10 轮、race、vet PASS。
- 这补齐的是 Watch 协议和原生监听回归覆盖；Windows 真机、FUSE 内核通知集成和完整 Agent watcher 行为仍需单独验收。事件流不是无损审计日志。
- 说明与流程图：[RemoteWatch 文件变化通知与验收](./2026-12-04-remotefs-watch-validation.md)。


## 11. 2026-12-04 RemoteWatch FUSE 内核通知补充验收

- [PR #27](https://github.com/madou1217/ai_home/pull/27) 已合并，提交 `f8138a61`。在 AWS Ubuntu ARM64（Linux 7.0.0，`/dev/fuse` 可用）运行真实内核 FUSE watched mount：远端文件写入后的内容/目录项失效、负目录项 create 失效、identity-matched `FUSE_NOTIFY_DELETE` 均通过。
- 内核通知集成测试连续 50 轮 PASS；Race 下连续 5 轮 PASS；原有只读 FUSE 内核 round-trip、启用 opt-in 后的完整 remotefsmount 包测试、Race 包测试、Vet 均 PASS。
- 该集成测试真实跨越 Linux FUSE 内核，但远端 authority/transport 为进程内确定性模拟；不能据此宣称 Mac→AWS 真实网络传输的全链路已验收。
- Windows/WSL 真机、生产挂载启用缓存、非零 TTL、生产可写挂载均不在本次验收范围。


## 12. 2026-12-04 RemoteWatch 会话替换连续性验收

- [PR #28](https://github.com/madou1217/ai_home/pull/28) 已合并，提交 `3af3c0c7`。新增原生 Watch 生命周期回归：旧 connector session 关闭后 watcher 不销毁；新 session 对同一 workspace/root 重新绑定后继续使用原 generation 和递增 cursor；workspace 替换、root identity 变化、root 路径被替换、lifetime 已关闭均拒绝重新绑定。
- Mac mini M4 / Darwin：`go test -count=30 -run '^TestWatchLifetime'`、workspaceconnector race、vet 全部 PASS。
- AWS Ubuntu ARM64 / Linux：同一组 30 轮、race、vet 全部 PASS。
- 该项证明本机原生 Watch source 能跨 connector session replacement 保持生命周期和游标连续；不是物理 Mac↔AWS WebSocket E2E。Mac↔AWS 真实 Connector 数据面和断网/重连故障注入仍待验收。

## 13. 2026-12-04：main 原生回归复核（Mac mini M4）

- 复核基线：`570441cdb02c75d99b8499754099c41f9fc94c3d`（`main` 与 `origin/main` 当时一致）；Mac mini M4、macOS 27.2.1、Go 1.27.3、arm64。
- `go test -count=1 -timeout=8m ./internal/adapters/workspaceconnector ./internal/adapters/workspaceconnectorapi ./internal/runtime/workspaceconnector ./internal/runtime/networkfabric ./internal/host/aihserver ./cmd/aih`：退出 0。Connector、Workspace Runtime、Network Fabric、AIH Server、CLI 测试 PASS；`workspaceconnectorapi` 无测试文件，仅随命令完成编译。
- `go test -race -count=1 -timeout=10m ./internal/adapters/workspaceconnector ./internal/runtime/workspaceconnector ./internal/runtime/networkfabric`：退出 0。
- 同一批目标包 `go vet`：退出 0。
- 初次把 Linux 专用 `internal/adapters/remotefsmount` 放进 macOS 测试命令时，因 build constraints 排除全部 Go 文件而失败；随后按平台拆分并在 macOS 重跑正确目标。此项不是产品回归失败，也不计为 remotefsmount 测试通过；该包仍需 Linux 真机验收。
- 日志位于 `.test-artifacts/closure-recheck-20261204/`：`mac-targeted-go-test-platform-correct.log` SHA256 `9c868c5c8b5f351d959bdff4a7e49ad7e929fd5d804aa457b4b958ecf1085270`；`mac-targeted-race.log` SHA256 `085462e1a93f8e4f4ba8e63d0e795325348cc1f5b630350f528e5e28632c872d`；`mac-targeted-vet.log` SHA256 `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`（vet 无标准输出，退出码 0）。
- 本轮未修改任何 R01–R18 状态；此复核只证明当前 Mac 原生目标包回归，不证明跨设备 Connector/FUSE 数据面、Linux/Windows 真机、P2P 或生产放行已闭环。


## 14. 2026-12-04 Workspace Watch / PTY 真实链路补充

- **R03 / R04：** Mac mini M4 APFS 权威目录经 AWS Ubuntu ARM64 Linux FUSE 真实读取和写入；Mac 端独立核对文件字节与 SHA-256。初次目录 `fsync` 测试发现 `EOPNOTSUPP`；随后已修复并完成真实 APFS↔AWS FUSE 根目录、子目录、文件与父目录 fsync 复验，见第 15 节。
- **R05：** Mac↔AWS 真实 Workspace Connector Watch 返回 `darwin-fsnotify-v1` 创建/修改事件，generation/cursor 连续；Watch CLI 在要求 Lease 的 Workspace 上执行 authority 检查、只读 Lease open、Watch 携带 Lease、续租与关闭重试。15 秒持续监听后 SIGINT 正常退出（exit 0）。测试路径使用 SSH 本地转发，不计为原生 P2P。
- **R06：** 修复 `workspace pty open-owned/cancel-owned` 只传 Journal、遗漏 Connector ID 与 Root Identity 的问题。补充身份校验测试和 CLI 构建；真实 `pty inspect` 已返回三项身份，`open-owned` 已通过身份校验并进入人工审批门禁。命令尚未执行，等待用户在 AIH 中批准。
- 详细证据、流程图、限制和测试范围：[Workspace Watch 与 PTY 真实链路补充验收](./2026-12-04-workspace-watch-pty-e2e.md)。

## 15. 2026-12-04 RemoteFS 文件与目录 fsync 真机验收

- Linux FUSE 节点新增 `NodeFsyncer`：目录 fsync 重新查询并验证 authority identity；文件句柄显式委派 `FileFsyncer`，避免覆盖原有文件数据同步。目录项 mutation 在 authority 完成前同步受影响父目录。
- AWS Ubuntu 26.04.1 ARM64 / Linux 7.0.0-1018-aws 原生执行完整 `remotefsmount` Linux ARM64 测试二进制，exit 0（5.62s）：只读 `/dev/fuse` 内核挂载目录 fsync、identity 替换 `ESTALE`、普通文件句柄委派、读句柄重绑、模糊写不重放、Lease 退休、ACL/replacement policy 和 Watch FUSE 内核失效均 PASS。
- AWS ARM64 实验性可写 FUSE 实际挂载 Mac mini M4 APFS 权威目录：根目录、子目录、文件和父目录 fsync 均 PASS；Mac 独立读取 AWS 创建的文件，SHA-256 一致。使用 SSH 本地转发，不计为原生 P2P。
- 该项只关闭 Linux FUSE 文件/目录同步回调缺陷；同一读/写 FD 跨真实 SSH 隧道断线和 Connector Session 替换已通过。生产可写挂载仍未注册；掉电恢复、任意并发写、完整 POSIX/NTFS、Connector/Hub/Server 进程重启、在途 mutation 响应丢失仍未闭环。
- 详细验收：[RemoteFS 文件与目录 fsync 真机验收](./2026-12-04-remotefs-directory-fsync.md)。


## 16. 2026-12-04 RemoteFS Journal 重启安全回归

- **R04 / R17：** 新增 Journal close/reopen 测试，验证未决 Intent 与 Ambiguous 持久保留并阻止后续写入；Committed 结果按原 operation ID 返回且不重复执行；不同 Workspace / Authority 不能复用同一 Journal。Mac mini M4 原生测试、race、vet 均 PASS。
- 这只是 Journal 数据层的进程关闭/重新打开验证，不代表真实 Connector / Hub / Server / FUSE 客户端崩溃恢复，也不代表掉电持久化或在途 mutation 响应丢失已闭环。
- 详细证据：[RemoteFS Journal 重启安全验收](./2026-12-04-journal-restart-recovery.md)。


## 17. 2026-12-05 Connector MutationOutcome write-plane dispatch

- **R04 / R17：** 新增 `internal/adapters/workspaceconnector/write_plane_test.go`。通过实际 `mountLeasePlane.dispatch` 与 `dispatchWritePlane` 验证 `OperationMountMutationOutcome`：writable lease 可路由到 write plane；read-only lease 被拒绝；缺少 lease 的请求被拒绝。Mac mini M4 adapter/runtime 测试、race、vet 通过。
- 该测试覆盖 Connector 内部 dispatch 与 managed-lease 门禁，不代表真实 WebSocket / Hub / AWS 跨设备 RPC 故障注入。R04 / R17 仍保持“部分完成”。
- 详细证据：[RemoteFS Journal 重启安全验收](./2026-12-04-journal-restart-recovery.md)。


## 18. 2026-12-05 RemoteFS before-Finish crash-window

- **R04 / R17：** 新增 `internal/adapters/remotefs/mutation_intent_crash_window_test.go`。通过独立 helper 进程故障注入，在真实文件写入、fsync、read-back 后、Journal `Finish` 前 `os.Exit(0)`；重开后原 operation 仍为 `Intent`，`WriteReady`、同 ID 重试和新 ID 写入均返回 `ErrUnresolved`，外部 marker 未被覆盖。
- Mac mini M4 原生测试、race×3、vet 通过；Linux ARM64 与 Windows AMD64 测试包交叉编译通过。
- 该测试证明不确定结果时 fail-closed、不自动重放；不代表生产 Connector / Hub / Server / FUSE 服务重启、真实跨机 RPC、SIGKILL 落在 syscall/SQLite commit 中间或掉电恢复。R04 / R17 仍保持“部分完成”。
- 详细证据：[RemoteFS Journal 重启安全验收](./2026-12-04-journal-restart-recovery.md)。


## 19. 2026-12-06 R01–R18 全面并行开发、四物理机真机验收与独立安全审查

- **开发与安全基线（`0dfb8b36b..06270f4f6`）：** 在独立集成工作树并行完成 5 个工作包（P01–P10 全范围，零修改并行 C08 `internal/adapters/networkidentity/clipboard_*`，零新增/修改测试文件）：
  - **WP-1（P02 RemoteFS，R04/R17）：** 合入 PR #54 协作追加并修复 5 项审查缺陷（`777539553`、`9db1e544a`）；实装在线 quarantine 压缩、`0444` 只读对象创建、复合 `Setattr`、Darwin `SYS_FSETATTRLIST`/mount guard、APFS 仅大小写重命名、Windows 线程级 `SeRestorePrivilege`/只读清理、>15s 写门禁自动恢复（`30ff4bdd0`）；真机 Git 测试暴露并修复三项 POSIX/FUSE 实战缺陷——路径级 `chmod/times` 推进同租约存活句柄（`5d0988e2d`、`a73401e1c`）、断连重开客户端 `writeWitnesses` 同步（`4d694c516`）、`watch_linux.go` 避免误撤活目录 dentry 破坏 `getcwd()`（`06270f4f6`）。
  - **WP-2（P06 Network Fabric / SSH / Proxy，R09–R14）：** 实装 Fake-IPv4/v6 与 `utun`/`br-` 过滤、RFC 5389/8489 STUN/ICE、`signaling_v3`、HMAC 打洞、QUIC keepalive、Happy-Eyeballs 评分、Relay 遥测（`378328f7b`）；C12 统一 `ServiceListener`/`ServiceDialer`/`FabricHTTPTransport`/`ServiceProxyBorrow`（`0c9f7e494`）；SSH Windows pipe/macOS Agent/passphrase/IPv6/`DialContext` 与 Proxy `--fabric`/`--peer` 重连/诚实 `ssh-forward`（`d26b23a84`）。
  - **WP-3（P03 Watch/PTY/E07，R05/R06/R18）：** Watch 停自旋、Linux 子目录删除与 FUSE 缓存失效（`c3413d431`）；跨 OS 进程/PTY 隔离加固（`3b164e07a`）；持久化 SQLite `permissionbroker` 与 `WriteConflictTracker`（`2a04cee7a`）。
  - **WP-4（P01/P04/WebUI/K02，R01/R07/R18）：** Remote Targets 过滤前分页与实时 preflight（`186220f8b`）；13 Harness 协作与 F09 拓扑 API + Thinking 压缩恢复（`dfadd2c81`）；WebUI 全面升级且全仓 ESLint 901→**0**、TypeScript 31→**0**（`a1942a70c`）。
  - **WP-5（P07/P08/P10，R15–R18）：** Clipboard opt-in `OSBridge` + `--headless`（`5dd273f44`）；统一遥测、`RateLimiter`/`SecurityAuditLogger`、`aih bench`（`efc641c76`）；`aih doctor`、Windows SCM/Linux linger/多角色 autostart、`AIH_REQUIRE_SIGNED_PLUGINS=1`、SIGHUP CA 热重载、DR 快照、`aih install rollback`（`acdd3f096`）。
- **独立安全与架构审查（FINAL VERDICT: `APPROVE`）：** 独立审查子代理初审提出 20 项问题（2 CRITICAL / 4 HIGH / 7 MEDIUM / 7 LOW），在 `5149e6d0c`（27 文件 +545/-102）全部修复并通过复审 `APPROVE`；后续真机缺陷修复 `5d0988e2d`、`a73401e1c`、`4d694c516`、`06270f4f6` 均经独立审查员复核并维持 `APPROVE`。
- **四物理机 + WSL2 真实端到端验收（证据归档 `.test-artifacts/r01-r18-delivery-20261206/`）：**
  - **Suite 1（Mac APFS ↔ AWS ARM64 `/dev/fuse`）：** 6 并发无批量写者 1200/1200（`404.30s`，双端 SHA-256 `f247d450...`）；真实 AWS Server `SIGKILL`（PID `2751893`→`2761563`）后同 6 FD 续写至 1320/1320（双端 SHA-256 `3b386485...`）；外部等长修改两次 `EAGAIN` 且保留 `EXTERNAL`。
  - **Suite 1B & 1E（`06270f4f6`）：** 链式 symlink 逃逸拒绝；`cd` + `git init`/`config`/`add`/2×`commit` + Mac APFS `git fsck --full` PASS；270 次并发原子替换 PASS（`1245.69s`，Mac `namespace-retained` 压缩至 `220 < 256`）；Darwin `futimens`/APFS 仅大小写重命名/相对 symlink、RemoteWatch 双向失效 PASS；AWS Linux 7.0 真实 `/dev/fuse` 内核 `-race`（`AIH_TEST_FUSE_MOUNT=1`）全过。
  - **Suite 4 & 4B（多平台权威端 ↔ AWS ARM64 `/dev/fuse`）：** Ubuntu Desktop x86_64 ext4（SHA-256 `32b3ea02...`）与 Windows 11 x64 Build 26300 NTFS（10× 原子替换 + fsync SHA-256 `f5786613...` + `windows-fsnotify-v1` seq 50–51 + 原生 Windows Go 回归）均真机 PASS。
  - **Suite 3C（跨机 Fabric）& Suite 2/5/5C/6/H03/WebUI：** Mac↔Ubuntu Direct mTLS TCP（41ms）、Peer-Relay mTLS（77ms）、信任撤销 `network_node_revoked` PASS；F05/F09 5 Harness 幂等与 ACK（`146ms`）PASS；Gateway + `claude`/`codex`/`opencode`/`pi` 真实 BYOK 推理 PASS；收紧版 macOS SBPL PTY（无 `/dev/ttys*` 通配）审批执行 `uname -a`（`isolated:true, exitCode:0`）PASS；`AIH_REQUIRE_SIGNED_PLUGINS=1` 无签名 HTTP 400 / Ed25519 签名 HTTP 200 PASS；DR 快照+篡改拒绝+恢复 PASS；4 页无头 Chrome 视觉审计零 `ant-alert` 零粗左边框 PASS。
- **如实边界与外部阻塞：**
  - **R16/G06 未超越 SSH 对照：** 零 TTL 实验性 FUSE 经 305ms 悉尼 SSH 转发 `statCold` p50 `2238ms` / `2MiB` 写 `0.087` 读 `0.031 MiB/s`（并发 4×512KiB 遇 WS 断连 15.3s 安全 `EIO`），慢于同链路 SSH ControlMaster（`stat` p50 `621.65ms`，写 `0.317` 读 `0.535 MiB/s`）。
  - **外部阻塞保持原状：** B06（AWS SG 仅 TCP 22，无 3478 权限）、H04（WireGuard/CF 生产配置）、J04（宿主机开机服务注册需显式授权）、I05（24/48h soak 与真实掉电）、B04（MacBook 公网 IPv6 可选非阻塞）、P07 C08 核心（并行会话独占）。
  - 详细数据面记录见 [2026-12-05 Mac ↔ AWS Native Workspace E2E 第 9 节](./2026-12-05-mac-aws-native-workspace-e2e.md#9-2026-12-06-完整六写者并发server-sigkill-恢复git原子保存压缩与多平台权威端验收)。

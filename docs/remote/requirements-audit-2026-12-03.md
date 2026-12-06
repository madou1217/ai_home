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
| R01 | 统一远程执行目标：Server、Workspace、Harness、Provider、账号、模型 | 部分完成 | Target resolver、API、CLI、WebUI 已实现；所有组合的真实启动和模型推理仍需验收 |
| R02 | 本地 Workspace Connector：授权目录、文件工具、命令、后台 Job、审批 | 部分完成 | Enrollment、WebSocket、文件 RPC、Job、审批和 Codex/Claude MCP 通道已有真实测试；所有 Harness 的原生工具循环未完成 |
| R03 | AWS Agent 直接开发 Mac 项目，不做 Mirror | 部分完成 | AWS ARM64 FUSE + Mac APFS；12-03 AGY 在隔离工作区完成读取、编辑、Mac 命令并返回 end_turn；12-04 AWS ARM64 临时 FUSE 挂载 Mac APFS 权威目录并真实读写（手工 CLI，不是 Agent 推理）；生产和全 Harness 未通过；12-05：Mac mini M4↔AWS Ubuntu ARM64 真实 Native Workspace Connector + Linux FUSE 访问 Mac APFS 合成权威目录，双向读写和重启后新开文件通过；SSH 转发、非 P2P，非 AGY 真模型推理，非生产。 |
| R04 | RemoteFS：真实读写、原子保存、目录/链接语义和安全恢复 | 部分完成 | AWS/Mac APFS-backed FUSE 已实测读写、文件 fsync、watch 和重连后新读写；12-04 Mac mini↔AWS ARM64 真实 Connector/FUSE 临时链路读写成功，Mac 独立核对字节和 SHA-256。初次目录 fsync 暴露 `EOPNOTSUPP`，已在 Linux FUSE 补齐 `NodeFsyncer`，正确委派普通文件 `FileFsyncer`，并在 AWS Ubuntu 26.04.1 ARM64 实际 `/dev/fuse` 可写挂载 Mac mini M4 APFS 权威目录验证根目录/子目录/文件/父目录 fsync、创建写入和 Mac 端独立 SHA-256；identity 替换 fail-closed。该修复只关闭 Linux FUSE 目录同步回调缺陷，生产可写挂载未注册。详细证据见[目录 fsync 真机验收](./2026-12-04-remotefs-directory-fsync.md)。3 个租约均获关闭确认；Linux nsfs 修复已在 AWS ARM64 与实体 Ubuntu MacBook x86_64 验证。PR #22（取代旧 PR #17）已于 12-04 合并（`36637053`）：读句柄重绑、租约身份保留和三类传输错误恢复；实体 MacBook x86_64 与 AWS ARM64 的 opt-in Linux `/dev/fuse` 内核 FUSE 只读挂载、目录/文件读取与 EROFS 写拒绝均通过（fake Client，不是跨机 Connector 数据面）。PR #25（`3bc6ea0e`）已合并：终止性错误后保留最后已确认 Lease，由挂载所有者统一回收，回收失败可被调用方观察。同一读/写 FD 跨真实 SSH 隧道断线和 Connector Session 替换已通过（Mac APFS 独立核验 SHA-256）；12-04 新增 Journal close/reopen 回归：Intent/Ambiguous 持久保留并阻止新写，Committed 结果按原 ID 返回且不重放，错误 Workspace/Authority 被拒绝；Mac M4 race/vet 通过（仅 Journal 层进程重开，不是实际服务重启）。新增 authority helper-process 退出/重开集成测试：真实 MutationWrite 已 commit 后 helper 直接 os.Exit 丢弃响应；父测试进程重开后 MutationOutcome + 同 ID Execute 返回原回执，外部文件标记不被覆盖；Mac M4 race×3/vet PASS。PR #35（6b56772）已合并：authority helper-process commit 后退出、重开查询与同 ID 不重放；PR #37（4d7fbd1）已合并：Connector write-plane writable/read-only/missing lease dispatch 门禁测试通过。另新增 before-Finish crash-window 独立进程故障注入：文件写入/fsync/read-back 后、Journal Finish 前退出；恢复后保持 Intent 并拒绝同 ID/新 ID 写入，外部标记不被覆盖（Mac M4 race×3/vet PASS；Linux ARM64/Windows AMD64 测试包交叉编译 PASS）。仍未闭环：生产 Connector/Hub/Server/FUSE 服务进程重启、真实跨机 mutation 响应丢失/退休故障注入、任意同用户并发写入、完整 POSIX/NTFS、掉电恢复。新增 Linux FUSE 客户端 lost-response 单测：模拟 authority 已提交但响应超时，客户端查询原 ID 并验证只执行一次；`unknown` / `ambiguous` 不重放并关闭写入门禁。PR #32 已合并（`bbb1f9ba`）；Linux 原生 Test/Race/Vet/CLI+Server Build PASS；Windows / Web CI PASS；fake authority 不等于真实跨机故障注入。另新增 Connector/Hub/WebSocket loopback lost-response 独立进程 E2E：commit 后 response frame 前退出，Hub 观察断连，recoverable re-enroll 后 MutationOutcome 恢复原回执；同 ID replay 不覆盖 marker、不同 payload 冲突拒绝（Mac M4 adapter full Test/Race、目标 Race×3、runtime/vet PASS；Linux ARM64/Windows AMD64 test cross-build PASS；Linux 原生 CI 首轮 PASS；Windows 首轮暴露首次绑定顺序冲突，已修复空私有 retained 目录误判并增加非空/既有 Journal 拒绝测试；PR #42 最终 head 的原生 Windows RemoteFS/Connector、Linux build/test/vet、Web Build、Provider Contract 全部 PASS。另新增 `connector_server_restart_test.go`：独立 Server/Hub 子进程在 Connector 已提交 Journal、响应帧仍被测试屏障扣住时被强制终止；使用同一 SQLite appstate 数据重启 HTTP/Hub，recoverable re-enroll 后 Workspace/Connector ID 保持，MutationOutcome、同 ID 不重放及不同 payload 冲突均验证（Mac M4 目标 Race×5、Connector 全包 Test/Race、runtime Test、Vet、Windows/Linux test cross-build PASS；PR #45（`ec887f4`）已合并；原生 Windows/Linux package tests、Linux race/build/vet PASS）。以上是 loopback 进程故障注入，不是 AWS↔Mac WAN 或生产服务验收。详见[Journal 重启安全验收](./2026-12-04-journal-restart-recovery.md)；12-05：新增真实跨设备文件操作矩阵（mkdir/create/write/append/rename/truncate/chmod/stat/unlink/rmdir）、文件/子目录/FUSE 根目录 fsync；Mac 独立 SHA-256 一致；同一打开 FD 跨隔离 AWS Server 进程重启继续读写。仍缺生产放行、Windows/WSL、并发写、原子替换/链接全矩阵和掉电恢复。；Windows authority 当前明确拒绝 `MountReadlink`、`MutationSymlink` 和 NTFS reparse points；symlink/junction 语义尚未闭环，不能宣称完整 NTFS/POSIX 目录链接兼容。；Windows authority 同时拒绝 link count>1 的多硬链接文件；hardlink 语义也未支持。；12-05：PR #51（Windows run `47513698411`）原生 runner 实测通过：目录 Junction 不可穿越、`MountReadlink` 明确拒绝、工作区外硬链接别名不可读，外部哨兵字节保持不变。PR #52（run `47514635539`）新增的 NTFS 原子替换 50 次连续压力测试 PASS（0.979s）；PR #51 首次尝试中的单次 `stale_handle` 未在失败 job 重跑及 50 次压力复测中复现，压力门禁保留在 CI。此为安全 fail-closed 边界，不宣称 POSIX symlink/hardlink 兼容；用户 Windows 主机 E2E 仍待执行。 |
| R05 | RemoteWatch：文件变化双向实时可见 | 部分完成 | PR #26（`ae447445`）：Darwin/Linux 原生 Watch、目录拓扑 reset、ring overflow、root identity fail-closed、ack/replay；Mac/AWS ARM64 重复测试、race/vet PASS。PR #27（`f8138a61`）：AWS Linux `/dev/fuse` 真实内核内容/目录项失效、负目录项 create、identity-matched delete；内核测试 50 轮、race 5 轮 PASS。PR #28（`3af3c0c7`）：connector session replacement 后 watcher 生命周期保留、generation/cursor 连续、workspace/root identity fail-closed；Mac mini M4 + AWS Ubuntu ARM64 各重复 30 轮，race/vet PASS。12-04 新增真实 Mac↔AWS Connector Watch：Darwin fsnotify 创建/修改事件返回并推进 cursor，15 秒长轮询 SIGINT 正常退出；Watch CLI 已补齐只读 Mount Lease、续租和可确认关闭。该轮经 SSH 转发，不计为原生 P2P。Windows/WSL 真机、所有 Harness watcher、跨平台事件语义等价和无损审计流仍未完成；12-05：真实 Mac↔AWS Connector Watch 双向事件：Mac create、AWS FUSE create/write，darwin-fsnotify-v1 generation 连续，sequence 56–58，reset=false；使用 SSH 转发。PR #51（Windows run `47513219896`）原生 Windows runner 的 `TestWatchNativeMutationAndTopologyReset`、`TestWatchRingOverflowRequiresRescanAndRetainsContiguousTail`、`TestWatchRejectsReplacedAuthorityRoot` 全部 PASS（Windows fsnotify backend）。用户 Windows 主机、WSL2 及全 Harness watcher 仍待验。 |
| R06 | RemoteExec / PTY：命令在正确设备执行，输出可观察、可恢复 | 部分完成 | Mac structured command、持久 Job、PTY 和部分 AGY Hook 已验；12-04 修复 `pty open-owned/cancel-owned` 缺失 Connector ID / Root Identity 的 CLI 请求绑定，并补身份 fail-closed 测试；真实 `pty inspect` 已返回权威身份，`open-owned` 已进入用户审批门禁，`uname -a` 尚待用户批准后执行。全原生终端拦截、跨 Hub/OS 崩溃恢复和严格沙箱未完成 |
| R07 | Multi-Agent / Multi-Harness 通用，不绑定 AGY | 部分完成 | Provider-neutral 组合及 AGY、Codex、Claude、Pi、DSH、OpenCode Adapter 已有；AGY 真模型读写/命令已验；Codex 0.173.0 已验原生协议及 Mac-backed FUSE 线程（空认证配置，无真实推理）；AWS Ubuntu ARM64 的 `com.meadeo.ai_home.service` 已启用且运行，`Restart=always`/`RestartSec=5s`，当前 `NRestarts=0`，journal 有一次 stop/start 后恢复监听 9527/9528 的记录；这只证明服务管理器监督/启动，不证明 Gateway 状态、历史压缩或 Thinking-on 恢复。其他 Harness 的真实模型驱动跨机读写/执行、跨 Agent ACK/持久会话、Thinking-on 与历史压缩恢复仍需逐项验收（F01–F09） |
| R08 | Mac、Windows、Ubuntu Desktop、WSL2、AWS Linux 完整支持 | 部分完成 | SSH 已通过 Mac mini→Windows、实体 MacBook Ubuntu、Windows→WSL2；Linux RemoteFS 写入保护已补实体 Ubuntu MacBook x86_64 真机回归；完整 Remote Workspace 仍集中于 AWS Linux + Mac，Windows/WSL2/Ubuntu Desktop 完整链路缺口保留；12-05：PR #45（ec887f4）原生 Windows runner 的 `Test RemoteFS and workspace connector (Windows)` 步骤 PASS；当前 Windows authority 明确拒绝 NTFS reparse points，`MountReadlink`/`MutationSymlink` 不支持，真实 Windows 主机完整可写、ACL、Job Object/WSL2 与重启恢复仍待真机验收。；Windows authority 对 link count>1 的多硬链接对象 fail-closed；hardlink/NTFS reparse point 语义未闭环。；12-05：从当时 main `b86327e`（构建时版本；main 代码验收基线为 `55da9e5`）在 AWS Linux ARM64（Go 1.27.3）成功交叉构建 Windows AMD64 `aih.exe`/`aih-server.exe`，PE32+；用户 Windows 真机运行与 NTFS 端到端仍待验收。；12-05：main 代码验收基线为 `55da9e5`；相较 Mac↔AWS E2E 测试树 `a7751a2` 领先 4 commits，差异为 Clipboard/文档，无 RemoteFS/Connector 代码差异。PR #51（run `47513698411`）原生 Windows runner 的 reparse/hardlink 边界测试、RemoteFS/Connector 全包测试及 Windows CLI/Server build 均 PASS；PR #52（run `47514635539`）原子替换 50 次连续压力测试 PASS。用户 Windows 主机 NTFS/ACL/Job Object/重启与 WSL2 E2E 仍待执行。 |
| R09 | 跨设备 SSH、正向/反向、跳板和自动重连 | 已通过（限定范围） | 12-03 Mac mini→Windows、实体 Ubuntu MacBook、WSL2 跳板及临时反向隧道实测；跨私网直接 LAN 反向连接失败，永久反向部署和其他拓扑不在已通过范围 |
| R10 | Network Fabric：设备身份、信任、授权、路径证据、fail closed | 部分完成 | NodeID、持久 trust/epoch、mTLS、path registry、凭据/重定向门禁已有证据；三平台双 TCP、AWS→Mac bulk、Mac QUIC/嵌套 relay 活跃连接撤销已有专项通过记录。生产业务全量接入、分布式撤销、插件迁移和独立审查未完成 |
| R11 | 供应商无关的原生 P2P/NAT 穿透 | 部分完成 | Mini↔Book 独立数值 IPv4 UDP 探针各收到 241 个认证包，不是 AIH 原生链路。双栈 Rendezvous/IPv6 v2/Fake-IP 防误路由已有 Mac mini、AWS ARM64、实体 Ubuntu x86_64 的 networkfabric 回归；完整 IPv4/IPv6 loopback→UDP punch→QUIC identity→Fabric channel→challenge echo 集成测试在三台设备各 3 轮通过（非跨设备公网验收）；AWS ARM64 networkfabric 原生重跑 PASS。PR #24 于 12-04 合并（`c3303adf`），双栈 Rendezvous/IPv6 v2/Fake-IP fail-closed 与 loopback 集成测试已进入 main。Mac mini M4 上 networkfabric/aihserver/CLI 测试、race、vet 均 PASS；AWS aihserver/cmd 物理测试尝试曾因磁盘 quota 在编译/链接阶段中止，不记为通过。AWS 当前 server 仅 loopback 且未启用 Fabric/P2P，入站无 TCP/UDP 3478；实例角色无权授权临时端口，未改安全组/防火墙。真实跨设备 AIH 原生公网 QUIC、NAT 矩阵、Relay 自动恢复仍待验 |
| R12 | IPv4/IPv6 双栈 | 部分完成（公网 IPv6 双机可选） | AIH 双栈 TCP/UDP、IPv6 v2 地址帧、同族配对和 Host 配置已在 Mac mini M4 与 AWS Linux ARM64 通过测试，networkfabric 回归在实体 Ubuntu x86_64 通过；PR #24 已于 12-04 合并（`c3303adf`）。Book 只有 link-local、无 IPv6 默认路由；用户明确公网 IPv6 双机直连不强求，因此不作为闭环阻塞项，保留为可选增强 |
| R13 | Relay、Tailscale、WireGuard、LAN 和自动路径回退 | 部分完成 | 12-04 Mac mini M4→AWS Ubuntu ARM64：AIH Fabric Tailscale adapter 经 tailnet-only Serve 的 IPv4/IPv6 endpoint probe 均 PASS；只证明单向 Overlay TCP adapter，不证明 AIH 原生 P2P 或每条 stream 的 direct/DERP 路由。反向、MacBook、WireGuard、direct→relay→direct 自动恢复仍未完成 |
| R14 | 远端代理借用：不泄露对端管理密钥 | 已通过（限定范围） | Mac→Windows、Mac→AWS→Windows 的 SSH/peer 出口借用真实通过；不是原生 P2P，也不代表所有出口插件已通过 |
| R15 | 跨设备 Clipboard E2EE、文本优先、分块、恢复和撤销 | 部分完成 | Mac/AWS/Windows 三物理机 Tailnet mailbox 双向加密、持久投递、恢复、撤销及三平台 CLI 有证据；12-03 预分配 ID、丢失回执恢复和过期密文逻辑容量维护已验（原生 runtime 129、Mac CLI 52、隔离 Chrome 26；限定源码独立审查通过）；离线精确备份指纹原生63+Mac CLI9通过，实验性独立见证启动拒绝原生57+Mac CLI/server13及限定GPT复审通过，[新手图文指南](./clipboard-e2ee-guide.md)。自动采集/粘贴、headless 在线操作、宿主开机服务、证书自动运维、长期 metadata 安全轮换/归档、更强防回退/异常恢复和全链路独立审查仍未完成；v10 双分段权威及有界增量归档已实际验（598项，65539行/单主体16385；独立复审欠账），见[指南37](./clipboard-e2ee-guide.md)。v10容量监测及精确物理缩容已验（645项，三平台），v10运行期磁盘常驻类型化查询已验（独立静态复审PASS，Mac实际18,652,013字节/114691行）；前两次补审PASS及恢复互斥136项已验；Mac/Windows超16MiB已验，紧凑目录真实32代（三平台，752项）已验，独立复审PASS；AWS大容量48项完整复验通过，三平台超16MiB已验；启动逐代认证磁盘归并三平台各180项及独立复审PASS（指南41）；v10离线逐代磁盘归并三平台各180项、CLI141项/独立复审PASS（指南42）；正式无损换代及恢复已验（32→1后第33次追加；Mac114691行6→2，独立源码/证据复审PASS，指南44）；不可合并的累计容量上限、单代解析流式化及生产仍未闭环 |
| R16 | 低延迟、高吞吐、QoS、多路径并超越 VS Code Remote SSH | 待验收 | RemoteFS 历史 4 KiB p50 约272ms、p95约345ms，6 MiB约0.94 MiB/s；AGY metadata RPC 约0.3s（SSH Relay）。尚无同条件 VS Code 对照、WAN p99 和可重复性能结论 |
| R17 | 断网、进程崩溃、睡眠、IP 变化后的可靠恢复 | 部分完成 | SSH 重连、Connector reconnect、mount lease 正常退休、Job/Journal 部分恢复有证据；PR #22（取代旧 PR #17）已于 12-04 合并，三类传输错误、读句柄恢复回归和三项 CI 通过；PR #25 于 12-04 合并，终止性错误的租约回收确认与失败回执可见性回归在 AWS ARM64 通过。Mac↔AWS 真实 FUSE 已验证同一读/写 FD 跨 SSH 隧道中断和 Connector Session 替换后继续读写，Mac APFS 独立 SHA-256 一致；新增 Journal close/reopen 回归，确认 Intent/Ambiguous 不重放、Committed 结果可幂等返回且跨 Workspace/Authority 不串用；Mac M4 race/vet 通过。另新增 Linux FUSE 客户端丢失响应单测，模拟已提交写入后的 timeout，验证按原 ID 查询、不重复执行及未决门禁；PR #32 已合并（`bbb1f9ba`）；Linux 原生 Test/Race/Vet/CLI+Server Build PASS；Windows / Web CI PASS。另新增真实 authority helper-process 退出/重开测试，验证已提交 mutation 的回执在进程退出后可查询且同 ID 不重放；Mac M4 race×3/vet PASS。PR #35（6b56772）已合并 authority helper-process commit/lost-response 恢复测试；PR #37（4d7fbd1）已合并 Connector MutationOutcome writable/read-only/missing lease dispatch 门禁测试。另新增 before-Finish crash-window 独立进程故障注入，文件已写入但 Journal 仍为 Intent 时不自动重放、后续写入 fail-closed（Mac M4 race×3/vet PASS；Linux ARM64/Windows AMD64 测试包交叉编译 PASS）。新增 Connector/Hub/WebSocket loopback 独立进程 lost-response E2E：commit 后 response 前退出，recoverable re-enroll 后 Outcome 恢复、同 ID replay 不重放、payload 冲突拒绝（Mac M4 full Test/Race、目标 Race×3、runtime/vet PASS；Linux/Windows test cross-build PASS；Linux 原生 CI PASS；Windows 首轮失败已定位为首次绑定顺序冲突并修复，PR #42 最终 head 原生 Windows/Linux CI 均 PASS。新增独立 Server/Hub 子进程在 mutation commit 后、WebSocket response 前被强制终止，SQLite Store 重开、Connector recoverable re-enroll、原 Workspace 身份与 MutationOutcome 恢复通过（Mac M4 目标 Race×5、adapter 全包 Test/Race、runtime、vet PASS；PR #45（`ec887f4`）已合并；原生 Windows/Linux package tests、Linux race/build/vet PASS）。仍未覆盖 AWS↔Mac 跨设备 RPC、生产 Connector/Hub/Server/FUSE 服务部署重启、掉电恢复与长时 soak。Wi-Fi 切换、整机休眠、24/48 小时 soak、磁盘满和完整灾难恢复未验；12-05：隔离 AWS Server/Hub 进程真实停止并重启；Connector 自动重连，Workspace/Connector 身份不变、Session 更新，FUSE mount 进程不变；同一未关闭 FD 在重启后继续写入、fsync、回读，Mac APFS SHA-256 一致。仍非生产部署重启/掉电/长时 soak。 |
| R18 | 安全生产化：OS 沙箱、服务常驻、签名、部署、回滚和审查 | 待验收 | 部分身份、审批、ACL、签名和三平台前台 resident 已验；交互 Console、回执/逻辑容量、离线精确备份指纹及限定 GPT 审查有证据。完整 OS 隔离、launchd/systemd/Windows SCM 开机恢复、证书运维、更强防回退/异常恢复（实验启动拒绝已验）、全链路独立安全审查、正式迁移发布未通过 |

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

## 19. 2026-12-06 同挂载协作追加 Session 见证

R04/R17：独立分支在 PR #53 基础上实现 append 前像回执、同挂载 peer 版本见证和严格重绑。真实 Mac APFS 六写者 Session reset 前后 120/120、Journal 重开 120/120 回执及外部修改拒绝通过；Mac 原生回归、Linux ARM64 cross-build/vet、Windows AMD64 cross-build 通过。尚未合并；FUSE 客户端真实跨设备同 FD 断线恢复、完整同时 open/逐条 1200 条、Windows/WSL 真机仍未验收；R04/R08/R17 不提升状态。详见[真实 E2E 验收报告](./2026-12-05-mac-aws-native-workspace-e2e.md#9-2026-12-06-同挂载协作追加的-session-恢复见证)。

# AIH 远程开发与网络系统 — Master Closure Ledger V2

**基准：2026-12-03 · 本文是维护规则和总入口，不是新的功能需求。**


## 当前设备基线（2026-12-29）

用户已明确 AWS server 不再存在；后续使用 MacBook、Windows、本机，以及可用时同 LAN 的 Intel Mac mini。按[无 AWS 设备基线与未完成边界](../remote/2026-12-29-device-baseline-without-aws.md)推进，不再要求恢复 AWS 或借用其推送出口。下文历史 AWS 表述保留作需求追溯，Agent/Server 的现行部署设备按该补充替换；原权威文件系统、多 Harness、安全、性能、24/48h 及生产门禁不因换设备关闭。

## 重要修正

V1 把仓库中的实现点拆成 98 项，但没有充分追溯到最初的业务目标。它容易让“新增了技术模块”替代“原始目标是否完成”的判断。

**V2 改为以原始需求 R01–R18 为唯一主线。** V1 的 98 项清单不再作为完成度依据；全部历史编号保留在[实施子项索引](../remote/implementation-checklist.md)，映射到原始需求，逐轮维护，不丢弃。以后每次汇报必须保留 R01–R18 全量状态，不能只汇报最近开发的内容。

## 唯一入口

- [远程开发与网络功能总览](../remote/README.md)：给普通用户看的首页。
- [原始需求核对与新计划](../remote/requirements-audit-2026-12-03.md)：R01–R18、原计划阶段、已完成/未完成证据和新推进顺序。
- [普通用户使用指南](../remote/user-guide.md)：SSH、Workspace Connector、代理借用的实际操作。
- [文档维护流程](../remote/documentation-process.md)：需求优先、测试后更新、流程图/截图要求和每轮汇报规则。
- [Mac ↔ AWS Native Workspace 真实数据面验收](../remote/2026-12-05-mac-aws-native-workspace-e2e.md)：APFS↔Linux FUSE 双向读写、fsync、Watch 与 Server 进程重启后同一 FD 恢复。
- [P2P 双机实测](../remote/2026-12-03-p2p-macbook-macmini-probe.md)：独立 UDP 直连证据和 AIH 原生 P2P 的边界。
- [双栈 Rendezvous 验收报告](../remote/2026-12-03-dual-stack-rendezvous-validation.md)：IPv4/IPv6 v2 地址帧、同族配对、loopback 集成测试及公网阻塞边界。

## 原始目标优先级

1. **Remote Workspace 是核心业务目标**：AWS Agent 直接使用 Mac 权威项目，不做 Mirror；文件读写、变更通知、远程命令、PTY、恢复和安全语义必须完整。
2. **Network Fabric 是共享基础设施**：统一设备身份、授权、传输、路径证据和安全策略，供 Workspace、Proxy、Clipboard 等业务使用。
3. **P2P 是一种传输能力**：需要真实证明 direct；Relay、SSH jump、DERP、outbound tunnel 必须如实分类。不能因为 P2P 是新话题就取代远程开发主线。
4. **多 Harness 是架构要求**：AGY 只是其中一个适配器，不得将公共核心绑定 AGY。
5. **生产就绪是独立门禁**：编译、隔离测试、真机验收和生产部署分别记录。

## 状态定义

| 状态 | 含义 |
|---|---|
| 已通过（限定范围） | 指定设备、系统、版本和场景有真实证据 |
| 部分完成 | 核心已实现，但仍有明确功能或验收缺口 |
| 待开发 | 原始能力尚未完整实现 |
| 待验收 | 代码存在，但缺少目标平台/故障场景的真实测试 |
| 外部阻塞 | 设备网络、权限或上游条件不满足 |
| 待复核 | 历史记录存在，但尚未对当前主线复核 |

禁止把交叉编译当真机通过、同机多进程当跨设备通过、SSH/Relay 当 P2P、协议启动当真实模型推理、前台实验当生产部署。

## 每次继续工作的固定流程

1. 先读本页、[原始需求核对表](../remote/requirements-audit-2026-12-03.md) 和对应原始设计。
2. 拉取/核对最新 main，记录 SHA；查看工作区和所有相关 Worktree，识别并行 Agent 的未提交内容。
3. 将用户新要求归入现有 R 编号；若确属新需求，先补原始需求和验收条件，不直接扩大开发范围。
4. 先审计已有代码和证据，再决定缺的是开发、测试、部署还是外部条件。
5. 只有确认原始未完成项后才开发；按小范围提交，频繁合并，不覆盖其他 Agent 工作。
6. 真实测试记录设备、系统、版本、命令、数据、退出码、日志和失败重试；不虚报范围。
7. 合并前同步更新用户指南、技术说明、验收记录、流程图和真实 UI 截图（有 UI 变化时）。
8. 合并后核对主分支和 CI；仅清理自己已合并、干净、无进程占用的 Worktree。未合并或 dirty 的工作区必须先核对归属，不能擅删。

## 每轮汇报的强制结构

- 本轮原始需求编号（Rxx）与目标。
- 已修改内容和实际验收结果。
- 失败、阻塞和未覆盖场景。
- Commit / PR / main SHA / CI / 证据位置。
- **R01–R18 全量状态**：无变化也注明“无变化”，不得省略已完成或未完成项；同步维护[98 项实施子项](../remote/implementation-checklist.md)，不得删除历史编号。
- 下一轮只从原始计划的未闭环项中选择；新增需求先入账。

## 文档原则

- 用户文档用日常中文；先说能做什么，再写操作步骤。
- 每项功能尽量采用“用途、准备、步骤、验证、限制、排障”六段。
- 用流程图解释操作顺序，用架构图解释数据流；真实 UI 截图必须来自真实运行版本。
- 示意图要标注“示意图”，不得伪装成截图。
- 最少文字表达完整信息；技术细节放专项文档，不堆到快速使用指南。

## 本轮审计结论

- 本轮已建立 R01–R18 原始需求追踪、普通用户入口、使用指南、文档流程及三张 SVG 示意图。
- 已记录 12 月 3 日 Mac mini↔Ubuntu MacBook 的独立 IPv4 UDP 直连探针；不将它计为 AIH 原生公网 P2P。
- AIH 双栈 Rendezvous 的 networkfabric 与完整 loopback→UDP punch→QUIC identity→Fabric challenge 测试已在 Mac mini、实体 Ubuntu x86_64、AWS ARM64 验证；这些是单机 loopback，不是跨设备公网 P2P。AWS ARM64 networkfabric 原生复验通过；aihserver/cmd 物理测试因磁盘 quota 中止。公网协调器需管理员授权 TCP/UDP 3478；当前实例角色无权开通，未修改安全组/防火墙。公网 IPv6 双机直连为可选增强。
- 截至 12-03 基准审计时，本轮没有新增运行时代码；12-04 后续补记见下文。整个推进期间没有更改生产网络/凭据，也没有删除或清理其他 Agent 的工作区。
- 具体状态和新计划以[原始需求核对表](../remote/requirements-audit-2026-12-03.md)为准。


## 2026-12-04 持续推进补记

- **R04 / R17：** [PR #25](https://github.com/madou1217/ai_home/pull/25) 已合并（3bc6ea0e）。终止性错误后保留最后已确认 Lease，由挂载所有者执行有界退休；回收失败回执可见。AWS Ubuntu ARM64 最终 head 的包测试、race、vet、opt-in Linux /dev/fuse 内核回归均 PASS。真实跨设备 Connector/FUSE 断线回收故障注入、生产可写挂载仍未完成。
- **R05：** [PR #26](https://github.com/madou1217/ai_home/pull/26)（`ae447445`）补齐 Darwin/Linux 原生 Watch、目录拓扑 reset、ring overflow、root identity fail-closed、ack/replay；Mac 与 AWS ARM64 重复测试、race、vet PASS。[PR #27](https://github.com/madou1217/ai_home/pull/27)（`f8138a61`）在 AWS Linux 7.0 ARM64 真实 `/dev/fuse` 上验证内容/目录项失效、负目录项 create、identity-matched delete，内核测试 50 轮、race 5 轮 PASS。[PR #28](https://github.com/madou1217/ai_home/pull/28)（`3af3c0c7`）验证 connector session replacement 后原生 watcher 生命周期、generation/cursor 连续性与 root/workspace identity fail-closed；Mac mini M4 和 AWS Ubuntu ARM64 各 30 轮、race、vet PASS。仍未闭环：物理 Mac↔AWS WebSocket/Connector 真实数据面与断网重连 E2E、Windows/WSL 真机、全 Harness watcher、跨平台事件语义等价、无损审计流、生产缓存策略。
- **R11 / R12：** [PR #24](https://github.com/madou1217/ai_home/pull/24) 已合并（`c3303adf`）：双栈 Rendezvous、IPv6 v2 framing、同族配对、Fake-IP fail-closed 与 loopback 集成测试进入 main；Mac mini M4 的 networkfabric/aihserver/CLI 测试、race、vet、Darwin CLI build、Linux ARM64 交叉构建，以及 AWS ARM64 networkfabric/RemoteFS 测试、vet、只读内核 FUSE 复验均 PASS。真实跨设备 AIH 原生公网 IPv4 QUIC 仍受协调器 TCP/UDP 3478 入站权限阻塞；公网 IPv6 双机直连为可选。
- **公网 P2P 外部门禁：** AWS 协调器没有 UDP/TCP 3478 入站，实例角色对安全组 ingress dry-run 返回 UnauthorizedOperation。未修改安全组或防火墙；需使用已有授权协调器或经管理员批准、仅允许两端公网 IPv4 /32 的临时规则，才能做真实 AIH 原生公网 IPv4 QUIC 双向数据验收。公网 IPv6 双机直连按用户要求为可选，不阻塞。
- **生产影响：** 本轮未重启或修改 AWS 生产服务、生产挂载、凭据、网络规则或安全组。

## 原始技术资料

- [Remote Execution Target 设计](../superpowers/specs/2026-11-22-remote-execution-target-design.md)
- [Remote Execution Target 实施计划](../superpowers/plans/2026-11-22-remote-execution-target.md)
- [Remote Workspace V2](../remote/2026-11-29-remote-workspace-v2.md)
- [Network Fabric P0](../superpowers/specs/2026-11-30-network-fabric-p0.md)
- [Network Fabric P1](../superpowers/specs/2026-11-30-network-fabric-p1.md)
- [Network Fabric 验收台账](./network-fabric-acceptance.md)
- [代理借用与 P2P](./proxy-borrowing-and-p2p.md)
- [SSH / WSL 真机验收](../remote/2026-12-03-cross-platform-ssh-wsl-closure.md)

## 2026-12-04 Mac mini main 原生回归复核

- 当前复核 SHA：`570441cdb02c75d99b8499754099c41f9fc94c3d`；Mac mini M4 / macOS 27.2.1 / Go 1.27.3 / arm64。
- Workspace Connector、Workspace Runtime、Network Fabric、AIH Server、AIH CLI 现有测试通过；Connector、Workspace Runtime、Network Fabric race 通过；对应目标包 `go vet` 通过。`workspaceconnectorapi` 无测试文件，仅计编译。
- 证据及哈希见[原始需求核对表第 13 节](../remote/requirements-audit-2026-12-03.md#13-2026-12-04main-原生回归复核mac-mini-m4)。Linux 专用 `remotefsmount` 未在 macOS 上计入测试，须在 Linux 真机执行。
- 该轮不改变 R01–R18 状态，不替代 Mac↔AWS 真实 Connector E2E、Windows/WSL 真机、原生公网 IPv4 P2P、Relay 故障恢复及生产放行门禁。


## 2026-12-04 Workspace Watch / PTY 补充

- **R03/R04：** AWS ARM64 FUSE 真实读写 Mac mini APFS 权威目录，Mac 独立校验字节和 SHA-256；文件 fsync 通过，初次目录 fsync 测试暴露 `EOPNOTSUPP`，随后已在 Linux FUSE 补齐目录同步回调并完成真实 APFS↔AWS 内核挂载复验；具体边界见下节。
- **R05：** Mac↔AWS Connector Watch 实测 Darwin 创建/修改事件与 cursor 推进；Watch CLI 增加只读 Mount Lease、续租、关闭重试。15 秒监听后 SIGINT 正常退出。该测试经 SSH 转发，不计为原生 P2P。
- **R06：** owned PTY CLI 补齐 Connector ID / Root Identity 绑定及安全校验；真实 inspect 通过，PTY 命令仍等待用户审批。
- 详细验收：[Workspace Watch 与 PTY 真实链路补充验收](../remote/2026-12-04-workspace-watch-pty-e2e.md)。

## 2026-12-04 RemoteFS 文件与目录 fsync 真机验收（R04）

- Linux FUSE `NodeFsyncer` 已实现：目录 fsync 重新验证 authority identity；普通文件句柄委派 `FileFsyncer`，不截断文件数据同步。Create/Mkdir/Rename/Unlink/Rmdir/Symlink 在 authority 返回前同步受影响父目录。
- AWS Ubuntu 26.04.1 ARM64 / Linux 7.0.0-1018-aws 原生执行完整 `remotefsmount` 测试二进制 exit 0；真实 `/dev/fuse` 挂载 Mac mini M4 APFS scratch Workspace，根目录、子目录、文件和父目录 fsync 均 PASS；Mac 独立读取并校验 SHA-256 一致。经 SSH 本地转发，不是原生 P2P。
- 该项只关闭实验性 FUSE 文件/目录同步缺陷；同一读/写 FD 跨 SSH 隧道断线和 Connector Session 替换已通过；生产可写挂载、掉电恢复、任意并发写、Connector/Hub/Server/FUSE 客户端进程重启、在途 mutation 响应丢失、Windows/WSL 仍未闭环。
- 详细证据：[RemoteFS 文件与目录 fsync 真机验收](../remote/2026-12-04-remotefs-directory-fsync.md)。


## 2026-12-04 RemoteFS Journal 重启安全补充

- **R04 / R17：** 新增 `internal/adapters/remotefs/journal/journal_restart_test.go`，验证 Journal 关闭/重开后 Intent/Ambiguous 保留且阻止新写、Committed 结果按原 ID 幂等返回、Workspace/Authority scope mismatch fail-closed。Mac mini M4 原生测试、race、vet 通过。
- 该测试只覆盖 Journal 数据层 close/reopen；不把它写成真实 Connector / Hub / Server / FUSE 客户端进程崩溃恢复、在途 mutation 响应丢失或掉电恢复通过。R04 / R17 继续保持“部分完成”。
- Linux FUSE 客户端 lost-response fake-authority 回归随 PR #32 合并；Linux 原生 Test/Race/Vet/CLI+Server Build、Windows junction/installer、Web lint/build 均 PASS。该测试不是 Mac↔AWS 真实网络故障注入。
- 证据：[RemoteFS Journal 重启安全验收](../remote/2026-12-04-journal-restart-recovery.md)。


## 2026-12-05 RemoteFS authority process-exit recovery

- **R04 / R17：** 新增 `mutation_outcome_restart_test.go`。第一个独立 helper 进程执行真实 MutationWrite 并在提交后 `os.Exit(0)`，不关闭 Mutator、不返回 RPC 响应；第二个独立进程重新打开同一 Journal，`MutationOutcome` 和同 ID `Execute` 均返回原 committed 回执。父进程在两次执行间写入外部标记，确认 replay 未覆盖标记、未重复执行。Mac mini M4 原生测试、race×3、vet PASS。
- 该测试覆盖真实 authority 子进程退出/重开，不等于生产 Connector / Hub / AWS Server / FUSE 服务重启；也未覆盖 syscall/SQLite commit 中途 SIGKILL、掉电或跨物理设备网络故障。R04 / R17 仍保持部分完成。


## 2026-12-05 Connector MutationOutcome dispatch 补充

- **R04 / R17：** 新增 `internal/adapters/workspaceconnector/write_plane_test.go`，验证实际 `mountLeasePlane.dispatch` → `dispatchWritePlane` 路由：writable lease 可查询 MutationOutcome；read-only lease 与缺少 lease 的请求 fail-closed。Mac mini M4 adapter/runtime test、race、vet PASS。
- 该证据只覆盖 Connector 内部 dispatch 与 Lease 门禁，不等同于 WebSocket / Hub / AWS 跨设备 RPC E2E。R04 / R17 继续保持“部分完成”。
- 详细证据：[RemoteFS Journal 重启安全验收](../remote/2026-12-04-journal-restart-recovery.md)。


## 2026-12-05 RemoteFS before-Finish crash-window recovery

- **R04 / R17：** 新增 `internal/adapters/remotefs/mutation_intent_crash_window_test.go`，在真实文件写入、fsync、read-back 后、Journal `Finish` 前通过独立 helper 进程 `os.Exit(0)`。恢复后 operation 保持 `Intent`；`WriteReady`、同 ID 重试和新 ID 写入均 `ErrUnresolved`，外部 marker 不被覆盖。Mac mini M4 原生测试、race×3、vet PASS；Linux ARM64 / Windows AMD64 测试包交叉编译 PASS。
- 该证据覆盖“文件已写入但 terminal receipt 尚未提交”的 fail-closed 安全底线，不等同于生产 Connector / Hub / Server / FUSE 服务崩溃、跨设备 RPC、syscall/SQLite commit 中途 SIGKILL 或掉电恢复。R04 / R17 仍为“部分完成”。
- 证据：[RemoteFS Journal 重启安全验收](../remote/2026-12-04-journal-restart-recovery.md)。

## 2026-12-05 R15 增量权威补记

- R15/C08：v10 真实有界增量归档、精确中断恢复、三平台598项；65539行和单主体16385实际运行通过。独立 reviewer 503/超时，按 AGENTS 明示 self-review 降级，非独立审查通过；未部署生产。详见[验收证据](./network-fabric-acceptance.md)及[指南37](../remote/clipboard-e2ee-guide.md)。长期代目录/磁盘类型化索引、容量监测、缩容、独立复审和生产端到端尚未闭环。R01–R14、R16–R18本轮无状态变化，保留[原始需求表](../remote/requirements-audit-2026-12-03.md)。

- R15/C08 后续：v10 容量报告、物理缩容及精确前后像恢复实装；三平台645项，65539行/16385主体缩容后实际重启，全链及活跃数据保留。见[指南38](../remote/clipboard-e2ee-guide.md)。独立 reviewer 503，本地复审降级记录；长期目录/磁盘类型化索引、>16MiB实际压力、独立复审及生产仍未完成。其余 R 状态不变。

- R15/C08：运行期磁盘常驻类型化索引接入实际 Store；三平台180项各，Mac故障专项、CLI与实际18,652,013字节/114691行验收通过，本补丁独立复审 PASS。见[指南39](../remote/clipboard-e2ee-guide.md)。启动与离线仍有界全量对账，长期目录换代、前两次独立补审及生产仍未闭环。其余R无状态变化。

- R15/C08 独立补审：增量与缩容两项补审均PASS，关闭错误及恢复互斥修复，136项Mac CLI专项；Mac/Windows真实18,652,013字节/114691行通过，AWS常规180项通过但字节专项SSH中断。长期代目录、启动/离线流式化及生产仍未闭环。其余R状态不变。

## 2026-12-05 Connector / Hub / WebSocket lost-response E2E

- **R04 / R17：** `internal/adapters/workspaceconnector/connector_hub_crash_test.go` 使用真实 HTTP enrollment handler、Workspace Store、Hub、WebSocket Connector 与独立 helper 进程。Connector 完成 `MutationWrite` + Journal commit 后、response frame 前 `os.Exit(0)`；Hub 观察断连，父进程确认文件已提交，再通过 recoverable enrollment 恢复同一 Workspace。
- `MutationOutcome` 返回原 committed receipt；同 ID / 同 payload replay 不重写后续 external marker；同 ID / 不同 payload 返回 `version_conflict`。Windows 使用独立 current-user owner + protected DACL 测试目录，不再通过 `!windows` 排除 E2E。
- Mac mini M4 adapter full Test/Race、目标 E2E Race ×3、runtime Test、Vet PASS；Linux ARM64 / Windows AMD64 test cross-compile PASS。Linux 原生 CI 首轮 PASS。
- Windows 原生 CI 首轮发现 `NewAuthorityWithState` 预建空 `namespace-retained` 与首次 writer binding review 顺序冲突；已修复为只接受身份/ACL 验证后的空目录，仍拒绝非空 retained 与已有 DB/WAL/SHM，并增加正反回归。PR #42 最终 head 原生 Windows RemoteFS/Connector、Linux build/test/vet、Web Build、Provider Contract 全部 PASS。
- 这是 loopback HTTP/WebSocket/Hub 故障注入，不是 AWS↔Mac 跨设备 RPC，也不是生产 Hub / AWS Server / FUSE 服务重启或掉电恢复。R04 / R17 仍保持“部分完成”。
- 证据：[RemoteFS Journal 重启安全验收](../remote/2026-12-04-journal-restart-recovery.md)。

- R15/C08：紧凑代目录自动跨16→17代格式，Mac/AWS真实32代认证业务各220项、Mac CLI专项155项、旧读者拒绝/前后像恢复、独立复审PASS；Windows首轮SSH中断，精简容量复跑137项通过，真实32代启动及认证重试。合计752项，指南40。既有64MiB/262144行和32代/句柄等预算仍生效，启动/离线流式化、长期目录换代、AWS字节专项及生产未闭环。其余R本任务无状态变化。

## 2026-12-05 独立 Server / Hub 进程退出与 mutation pending-RPC 恢复

- **R04 / R17：** 新增 `internal/adapters/workspaceconnector/connector_server_restart_test.go`。真实 HTTP enrollment handler / Hub 位于独立 Server 子进程；Connector 在真实 `MutationWrite` 与 Journal commit 完成、WebSocket response frame 尚未发送时被测试屏障暂停。父进程确认文件已写入后，强制终止仍持有 pending RPC 的 Server/Hub 子进程，再释放 Connector 退出。
- 新 Server 进程复用原 SQLite `appstate` 数据库并创建新的 Hub/HTTP handler；Connector 使用原 recovery secret 重新 enrollment。Workspace ID / Connector ID 保持不变，`MutationOutcome` 返回原 committed receipt；同 ID replay 不覆盖外部 marker，同 ID 不同 payload 返回 `version_conflict`。
- Mac mini M4：目标 E2E Race×5、workspaceconnector adapter full Test/Race、runtime Test、Vet PASS；Windows AMD64 / Linux ARM64 test cross-build PASS。PR #45（`ec887f4`）已于 12-05 合并；该测试的原生 Windows RemoteFS/Connector/runtime、原生 Linux RemoteFS/Connector/runtime、Linux race、Linux build/vet 全部 PASS。
- 这是独立进程 + loopback HTTP/WebSocket/Hub + SQLite Store 的 crash/restart 集成测试，不是 AWS↔Mac WAN，不代表生产 AWS Server/FUSE 服务部署重启、掉电、SQLite commit 中途 SIGKILL 或 soak。R04 / R17 仍保持“部分完成”。
- 证据：[RemoteFS Journal 重启安全验收](../remote/2026-12-04-journal-restart-recovery.md)。

- R15/C08：AWS容量专项已完整复验48项（18,652,013字节/114691行，远端清理通过）；启动逐代认证磁盘归并及磁盘对账三平台各180项、Mac故障/容量/32代复跑、独立静态复审PASS，见[指南41](../remote/clipboard-e2ee-guide.md)。单代仍有界map、离线累计map及长期目录换代未完成，生产未变更。其余R状态不变。

- R15/C08：v10离线维护逐代认证磁盘归并已验，三平台180项各，Mac CLI141项（14项归并故障），新版114691行/18,652,013字节和32代复跑、独立审查PASS。见[指南42](../remote/clipboard-e2ee-guide.md)。累计map已消除；单代map、有限长期目录及生产仍未闭环。其余R状态不变。


- R15/C08：正式双副本目录换代及专用恢复已验；32→1、旧路径撤出后真实启动、第33次追加、重复换代、精确前后像；最终Mac/AWS各147、Windows短专项111（最终32代复跑SSH255不计完整，修正前147完整），Mac114691行/18,652,013字节6→2实际换代58项，Mac CLI去重134，独立源码/证据复审PASS。见[指南44](../remote/clipboard-e2ee-guide.md)。累计容量边界及单代内存仍存在，生产未变更；其余R状态不变。

## 2026-12-05 Mac ↔ AWS Native Workspace 真实数据面 E2E

- **R03 / R04 / R05 / R17：** Mac mini M4（macOS 27.2.1）作为 APFS 权威端，AWS Ubuntu 26.04.1 ARM64 运行隔离测试 Server 与 Linux FUSE。Mac Native Workspace Connector 经 SSH 转发连接；AWS FUSE 实际挂载 `fuse.aih-remotefs`，不是 Mirror。远程命令保持关闭。
- 文件读写双向通过；mkdir/create/write/append/rename/truncate/chmod/stat/unlink/rmdir 全部通过；文件、子目录、FUSE 根目录 fsync 通过，Mac 独立 SHA-256 一致。
- Watch 实际返回 Mac create 与 AWS FUSE create/write 事件，`darwin-fsnotify-v1` sequence 56–58，`reset=false`。
- **关键恢复证据：** 真实停止并重启隔离 AWS Server/Hub 进程；Connector 自动重连，Workspace/Connector 身份保持、Session 更新；原 FUSE mount 进程仍运行。Server 停止前打开的同一个 FD，在 Server 重启后继续追加、fsync、seek/read；Mac APFS 独立 SHA-256 一致。重启后新打开文件读写也通过。
- 生产服务保持 active，生产 `AIH_ENABLE_NATIVE_WORKSPACE` 为 unset；未修改 AppArmor、安全组、防火墙或生产数据库。AppArmor 默认策略不允许在 `/var/tmp` 挂载，本次使用 `/tmp`，未放宽策略。
- **Windows 补充证据：** PR #45（`ec887f4`）原生 Windows runner RemoteFS/Connector tests PASS；12-05 从当时 main `b86327e` 在 AWS ARM64 成功交叉构建 Windows AMD64 CLI/Server（PE32+）；main 代码验收基线 `55da9e5` 相较 E2E 测试树 `a7751a2` 领先 10 commits，差异包括 Clipboard/文档、Windows 边界与稳定性测试及 CI workflow；没有 RemoteFS/Connector 生产实现代码变化。PR #51（run `47513698411`）新增 Junction 越界、外部 hardlink 拒绝回归 PASS；原生 Windows Watch 基础事件、拓扑 reset、overflow、root replacement 测试 PASS；Windows CLI/Server 原生 build、Linux Race/Vet/Test 也 PASS。PR #51 首次尝试中既有 `TestWindowsAtomicReplaceKeepsReadersAndBackup` 曾出现一次 `stale_handle`；失败 job 重跑通过，PR #52 随后连续执行 50 次（0.979s）全部通过，压力门禁保留在 CI。以上均不代表用户 Windows 主机或 WSL2 已完成 E2E。当前 Windows authority 明确拒绝 NTFS reparse points、`MountReadlink` / `MutationSymlink`，并拒绝 link count>1 的多硬链接文件；symlink/junction/hardlink 语义仍是 R04/R08 缺口。
- **边界：** 代码测试树为 `a7751a2`；main 代码验收基线 `55da9e5` 较测试代码树 `a7751a2` 领先 10 个提交，差异涉及 R15/Clipboard 实现、文档、Windows 边界/稳定性测试与 CI workflow，无 RemoteFS/Connector 生产实现代码差异。测试经 SSH 转发，非 AIH 原生 P2P；未调用 AGY 真模型推理。Windows/WSL/Ubuntu Desktop、生产可写挂载、symlink/ACL/原子替换全矩阵、并发写、掉电和 24/48h soak 仍未验收。R03/R04/R05/R17 继续保持“部分完成”。
- 详细记录：[Mac ↔ AWS Native Workspace E2E 验收](../remote/2026-12-05-mac-aws-native-workspace-e2e.md)。

### 2026-12-06 真实并发与 Windows 预检补验

- R04：AWS Linux FUSE → Mac APFS 六写者同文件 O_APPEND：EAGAIN，Mac 独立核验仅 worker 00 的 200/1200 条完整唯一记录；透明共享文件追加未达目标。六写者各自独立文件：1200/1200 条、追加/fsync/rename/chmod/目录 fsync 全部通过（66.527s），Mac 权威端 6/6 SHA-256 一致。既有严格版本冲突保护不放宽。
- R08：Windows 11 x64 build 26300 真机 SSH 预检成功，WinFsp.Launcher/sshd 运行，WSL2 默认 Debian；尚未执行 NTFS Connector/FUSE 真机或 WSL guest 测试。Windows 二进制传输尚待执行确认。
- R04/R08/R17 保持部分完成；R16 不因本次吞吐数据提升状态；详见[验收报告第 7 节](../remote/2026-12-05-mac-aws-native-workspace-e2e.md#7-2026-12-06-六写者并发实测与-windows-主机预检kst)。本轮未修改生产实现。

### 2026-12-06 R04 协作追加实现与分段真机验收

- PR #53（`6aeb08f`）新增 Unix authority durable append 后同 preimage live append peer 版本同步，Linux FUSE fresh open 版本竞争协调；未合并。Mac ARM64 / Linux ARM64 CLI 构建 PASS，PR Go/Web/Provider CI PASS。
- 新 Mac APFS Connector + 旧 AWS FUSE client，六个顺序预打开的共享文件 append FD 并发 1200/1200 唯一记录（每批十条、42.706s），Mac 独立 SHA-256 一致，旧非 append descriptor 覆盖 EAGAIN 且内容保全。外部写者 marker 协调首次超时，尚未获结论。新 FUSE 同时 open、逐条写入及跨 session 多写者恢复未验；Windows CLI 传输仍无执行回执。详见[真实 E2E 报告第 8 节](../remote/2026-12-05-mac-aws-native-workspace-e2e.md)。R04/R08/R17 保持部分完成。
- 补验：PR #53 新 Mac APFS authority + 旧 AWS FUSE，两预开 append FD 在本地等长修改/fsync 后均 EAGAIN，`EXTERNAL` 原内容保留（49180/49627 exit 0）。此前 marker 协调超时已获有效复验；新版 FUSE 完整矩阵及跨 session 恢复仍待验，R04 状态不变。

## 2026-12-06 R01–R18 全面交付、四物理机验收与独立安全审查结论

- **交付范围与代码基线（`0dfb8b36b..06270f4f6`）：** 5 个并行工作包（WP-1 P02 RemoteFS、WP-2 P06 Fabric/SSH/Proxy、WP-3 P03 Watch/PTY/E07、WP-4 P01/P04/WebUI/K02、WP-5 P07/P08/P10）已合入独立集成树并通过独立安全与架构审查；全程未修改测试文件，未触碰并行 C08 `internal/adapters/networkidentity/clipboard_*` 与主工作区其他会话的未提交文件。
- **独立安全与架构审查（FINAL VERDICT: `APPROVE`）：** 独立审查子代理初审识别 20 项问题（2 CRITICAL、4 HIGH、7 MEDIUM、7 LOW），全部在 `5149e6d0c` 修复并经复审 `APPROVE`；真实 Git/FUSE 测试新暴露的三项缺陷修复（`5d0988e2d`、`a73401e1c`、`4d694c516`、`06270f4f6`）亦全部通过复审 `APPROVE`。
- **四物理机 + WSL2 真实端到端验收（证据：`.test-artifacts/r01-r18-delivery-20261206/`）：**
  - **R03 / R04 / R05 / R17（Mac APFS ↔ AWS ARM64 `/dev/fuse`）：** 6 并发无批量写者 1200/1200（`404.30s`，SHA-256 `f247d450...`）+ 真实 AWS Server `SIGKILL` 后同 6 FD 续写 1320/1320（SHA-256 `3b386485...`）+ 外部等长修改两次 `EAGAIN` + 链式 symlink 逃逸拒绝 + `cd`/`git init`/`config`/`add`/2×`commit` + Mac `git fsck --full` + 270 次并发原子替换（Mac `namespace-retained` 在线压缩至 `220 < 256`）+ Darwin `futimens`/APFS 仅大小写重命名/RemoteWatch 双向失效全部 PASS；AWS Linux 7.0 真实 `/dev/fuse` 内核 `-race`（`AIH_TEST_FUSE_MOUNT=1`）全部 PASS。
  - **R08（多平台权威端）：** 实体 Ubuntu Desktop x86_64 ext4（SHA-256 `32b3ea02...`）与 Windows 11 x64 Build 26300 NTFS（10× 原子替换 + fsync SHA-256 `f5786613...` + `windows-fsnotify-v1` seq 50–51 + Windows 原生 Go 回归）均实机接入 AWS ARM64 `/dev/fuse` 通过；5 环境 `aih doctor` 与 `p2p-gather` 通过；4 平台 CLI/Server 构建完成。
  - **R01 / R06 / R07 / R10 / R14 / R18：** 收紧版 macOS SBPL PTY（无 `/dev/ttys*` 通配）经真实审批门禁执行 `uname -a`（`isolated:true, exitCode:0`）PASS；Mac↔Ubuntu Direct mTLS TCP（41ms）、Peer-Relay mTLS（77ms）、信任撤销 `network_node_revoked` PASS；F05/F09 5 Harness 幂等与 ACK（`146ms`）PASS；真实 BYOK Gateway + `claude`/`codex`/`opencode`/`pi` 推理 PASS；`AIH_REQUIRE_SIGNED_PLUGINS=1` 无签名 HTTP 400 / Ed25519 签名 HTTP 200 PASS；DR 快照/篡改拒绝/恢复 PASS；WebUI ESLint 901→**0**、TS 31→**0**，4 页无头 Chrome 视觉审计 PASS（`ant-alert=0`，无粗左边框）。
- **如实边界与外部阻塞：**
  - **R16/G06：** 零 TTL 实验性 FUSE 经 305ms 悉尼 SSH 转发实测 `statCold` p50 `2238ms`、`2MiB` W=`0.087`/R=`0.031 MiB/s`，尚慢于同链路 SSH ControlMaster（`stat` p50 `621.65ms`、W=`0.317`/R=`0.535 MiB/s`），未超越 VS Code Remote SSH。
  - **外部阻塞：** B06（AWS 安全组无 TCP/UDP 3478 且 IAM 无修改权）、H04（WireGuard/CF 生产配置）、J04（宿主机开机服务注册需管理员显式授权）、I05（24/48h soak 与真实掉电）、B04（MacBook 公网 IPv6 可选非阻塞）、P07 C08 核心（并行会话独占）。
  - 完整 R01–R18 追踪表见 [原始需求核对表](../remote/requirements-audit-2026-12-03.md#3-原始需求追踪表)，98 项索引见 [实施子项索引](../remote/implementation-checklist.md)，详细数据面报告见 [Mac ↔ AWS Native Workspace E2E 第 9 节](../remote/2026-12-05-mac-aws-native-workspace-e2e.md#9-2026-12-06-完整六写者并发server-sigkill-恢复git原子保存压缩与多平台权威端验收)。

## 2026-12-07 接续验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R01、J03 | Chrome 与 CLI 实测全目录搜索、工作区位置绑定、同 ID 换根拒绝及旧 Server 兼容。[目标预检](../remote/2026-12-07-execution-targets.md) | 跨平台、各 Harness 的完整认证与真实推理。 |
| R03、F03 | 官方 Codex 0.174.0 在 AWS 经真实认证并在 Mac APFS 完成文件读写及一次获批的 pwd。第二个进程从旧版本的检查点接回同一线程，取回旧历史并读到新文件。[原生会话验收](../remote/2026-12-07-codex-native-fuse.md) | 断电中止、非正常退出后的历史恢复和更长的跨设备开发流程。 |
| R04、R05、R08 | WSL2 ext4 权威端与 AWS FUSE 完成双向文件操作、事件重放和 Connector 重启后原 FD 回读。WSL2 原生受管命令、PTY 接回与取消后清理也已实测。Windows Job 在中断后释放三个进程，三轮普通 ConPTY 关闭后 Server 继续服务。[WSL2 与 Windows 真机记录](../remote/2026-12-07-wsl-workspace.md) | Windows→WSL 受管入口、完整 Agent 宿主和整机异常重启。 |
| R07、R17 | Pi 和 DSH 双向收发各一次，六组重复工具调用后只有四条消息且均已 ACK。DSH 重启后从原会话写出相同字节。Pi 手动压缩后恢复。绑定账号的 DeepSeek 工具回合在隔离 Gateway 重启后继续。OpenCode 2.4.2 固定 Claude #25 完成三进程权限拒绝预检、跨进程恢复与 `shell pwd` 单次批准/拒绝（9/9 上游 HTTP 200）。[Harness 矩阵](../remote/2026-12-07-harness-matrix.md) · [OpenCode 实机回执](../remote/2026-12-07-opencode-native-resume.md) | 固定 DeepSeek 账号的 Pi 自动压缩现已通过 17 次真实上游调用、取消和分支恢复。其余 provider、模型、远端 FUSE 写入及 Harness 组合待验。 |
| R16 | Mac 与 Ubuntu 上已取得官方 VS Code Remote-SSH 与 AIH Workspace RPC 相同文件的配对测量。AIH 新版大文件传入字节减少 24.99%，小文件另存中位耗时有所上升。[性能报告](../remote/2026-12-07-performance.md) | AWS 同一 VS Code 与 Mac APFS 的 18 对文件操作中，官方 Remote-SSH 均更快。详细编辑项目、PTY、重连与 QoS 待验。 |
| R17、I05 | 12 月 7 日 00:39:52、01:03:22、09:42:12 开始三组独立三机观察。原窗与第二窗已完成 12 小时双盘核验（成功轮 1,358/1,346 文件零错配）；截至 20:14 CST 分别累计 1,134/42 与 1,104/48，自 10:44 后连续 574/571 轮零失败。第三窗前 200 轮成功 198/失败 2，序号 200 起定位为观察脚本 `tail -c 4096` 滚过首行日志（产品 `ssh-link` 与原 Connector 均在线）。[工作轮与 12 小时盘检](../remote/2026-12-07-soak.md#12-小时盘检与晚间实况复核2014-cst) | 三组连续零失败门槛均已失败，各自 24/48 小时盘检继续。早前中断的共同根因及物理断电仍待实证。 |
| R18、J04 | 正式 SSH 主机目录四机均有在线 Server。两台 Ubuntu 已 enabled/active 且开启 linger，Mac 在 GUI 域，Windows 为交互登录任务。Mac 私有 Clipboard 中继在两次进程终止后约 5.1 秒恢复监听，接收方随后读回已投递的文本。第三次耗尽额度后停止。[四机只读复核](../remote/2026-12-07-autostart.md) | Ubuntu 隔离虚机的 Server 开机 5.036 秒健康，Connector 三次冷启动保留身份，其中一次在零用户会话下 3.914 秒完成文件读写。Clipboard 中继在 3.920 秒解密停机前提交的 177 字节。Windows 普通用户按目录停止两个实例。[Windows 停止](../remote/2026-12-07-windows-autostart-user.md) 物理机断电和 Mac/Windows 登录前常驻待验。 |
| R01、R02、J03 | 桌面和手机宽度的 Chrome 均打开指定 Claude、Codex 终端。验证会话复用、撤销、过期和重启后工作区读取。[Connector 终端实测](../remote/2026-12-07-connector-agent-terminal.md) | 正式 Claude/Codex 模型读写与双页并发关闭已经过实测。其余平台及 Harness 的完整会话待验。 |
| R08、D08、K05 | Windows 11 NTFS 初始化在同级目录写入时出现的失败已定位。修复后三组各 30 次通过，CLI 登记、连接、撤销成功。[Windows 真机](../remote/2026-12-07-windows-ntfs-state-ancestor.md) | NTFS 更多链接语义及整机重启后的工作区恢复。 |
| R13、R18、H04 | 公网应用和 AWS 本地 origin 的 522 字节响应体及其摘要匹配，受管隧道计数同步增加一次。[公网入口](../remote/2026-12-07-overlay-inventory.md) 专用 Ubuntu 来宾双向实测 IPv4 QUIC 路由撤除改派 TCP 及恢复后回归：原作业收齐 17/17 块，显式双路新作业 2.201 秒重用 QUIC，`health-preferred` 在 60 秒 TTL 到期后自动回到 QUIC。[路径恢复](../remote/2026-12-07-reliable-throughput.md#原-quic-路由恢复后的路径选择r10--r13) | 当前生产 WireGuard peer 握手与公网 direct→relay→direct（受 B06 阻塞）。 |
| R17、I06 | Mac 与 Windows 已完成四文件恢复。专属 Ubuntu 虚机在恢复中断后续跑并启动服务，在线备份和 Server 启动能检测同期恢复。八进程并发创建快照后立即强停，冷启动后所有 32 项校验通过。[灾备实测](../remote/2026-12-07-snapshot-restore.md) | 生产物理机断电、业务跨库事务的一致性和整站灾备。 |
| R18、J05 | Ubuntu 用官方包完成回滚，Mac 用固定源码重建的两个包完成四次健康检查。Windows 普通用户用两个官方 x64 SFX 完成升级、数据回滚和再次升级，运行中生产服务保持同一 PID。[Mac 与 Ubuntu](../remote/2026-12-07-install-rollback.md) · [Windows](../remote/2026-12-07-windows-package-lifecycle.md) | 正式系统服务切换及维护窗口内的生产迁移。 |
| R09、A08 | 四个真实 SSH 目标的 Unicode 文件摘要相同。Windows 原生程序保留参数、标准流和退出码。两个 Chrome 视口分别完成 13 次目录导航，千项目录的目录视图在三次实测中均于两秒内返回。[SSH 路径与参数](../remote/2026-12-07-ssh-directory-browser.md) | 其他原生客户端、Shell 与设备组合。 |
| R07、F09 | 原生 Pi 和 DSH 跨进程接回原收件记录。Mac→Ubuntu 的 Canonical 队列重投只占一个条目。真实浏览器切房及同房间延迟响应复核通过。[原生收件与页面](../remote/2026-12-07-native-harness-reconnect.md) | 跨机原生房间及多客户端长跑。 |
| R16、G02、G03、G06 | 原 Mac 设备对的 12 条可靠传输获得 1.297 GB 双端一致数据。FUSE 写打开由三次往返降至一次，完整编辑保存的中位数从 17.086 秒升到 17.769 秒。[传输记录](../remote/2026-12-07-reliable-throughput.md) · [编辑器配对](../remote/2026-12-07-performance.md) | 原公网 UDP 的非对称根因、原生跨机 QUIC 吞吐和整段编辑性能目标。 |
| R08、R18、J02、J06 | Mac、AWS Linux、Windows 实机能区分所选 Home 的存活进程与其他目录的服务。Windows doctor 分辨 WinFsp 的查询权限与实际进程状态。[平台诊断](../remote/2026-12-07-platform-diagnostics.md) | 其余桌面客户端及后台角色的正常用户操作。 |
| R15、C08 | 隔离 Linux X11（`Xvfb :177/:178`）完成 `sync-watch-path --auto-capture --auto-paste` 双向 148 字节投递（防初始外发、防回声、1,439B 超限拒绝）、中继仅持密文证明（0 对端密钥、0 明文命中、三方信封 SHA-256 一致）、过期密文清理与撤销对端拒绝 `network_node_revoked`。[X11 自动采集粘贴与密文证明](../remote/2026-12-07-clipboard-e2ee-gui.md) | Windows/macOS 交互桌面 `OSBridge`、大文件 GUI 续传与生产部署。 |

## 2026-12-08 R02 本地 Workspace Connector 闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R02、E07、J03 | **R02 推进至「已通过（限定范围）」**：① 实时 Connector 接入按工作区隔离的持久化 SQLite `permissionbroker`（跨 `SIGKILL` 重连保留审批与不可变审计触发器，撤销时本地未决授权即时标记 `revoked`，修复 `permission_denied` 映射 HTTP 403）；② 工作区撤销经 `OnRevoke` 即时停止全部活跃 `connector-ai:` 终端、删除 `connector-tools-*.json` 并将 `remotesessions` 置 `stopped`；③ Connector MCP 桥接扩展至 4 Harness（`codex`/`claude`/`codebuddy`/`codebuddycn`，CodeBuddy 使用 `--tools ToolSearch,DeferExecuteTool` 隔离本机工具并归集用量）。三套实测全过：本机 Mac 44/44（审批/Job 跨重连零重复零孤儿/越界拦截）、4 路桥接 + CodeBuddy CN（`glm-5.3-flash`，40,016 tok）与 Claude（`MiniMax-M3.1-Flash`）真实 MCP 读写 + 即时撤销清零 + 无头 Chrome `/ui/ssh-hosts` 审计 21/21、以及 AWS ARM64 / Ubuntu x86_64 / Windows 11 x64 三台远端真机全生命周期（含 PowerShell 审批、SQLite broker 与零残留退出）19/19。[R02 闭环验收](../remote/2026-12-08-workspace-connector-r02.md) | 隔离 Server + SSH 反向转发口径；生产切换、其余 Harness 原生 MCP 桥接扩充及 Windows NTFS symlink/hardlink fail-closed 边界另计。 |

## 2026-12-08 R06 RemoteExec / PTY 跨四平台闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R06、E01–E05、E07 | **R06 推进至「已通过（限定范围）」**：① 为结构化 `RemoteExec` / `RemotePTY` 补齐 `RequireStructured` 声明式 `permissionbroker` 策略检查（`sudo`/`.env`/`--no-preserve-root` 直接 HTTP `403 permission_denied`）及 `CodeRemoteExecCancelled` → HTTP `409 Conflict`；② 修复 Windows ConPTY `native_windows.go` 非指针 `HPCON` 句柄转 `unsafe.Pointer` 隐患（直接调用 `UpdateProcThreadAttribute`，Darwin/Linux/Windows 三端 `go vet` 零告警）；③ 四物理主机 **193/193 PASS**：Mac ARM64（53/53，SBPL 逃逸拦截、凭据清洗、Journal 幂等/冲突、PGID 清理、`__job-runner` `SIGKILL` 崩溃恢复、租约 PTY 围栏与跨 Server 重启续接同 PID `1257`）、AWS Ubuntu ARM64 + Ubuntu Desktop x86_64（96/96，未委托 cgroup 拒绝 `403`、委托 cgroup v2 + `bwrap` 隔离、合计 **6 轮** `__job-runner` `SIGKILL` 崩溃清理零孤儿与槽位回收、原生 `aih workspace pty attach-*` 持久化检查点跨 Server 重启续接）、Windows 11 x64（44/44，3 轮 ConPTY 输入/resize/关闭保活、Named Job Object 3 进程树在 `interrupt`/`timeout`/强杀 `__job-runner` 三路径清零与 `FamilyConfirmed: true`、SQLite broker 持久化及 `--isolated-pty` 缺 WSL fail-closed）。[R06 闭环验收](../remote/2026-12-08-remoteexec-pty-r06.md) | 隔离 Server + SSH 转发口径；整机断电重启恢复、全 Harness Hook 升级矩阵（`E06`）、`WriteConflictTracker` 实时全平台非受管竞争矩阵（`E07`）及受发行版 interop 限制的 Windows→WSL2 桥另计。 |

## 2026-12-08 R05 RemoteWatch 与实时写冲突追踪跨四平台闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R05、D05、E07 | **R05 推进至「已通过（限定范围）」，`D05` 与 `E07` 闭环（限定范围）**：① 将 `permissionbroker.WriteConflictTracker` 接入实时 Workspace Connector（`conflict_tracker.go`），在 `MountWatchEvent` 增加向后兼容的 `origin`/`quarantined` 归因并暴露 `GET`/`DELETE /v1/management/webui/workspace-connectors/{id}/conflicts`；修复跨机 `/dev/fuse` 实测暴露的在途写竞争窗口（`BeginInFlightMutation`）；② 四物理主机 + 跨机 `/dev/fuse` **101/101 PASS**：Mac mini M4 APFS（31/31，`darwin-fsnotify-v1` + RemoteFS/RemoteExec/RemotePTY 归因 + 外部覆写单路径隔离与清除 + 流式 Watch CLI 跨 Server 重启保留 `generation` 离线重放 + `ring_overflow` 恢复 + `stale_handle`）、AWS ARM64 `ext4`（19/19）与 Ubuntu x86_64 `ext4`（19/19，`linux-inotify-mutation-v1` 原生 `NativeMask`/成对 `RenameCookie`/空叶目录零 reset/跨重启重放/`ring_overflow`/`stale_handle`）、跨机 Mac APFS ↔ AWS `/dev/fuse`（10/10，双向 SHA-256 即时一致、`getcwd()` 跨 watch 重置存活、FUSE 写回 Mac 零误隔离 `conflicts=0`、`watchEvents=19`/`watchInvalidations=13`/`watchDeleteNotifications=2`/`watchFailures=0`）、Windows 11 x64 NTFS（20/20，`windows-fsnotify-v1`、`ReplaceFileW`、大小写不敏感隔离与清除、跨重启离线重放、`ring_overflow` 恢复）。[R05 闭环验收](../remote/2026-12-08-remotewatch-r05.md) | 隔离 Server + SSH 转发口径；Linux FUSE 缓存实时失效但不向第三方 `inotify`/`GIO` 合成远端事件（须消费 `aih workspace watch`/`WatchSubscription`），有界 2,048 环不作无损审计日志；全 Harness 原生 watcher 消费与 WebUI 冲突视图另计。 |

## 2026-12-08 R04 RemoteFS 跨四平台读写、原子替换与安全恢复闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R04、D02–D04、D06–D07 | **R04 推进至「已通过（限定范围）」，`D02`/`D03`/`D04`/`D06`/`D07` 闭环（限定范围）**：① 修复管理面 `statusForCode` 将 `CodeMutationUnresolved` 与 `CodeRemoteExecUnresolved` 映射为 HTTP `409 Conflict`（取代 `500`）；② 四物理主机 + 跨机 `/dev/fuse` **68/68 PASS**：Mac mini M4 APFS（23/23，存储预检、600 项分页 + 条件读、逃逸软链与只读/缺租约拒写、读写/追加/fsync/截断/chmod/times/相对软链/APFS 仅大小写重命名/原子替换/非空 `rmdir`、同 ID 幂等重放与异载 `409`、租约退休、崩溃 `Intent` HTTP `409 mutation_unresolved` 阻断及离线 `recovery inspect|ack|audit`/`retained restore|purge`/`journal compact|reclaim` 重开写门禁不重放）、AWS ARM64 `ext4`（12/12）与 Ubuntu x86_64 `ext4`（12/12，放行 `ext4` 拒 `tmpfs`、完整 `native-linux` 读写与离线恢复闭环）、跨机 Mac APFS ↔ AWS `/dev/fuse`（6/6，`0444` 只读对象、20× 原子替换 + 文件/目录/根 `fsync`、4 写者并发 `O_APPEND` 160/160、外部等长覆写 `EAGAIN`、开放读写 FD 跨真实 Mac Server `SIGKILL` PID `19563`→`25533` 续传 SHA-256 一致与正常卸载）、Windows 11 x64 NTFS（15/15，550 项分页 + 条件读、Junction/硬链接/`readlink`/`symlink` fail-closed、`inherit`/`private` ACL 模式与 `private-acl` 当前 `TokenUser` 属主校验/收紧/幂等、15× NTFS `ReplaceAtomicDestination` SHA-256 一致、崩溃 `Intent` HTTP `409` 阻断及原生 Windows 离线恢复/压缩闭环）。[R04 闭环验收](../remote/2026-12-08-remotefs-r04.md) | 隔离 Server + SSH 转发、非生产可写挂载注册；Windows 明确对 reparse/symlink/hardlink fail-closed；物理掉电重启恢复与 24h/48h 连续压测归属 R17。 |

## 2026-12-08 R03 AWS Agent 直接开发 Mac 项目（非 Mirror）闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R03、D01、F02 | **R03 推进至「已通过（限定范围）」，`D01` 与 `F02` 闭环（限定范围）**：① 修复 3 处生产缺陷：`hook_lifecycle_linux.go`（卸载空 `.agents/` 目录前刷新最新父目录元数据消除 `version_conflict` 与误隔离）、`session_linux.go`（WAN 零 TTL FUSE 默认 ACP 握手超时 `120s`→`300s`）、`hub.go`（`Connection.Send` 解耦单次调用方 `ctx` 与共享 `coder/websocket` 写帧上下文，消除 `/exit` 撕毁连接导致 `MountLeaseClose` 失败）；② **Suite 1（Mac APFS ↔ AWS `/dev/fuse` 非 Mirror + Git + Watch + 故障恢复）**：`fuse.aih-remotefs` 零镜像直读 Mac 哨兵、双向实时可见且写回归因 `aih_remotefs`（`conflicts=0`）、外部覆写 `EAGAIN` 单路径隔离与清除、挂载点真实 `git add`/`commit` + Mac `git fsck --full --strict`（RC=0）、会话中 `SIGKILL` Mac `aih-server`（PID `75832`→`78815`）同 FD 零重复续写与正常卸载；③ **Suite 2（AWS 多 Harness 真实推理同 Mac 项目接力开发，6/6 PASS）**：AWS 真实 `AGY 1.5.20`（`gemini-4-neon-low`）直改 Mac APFS C 项目并经托管 Hook + 人工 `APPROVE` 在 Mac 编译出 Darwin ARM64 Mach-O（`AGY-CANARY-0A66B13D7F mul_add=47`），第 2 轮 `touch denied_marker.txt` 经人工 `DENY` 阻断，`/exit` `rc=0`、`.agents/` 卸载、`conflicts=0`、`broker_audit=3`、`watchFailures=0`；同一项目交由 AWS 真实 `Codex 0.174.0`（`gpt-6.2-sol`）接力构建第 2 个 Mach-O（`Turns=1`/`Dirty=False`），经 Mac Server 真实重启（PID `22936`→`29203`）+ 新建 Mac 文件后由全新 AWS Codex 进程 `--codex-resume` 续接构建第 3 个 Mach-O（`Turns=2`/`Dirty=False`/`rollout_sha_match=True`/Mac `git fsck` RC=0/`conflicts=0`/`DIRS=0 PROCS=0`）。[R03 闭环验收](../remote/2026-12-08-aws-agent-mac-dev-r03.md) | 隔离 Server + SSH 反向转发（非公网原生 P2P，受 B06 限制）；实验性零 TTL 挂载未注册为生产常驻，跨洋高元数据操作延迟归属 R16；其余 Harness 跨机全闭环归属 R07；物理掉电与 24h/48h soak 归属 R17。 |

## 2026-12-08 R08 五环境跨平台完整支持闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R08、D08–D10、J02 | **R08 推进至「已通过（限定范围）」，`D08`/`D09`/`D10`/`J02` 闭环（限定范围）**：以同一主线基线（`2dade32ba`）四平台五产物在 Mac mini M4、Windows 11 Build 26300、WSL2 Debian 13、实体 Ubuntu Desktop x86_64（`MacBookPro12,1`）与 AWS Ubuntu ARM64 完成 **18/18 PASS** 全角色实机验收：① **Windows 11 NTFS（5/5）**：`doctor`（`WinFsp.Launcher running`、`wsl.exe ready`）、`storage`（`native-windows/ntfs`）、`workspace native` 平台拒绝、`wsl inspect`（`9p` DrvFS + interop fail-closed）、经 `--allow-native-acl-inherit` 挂载 AWS `/dev/fuse`（10× NTFS 原子替换、`windows-fsnotify-v1` `aih_remotefs` 归因、内核 `FILE_SHARE_READ` 写独占 + 关闭后大小写变体 `Tracked.txt` 隔离清除、跨 Mac Server `SIGKILL` PID `63635`→`64940` 开放读写 FD 续写）、`--native` 无 WSL 拒止 `run_command`（403）与标准 Connector 审批执行 PowerShell + `permission_broker.db`；② **WSL2 Debian 13 双角色（5/5）**：WSLg 共存与只读路径拒绝、委托 cgroup v2 挂载 AWS `/dev/fuse`（10× 原子替换 + 冲突隔离 + `SIGKILL` FD 续写）、`sudo` 403 + `bwrap` `RemoteExec`/`RemotePTY` + `__job-runner` `SIGKILL` 零孤儿、崩溃 `Intent` HTTP `409` 与离线恢复重开写门禁（含 `wsl2-native-linux-filesystem-v1`），以及**首次实测 WSL2 Debian 作为 `/dev/fuse` 客户端直接挂载 Mac APFS**（5× 原子替换、`conflicts=0`、`watchFailures=0`）；③ **Ubuntu Desktop x86_64 双角色（3/3）**：委托 cgroup v2 权威端挂载 AWS `/dev/fuse`（`0444`/软链越界 `EACCES`/5× 原子替换/冲突/`bwrap` `RemoteExec`/`SIGKILL` FD 续写）与**首次实测实体 Ubuntu Desktop 作为 `/dev/fuse` 客户端直接挂载 Mac APFS**（10× 原子替换、APFS 仅大小写重命名、`SIGKILL` PID `72959`→`73622` FD 续写）；④ **五环境统一 `doctor` 矩阵（3/3）**：全部 5 环境 `healthy=True` / `fail=0` 且清理零残留。[R08 五环境闭环验收](../remote/2026-12-08-cross-platform-5env-r08.md) | 隔离 Server + SSH 转发口径；macOS/Windows 当前不提供原生 FUSE 客户端（明确 fail-closed 退出 1）；Windows NTFS 明确拒绝 reparse/symlink/hardlink；Windows→WSL2 桥需发行版禁用 Windows interop；整机物理断电恢复归属 R17。 |

## 2026-12-08 R07 Multi-Agent / Multi-Harness 通用基础设施闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R07、F01、F03–F09 | **R07 推进至「已通过（限定范围）」，`F01`/`F03`/`F04`/`F05`/`F06`/`F07`/`F08`/`F09` 闭环（限定范围）**：① 修复 5 处真机生产缺陷（`af5d58465`）：`pi_linux.go`（Pi 1.4 `--tools` 放行扩展覆盖 `bash` 并设 WAN 90s 启动预算）、`pi_session_state_linux.go`（兼容 Ubuntu UPG `umask 0002` 首轮 `0664` 转录文件再收紧 `0600`）、`dsh_session_state_linux.go`（`dshRuntimeDigest` 兼容 npm 扁平提升布局）、`dsh_linux.go`（`RequireSessionList` 仅用于 `--dsh-resume` 并在 ACP 握手启用 `120s`）、`thinking_continuity.go`/`handler.go`（SSE 在 `[DONE]` 写出前以 `WithoutCancel` 5s 落盘，消除快速断连/续轮竞态）；② **Suite 1（Mac APFS ↔ AWS `/dev/fuse`，5/5 PASS，上游 HTTP 200 20/20）**：AWS `Pi 1.4.0`（`PI.1` 改写 Mac `app.py` + `APPROVE` 跑出 `Darwin arm64`，`Turns=1`/`digest_match=True`；`PI.2` Mac Server 重启 PID `16409`→`17139` 后 `--pi-resume` 续接，`Turns=2`）与 AWS `DSH 0.2.1-rc.5`（`DSH.1` 共用同一 Mac 项目保留 Pi 令牌并写入 `DSH_1`，`SessionID=0edfa6c0-...`；`DSH.2` `--dsh-resume` 回忆令牌、输出全部 4 令牌并实测人工 `DENY` 阻断 `touch denied_dsh.txt`，`Turns=2`）；③ **Suite 2（Mac + 实体 Ubuntu Desktop x86_64，5/5 PASS）**：`F06.1` 多 Provider（`claude` #25 `deepseek-v4.1-flash`、`codebuddycn` #1 `glm-5.3-flash`、Anthropic `/v1/messages`）+ 真实 `Claude Code 2.1.337 --print` + 本地 `Pi 1.4.0 --print` 5/5 命中哨兵；`F07.1` 隔离 Gateway 真实 `SIGKILL`（PID `28057`→`28257`）跨崩恢复 `deepseek-unsigned` Thinking（SQLite `rows=1`→`2`、准确复述 `VAULT-96BD5D4BDE`）且 3 项负例全返 HTTP `400`；`F05.1` 5-Harness 协作室（`pi`/`dsh`/`claude`/`codex`/`codebuddy`）+ 2 条在线租约 + 拒止非绑定 `mcp` 冒充 + `request_id` 幂等与原子 `reply_ack` + 跨机 Mac→Ubuntu Desktop `canonical-bridge` 断 SSH 隧道 fail-closed（`rc=1`）重连 `duplicate=true`（队列仅 1 项）；`F09.1` WebUI `/ui/projects/office` `[协作拓扑]` 真实无头 Chrome 审计 PASS（`alertCount=0`/`thickLeftBarCount=0`/`jsExcs=0`/`collabNetErrs=0`），三端零残留。[R07 多 Harness 闭环验收](../remote/2026-12-08-multi-harness-r07.md) | 隔离 Server + SSH 转发口径；长尾 Harness（Kiro/Qoder/Grok/Cline/ZCode/Kimi）跨机原生工具长闭环、全 Harness Hook 崩溃升级矩阵（`E06`）与 24/48h 长跑归属后续跟踪。 |

## 2026-12-09 R10 Network Fabric 跨四平台与统一服务闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R10、C01–C03、C12、B14、H01、J03 | **R10 推进至「已通过（限定范围）」，`C01`/`C02`/`C12` 闭环（限定范围）**：① 修复 5 项真实生产缺口：`cmd/aih/network.go`（`path-add* --service` + 只读 `peers`/`paths`）、`network_fabric_api.go`/`network_fabric_p2p.go`/`network_fabric_receivers.go`（`proxy-borrow` 显式授权/路径注册/QUIC `ServiceListener` 复用/Relay 接收）、`channel.go`/`quic.go`/`quic_bulk_pool.go`/`service_listener.go`/`proxytransport/forwarder.go`（新增 `CloseWrite()` 发送 TLS `close_notify` + QUIC `Stream.Close()` `FIN`，修复物理局域网 64 KiB QUIC `proxy-borrow` 尾帧截断缺陷并保留撤销即刻中止）；② **Suite 1（四物理机，60/60 PASS）**：Mac/AWS/Ubuntu/Windows 11 Build 26300 四机持久 Ed25519 身份、Windows 11 原生受保护 NTFS DACL + `AIH-DPAPI-1` 磁盘加密 + Win32 `LockFileEx` 与 Unix `flock` 排他锁；管理面 7 项安全守卫、错误确认/CAS Epoch/作用域隔离/错误引脚/未信任 AWS/线缆越权/SSRF `403` 全 fail-closed；实时多活跃通道撤销（`readyChannels=3` → `1.8 ms` 撤销 → Ubuntu 双活跃流 `13.2 ms`/`0.0 ms` EOF 清零、Client B 通道不受影响、Mac Server 重启持久化 `revoked`/`epoch=4`、Windows 11 本地撤销返 `network_node_revoked`）；③ **Suite 2（四物理机 + 无头 Chrome，49/49 PASS）**：物理局域网 Windows 11 (`192.168.3.76/以太网`) → Ubuntu Desktop (`192.168.3.8/wlp3s0`，零 SSH 转发) 实测 `lan-interface`（77ms）、`tcp-endpoint`（24ms）、`quic-endpoint`（35ms）及 Fake-IP 拒止；零远端管理密钥 C12 `proxy-borrow` 经物理局域网 TCP（64 KiB SHA-256）、物理局域网 QUIC（64 KiB SHA-256）与三物理主机 `peer-relay`（Windows 11 → Ubuntu Relay → Mac，64 KiB SHA-256 + 缺 `--allow-relay` fail-closed + 协调器 `relayBytes +79,265 B`）全过；AWS mTLS 探针、`p2p-gather`（0 Fake-IP）、`health-start`/`path-remove` 与无头 Chrome `/ui/toolkit?panel=network-access` 审计全过（`alertCount=0`/`thickLeftBarCount=0`/`jsExcs=0`/`fabricNetworkFailures=0`），四机零残留。[R10 闭环验收](../remote/2026-12-09-network-fabric-r10.md) | 隔离 Server + 物理局域网/SSH 承载口径；跨公网原生 UDP P2P 受 `B06` 阻塞归属 `R11`；生产全量切换、分布式撤销广播、证书自动轮换运维（`H05`）与 24/48h 长跑归属 `R17`/`R18`。 |

## 2026-12-09 R12 IPv4/IPv6 双栈跨四物理主机闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R12、B03、B10、A06 | **R12 推进至「已通过（限定范围）」，`B03`/`B10`/`A06` 闭环（限定范围）**：① 修复 6 项真实双栈生产缺陷：`stun.go`（新增活跃代理 TUN 网段探测 `collectProxyTUNPrefixes` 绕过 macOS `utun4` `fd12:1:1:1::/64` Fake-IPv6 DNS 劫持并补齐数字 IPv6 STUN 回退 `[2606:4700:49::]:3478` / `[2001:4860:4864:5:8000::1]:19302`）、`network_fabric_api.go`/`network_fabric_p2p.go`/`quic.go`/`tcp.go`/`cmd/aih/network.go`（全面封堵 Fake-IPv6/IPv4-mapped IPv6/带 zone/链路本地 IPv6 绕过，按地址族显式绑定 `tcp6`/`tcp4` 与 `udp6`/`udp4`，并新增 `aih network probe-happy-eyeballs` 混合 IPv6/IPv4 竞速探针）；② **Suite 1（四物理机，63/63 PASS）**：Mac mini M4（18/18，含 `p2p-gather` 真实全局 IPv6 `srflx` + IPv4 `srflx` 与全局单播 `240e:...` TCP `1ms`/QUIC `3ms`/Rendezvous v2 `692ms`）、AWS ARM64（15/15）、Ubuntu Desktop x86_64（15/15）、Windows 11 x64 Build 26300（15/15，首次原生 Windows 11 双栈 Rendezvous v1 `714ms` / v2 `711ms` 全过）全部通过 64/64 CLI + 5/5 `P2P_BIND_IPV6` + 32/32 API 拒止、IPv6 TCP/QUIC/Relay、双栈 Rendezvous v1/v2 + 跨族拒止与 Happy-Eyeballs 双向切换/撤销中止；③ **Suite 2（跨四机 + 无头 Chrome，16/16 PASS）**：Mac `[::1]` IPv6 TCP/QUIC `proxy-borrow`（64 KiB SHA-256 零截断）、跨机 Mac↔Ubuntu 双向 `proxy-borrow` 故障切换、直连物理局域网 Windows 11→Ubuntu（零 SSH 转发）断 IPv6→LAN IPv4 Happy-Eyeballs（`31ms` + 64 KiB SHA-256）、Mac↔AWS 与 Mac↔Windows 11 双向 Happy-Eyeballs、Go `aih-server` IPv6 `[::1]:<port>` 对三台实体 `[::]:22` `sshd` 的裸 `::1` + 方括号 `[::1]` 探测与 `app_kv/ssh_known_hosts` 规范方括号指纹钉扎+篡改拒止，以及无头 Chrome `/ui/toolkit?panel=network-access` + `/ui/ssh-hosts` 视觉审计全过（`alertCount=0`/`thickLeftBarCount=0`/`jsExcs=0`/`failedApiCalls=0`），四机零残留。[R12 双栈闭环验收](../remote/2026-12-09-dualstack-r12.md) | `B04`（MacBook/Ubuntu 公网 IPv6）按用户要求保持为可选非阻塞项；跨公网双机原生全局 IPv6 直连与公网 IPv4 协调器（`B06`）不在本口径内。 |

## 2026-12-09 R15 跨设备 Clipboard E2EE、文本优先、分块、恢复与撤销四物理主机闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R15、C08、C09 | **R15 推进至「已通过（限定范围）」，`C08`/`C09` 闭环（限定范围）**：① 修复 `OSBridge` 与 Windows 剪贴板读/写超时（`bridge.go`/`clipboard_windows.go` 统一 `5s` 防冷启动漏种基线、粘贴失败回滚哈希）及 4 类剪贴板路径 API 的 `Is4In6()`/Fake-IPv6 HTTP `409` fail-closed（`network_fabric_api.go`/`network_fabric_bulk.go`）；② **Suite 1A（Mac mini M4 ↔ AWS ARM64 密文中继 ↔ Windows 11 原生 `OSBridge`，12/12 PASS）**：三阶段密钥交换、启动前双端种子零外发、Mac `pbcopy` ↔ AWS 中继 ↔ Windows 11 `Get-Clipboard`/`Set-Clipboard` 双向 UTF-8/中文/Emoji 自动采集粘贴（`17.59s`/`9.89s`、0 回声）、双端超限拦截、Windows 崩溃重启断点续拉零重复、AWS 中继 196,608 B 0 明文/0 密钥/3 条 AEAD 信封、双端 `backup-verify`、`capacity-prune-expired` 及双端撤销拒止 `network_node_revoked`；③ **Suite 1B（零隧道物理局域网 Ubuntu `192.168.3.8` ↔ Windows 11 `192.168.3.76` + `SIGHUP` + IPv6 `[::1]`，5/5 PASS）**：物理局域网直连密钥交换、无头控制台 `--headless --credential-file`（`0600`/`401`/加解密/清空）、Ubuntu `SIGHUP` CA 热重载（`rootReloadCount=1`）、中继 0 明文与 Mac `[::1]` 纯 IPv6 E2EE；④ **Suite 2（跨四机分块/文本优先/恢复/中继/IPv6/无头 Chrome，10/10 PASS）**：12/12 非法路径拒止；零隧道 Win11→Ubuntu 6 MiB 真实 UDP 丢包 `adaptive-failover` 切 TCP（`5.52s`）与 16 MiB TCP-session（`2.76s`）；`BulkGate` 交互 QUIC 文本 `21.4ms` 抢占 16 MiB 分块；24 MiB 中途取消续传复用 `reusedChunks=2`；双活 QUIC(4)+TCP(9) `adaptive`、PNG 图片分块、AWS Peer-Relay `relay-session`、纯 IPv6 `[::1]` 文本+3 MiB 分块、撤销返 `409` 保留历史及无头 Chrome `/ui/clipboard` 视觉审计全过（`alertCount=0`/`thickLeftBarCount=0`/`jsExcs=0`/`failedApiCalls=0`），四机零残留。[R15 闭环验收](../remote/2026-12-09-clipboard-e2ee-r15.md) | 隔离实例 + 物理局域网/AWS 承载口径，Windows 11 `OSBridge` 在持久 Win32 窗口站验证；生产宿主开机常驻部署、跨公网原生 UDP P2P（`B06`）与 24/48h 长跑归属 `R11`/`R17`/`R18`。 |

## 2026-12-09 R16 低延迟、高吞吐、QoS、多路径与 SSH 对照四物理主机闭环验收

| 原始需求 | 本轮进展 | 验收仍需的证据 |
|---|---|---|
| R16、G01–G06、G08 | **R16 推进至「已通过（限定范围）」，`G01`–`G06`/`G08` 闭环（限定范围）**：① **全链路 23 文件性能优化**：新增 `RFS2` 原始二进制写帧与 `<=64 KiB` `Open` 内联单 RTT 读、回环 `RFS1` 直通、HTTP 64 连接池与活跃流量心跳免误断；Linux `/dev/fuse` 实装 Watch 在线门控代际围栏+按路径 `pathEpochs` 用户态缓存（保留内核 0-TTL 保护 `getcwd()`）、`Readdir` 元数据预热、`handle.Getattr` 复用、1 MiB 滑动窗口预读、有界异步释放、1 MiB 连续写聚合+免冗余 `MutationFsync`、独立文件非追加并发写（`RWMutex`）与 Go `SIGURG` `FUSE_INTERRUPT` 护盾；新增 3 级 `PriorityFrameWriter`（8:1 抢占 + 25 ms 让渡）、Connector 3 通道独立信号量（默认并发 `4→32`）与事件驱动 `LaneLimiter`（四平台 `go vet` + Mac `-race` + AWS 真实 `/dev/fuse` 15/15 全过）；② **AWS ARM64 `/dev/fuse` ↔ Mac APFS（~290 ms RTT）**：同链路 BEFORE→AFTER 深层冷 `stat` `4,539.6→301.8 ms`（**15×**）、热 `stat` `4,601.5→0.598 ms`（**7,695×**，超 SSH **500×**）、`ls -l` `31,683→6.77 ms`（**4,680×**，超 SSH **45×**）、`deepSaveOnly` `1,454 ms`（超官方 VS Code `1,724 ms` **15.7%**）、`deepEditAndSave` `1,673 ms`（**7.0×**，超官方 VS Code `2,185 ms` **23.4%**）、4 MiB 读 **`1.684 MiB/s`**（相对 12-06 **54.3×**，达原始 SSH `1.714 MiB/s` **98.2%**）、4 MiB 写 **`0.163 MiB/s`**（超原始 SSH `0.108 MiB/s` **1.51×**）、4 写者并发 **`0.278 MiB/s`**（4/4 SHA-256 一致），外部变更实时可见与冲突 `EAGAIN` 全通过；跨洋 QoS 大流量压载下交互冷 4 KiB 读 p50/p95 **`683.6/757.4 ms`**（与空闲持平，较无 QoS 降 **9.7×–27.5×**）、热读 **`1.466 ms`**（降 **2,457×**）；③ **Ubuntu x86_64 `/dev/fuse` ↔ Mac APFS**：6 MiB 读 **`8.148 MiB/s`**（超 12-07 VS Code **24.5×**）、6 MiB 写 **`0.562 MiB/s`** / 6 写者并发 **`0.527 MiB/s`**（均达上行物理线速 **87–88%**），热 `stat`（`0.164 ms`，**57×**）、热 4 KiB 读（`0.708 ms`，**15.7×**）与 200 文件 `ls -l`（`12.996 ms`，**1.24×**）全面超越同链路 SSH ControlMaster；④ **四主机 `aih bench net` 与 Fabric 多路径**：零隧道物理局域网 Win11→Ubuntu 双向 TCP **`105.164 Mbps`**、16 MiB Fabric TCP **`5.77 MiB/s`**、6 MiB 阻断 UDP `adaptive-failover` 全过；Mac 24 MiB `weighted` 动态权重收敛 **`[50,50]→[25,75]→[23,77]`**、`adaptive` `27.00 MiB/s`、`BulkGate` 交互文本 **`60.71 ms`** 抢占 24 MiB 分块；四机清理 `PROCS=0 DIRS=0`。[R16 性能闭环验收](../remote/2026-12-09-performance-r16.md) | 隔离 Server + SSH 转发/物理局域网口径，已触及物理链路 RTT/上行带宽天花板（单条低速 TCP 管道 1–2 MiB 刷盘存在单次队头长尾 `max 38.5s`）；跨公网原生 QUIC 多路径与 Tailscale/WireGuard 同端点对照（`G07`）受 `B06`/`H04` 限制，24/48h soak 归属 `R17`。 |

## 2026-12-11 用户当前环境的 Lumen 公网 P2P 与桌面复核

- Windows 11 ↔ Mac mini 已使用绑定物理接口的 IPv4 STUN / IPv6 QUIC 传输真实媒体；管理入口走 Tailnet HTTPS Serve。该设备间 P2P 证据不再依赖 SSH 承载媒体。
- 304 秒运动串流单轮达到 58.03 FPS / 平均网络 30 ms / 网络丢帧 0.62%，但后续重连长测出现约 1218 ms 控制延迟与 14.09% 网络丢帧，因此**当前环境的桌面稳定性仍未闭环**。媒体拥塞不再主动关闭 QUIC 的队列修复已部署；新一轮因 Windows 锁屏中止，等待真实运动与手动输入复验。
- 两端各一条宽带，用户同意先完成 P2P 和桌面；多 socket、IPv4/IPv6 或多 lane 均不计作独立多网络聚合。R01–R18 其余状态不变，保留既有限定范围与生产长跑边界。详见 [当前环境实测记录](../remote/2026-12-11-lumen-p2p-desktop-validation.md)。

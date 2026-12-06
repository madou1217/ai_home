# 实施子项索引（98 项，不替代原始需求）

R01–R18 是唯一需求主线；本表保留 V1 中所有实施编号，用于防止遗漏。未在本轮复验的状态沿用 2026-12-03 V1 历史证据，不代表最新全量回归。
状态：闭环=限定范围已合并并验收；局部=部分证据；待验=仍需验收；待开发=功能缺失；阻塞=外部条件；复核=证据不足。每轮更新变更项，其他项保留。

来源： [V1 原始记录（固定提交）](https://github.com/madou1217/ai_home/blob/48430d56c657b7a25a43a5b6fb2926e41c3c69b9/docs/architecture/remote-network-master-closure-ledger.md) · [原始需求 R01–R18](requirements-audit-2026-12-03.md) · [12-04 Tailscale Overlay AIH Fabric 双栈验收](./2026-12-04-tailscale-overlay-aihfabric-validation.md)。

## A — SSH

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| A01 | R09 | Mac mini→Windows SSH | 闭环 | 实际认证、执行、浏览、文件操作；PR12 |
| A02 | R09 | Mac mini→物理 MacBook Ubuntu | 闭环 | Apple MacBookPro12,1、x86_64，真实文件操作及二次连接 |
| A03 | R09 | Mac mini→AWS Linux | 局部 | 已有真实 SSH/RemoteFS；统一矩阵复验 |
| A04 | R09 | macOS SSH 本机、MacBook→Mac mini | 闭环 | Darwin ARM64 本机；跨网段经 AIH native reverse 实际双向文件操作 |
| A05 | R09 | Windows→WSL2 动态跳板 | 闭环 | Debian wsl://、动态 NAT 地址、SSH 读写；不等于 WSL FUSE 权威端 |
| A06 | R09 | IPv4/IPv6 SSH、跳板与代理路由 | 局部 | Windows/Linux 既有 IPv6 SSH 成功含 overlay；原生公网 IPv6 全方向另验 |
| A07 | R09 | 主机密钥、密码/文件密钥/Agent | 局部 | 严格校验、稳定逻辑身份已验；所有认证组合及 launchd SSH_AUTH_SOCK 兼容未全面验收 |
| A08 | R09 | Windows PowerShell/cmd 与 POSIX argv | 局部 | 真实 cmdlet/文件操作通过；复杂 quoting/Unicode/路径及非默认 shell 矩阵 |
| A09 | R09 | SSH 断线重连、PTY 正常退出 | 闭环 | TCP 故障注入重连、Windows 正常退出不重连；非命令续跑 |
| A10 | R09 | 原生反向隧道生命周期 | 闭环 | 动态端口、手动重连、关闭底层后恢复、释放监听；非生产常驻 |
| A11 | R09 | 固定端口/所有方向/长期 SSH | 局部 | Windows 固定反向端口 fail-closed；Windows/AWS→其他节点全矩阵、休眠/24h 未验 |
| A12 | R09 | 完整 SSH WebUI 配置及生产常驻 | 待验 | PR12 UI 构建、局部 lint；完整浏览器操作和生产重启恢复未验 |

## B — P2P/NAT

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| B01 | R11 | Mini↔Book 公网 IPv4 UDP 打洞 | 局部 | 独立 STUN 探针，同 socket，双端各241认证包；不是 AIH native |
| B02 | R11 | AIH native rendezvous + QUIC | 局部 | 同机三进程认证/候选/QUIC 与服务器 opt-in 已有；完整 Rendezvous→UDP punch→QUIC TLS identity→Fabric channel→challenge echo 的 IPv4/IPv6 loopback 集成测试在 Mac mini、实体 Ubuntu x86_64、AWS ARM64 各 3 轮通过；这不是跨设备公网验收。AIH 原生公网双机握手/业务数据仍未验 |
| B03 | R12 | IPv6 native Rendezvous | 局部 | 双栈 TCP/UDP、IPv6 v2 地址帧、同族配对及 Host 配置在 Mac mini M4 通过测试；networkfabric 最新测试在实体 Ubuntu x86_64 与 AWS ARM64 通过；公网 IPv6 双机测试可选，不阻塞闭环 |
| B04 | R12 | Book 公网 IPv6 | 可选（非阻塞） | 只有 link-local、无默认路由；公网 IPv6 双机直连不作为验收门禁，不修改用户网络 |
| B05 | R11 | Fake-IP/DNS 与物理出站 | 局部 | `198.18.0.0/15` Fake-IP 在 rendezvous bind、候选登记和拨号前 fail-closed；Mini 通配 UDP socket 的 STUN 超时，绑定真实物理接口后成功，部署必须配置真实 P2PBindIP；可信 DNS、IPv6 Fake-IP 识别和自动物理出口选择仍待开发 |
| B06 | R11 | 公网协调器 | 阻塞 | AWS 现有 aih-server 为旧制品 `1.0.17-rc.1`、仅 loopback 监听且未启用 Fabric/P2P；只读检查确认入站仅 TCP 22、无 Rendezvous TCP/UDP 3478。实例角色 `AuthorizeSecurityGroupIngress(DryRun=True)` 返回 `UnauthorizedOperation`；未改安全组/防火墙。需管理员提供受限于两端公网 IPv4 /32 的临时协调器端口或已有合法协调端；SSH 22 来源过宽另列加固项 |
| B07 | R11 | STUN/ICE 多候选 | 待开发 | host/srflx/relay、双栈、同 socket、候选时效、优先级、受信任信令；当前自研观测不是 RFC STUN |
| B08 | R11 | NAT 兼容矩阵 | 待验 | 两个 STUN 映射相同不能判定完整 NAT 类型；CGNAT/对称NAT/双重NAT/IPv6防火墙待验 |
| B09 | R11/R17 | 打洞重试、保活及地址变化 | 待开发 | bounded retry、rebinding、路由切换，严格身份和端点证据 |
| B10 | R12/R13 | IPv4/IPv6 自动择优及重新探测 | 待开发 | IPv6 优先不硬编码，按 RTT/损失/成功率择优，失败降级 |
| B11 | R13/R17 | Relay fallback/恢复 direct | 局部 | 既有真实 UDP blackhole fallback/安全拒绝，公网完整 direct→relay→direct 未验 |
| B12 | R11 | TCP 打洞 | 待验 | 尚未实测；UDP/QUIC 首选，TCP 可行性与需求评估后开发 |
| B13 | R13 | Tailscale native direct 对照 | 局部 | 12-04 Mac mini M4↔AWS Ubuntu ARM64：AIH Fabric Tailscale adapter 经 tailnet-only Serve 的 IPv4/IPv6 endpoint probe 均 PASS；独立 ping 观察到 IPv4 direct，但未证明每条 AIH stream 的底层路由；未覆盖 MacBook，不计为 AIH 原生 UDP P2P |
| B14 | R10/R11 | P2P 可观测路径 | 局部 | 既有 mode/confidence/evidence；双端数据证据、路径变更、实际 relay 字节统计尚需统一 |

## C — Network Fabric

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| C01 | R10 | 统一 transport/service/path/policy | 局部 | NodeID+ServiceID、path registry 与版本、策略准入；业务全量迁移 |
| C02 | R10 | Identity/pair/trust epoch/mTLS | 局部 | 三平台身份持久、多个活跃连接撤销；所有 transport 和 key 生命周期 |
| C03 | R10/R13 | TCP/LAN/SSH/QUIC adapters | 局部 | 真实局部数据面；LAN 跨物理机及公网 QUIC 路径证明 |
| C04 | R13 | Overlay/网络插件 | 局部 | Tailscale adapter 在 Mac mini↔AWS 的 IPv4/IPv6 tailnet-only TCP Serve 路径实测 PASS；反向路径、WireGuard 实际 peer 握手、Cloudflared 数据面和其他平台仍待验；Overlay 不等于 AIH 原生 UDP P2P |
| C05 | R13 | Relay/常驻接收 | 局部 | 隔离三进程、Mac/AWS relay、授权拒绝及有界接收；真实生产常驻和公网多节点 |
| C06 | R10/R13 | TLS/WSS/受管 SSH | 局部 | Mac/AWS 和 Mac/Windows 实际 WSS 读64KiB及重连；生产部署未验 |
| C07 | R13 | 发现及健康监测/动态选路 | 局部 | LAN multicast、路径选择、健康监测有局部验证；跨设备完整自动发现/切换 |
| C08 | R15 | Clipboard E2EE/opaque mailbox | 局部 | 三物理机真实双向加密、轮换、撤销、路径版本、持久 outbox/inbox；生产迁移及运维未验；v10有界增量归档三平台及故障恢复已验（598项），容量监测/物理缩容已验（645项），运行期磁盘类型化查询及Mac>16MiB实际压力已验；前两次补审PASS、Windows超16MiB已验；紧凑目录32代（三平台，752项）已验；AWS字节压力48项通过；启动逐代磁盘归并三平台及独立审查PASS；v10离线逐代磁盘归并三平台/CLI141项/独立审查PASS；正式无损目录换代及恢复已验（32→1后第33次追加，114691行6→2，独立源码/证据复审PASS）；累计容量上限、单代解析内存预算及生产未闭环 |
| C09 | R15/R16 | Bulk/文本/分片传输 | 局部 | TCP/QUIC/relay、多lane、receipt、SHA、路径版本/缓存隔离；长期容量和公网性能 |
| C10 | R18 | Resident 前台 CLI | 局部 | Mac49/Linux49/Windows44 核心真实运行检查，基线9b5b33c；非宿主服务 |
| C11 | R14 | Proxy borrowing 出口借用 | 局部 | Mac→Windows、Mac→AWS→Windows 实测；P2P/Fabric 统一选路及安全全矩阵 |
| C12 | R10 | 所有业务迁移统一 Fabric | 待开发 | RemoteFS/Exec/PTY/Proxy/Agent RPC/Clipboard，逐业务验证并保留安全语义 |

## D — Remote Workspace / RemoteFS

新增真实跨设备验收详见 [2026-12-05 Mac ↔ AWS Native Workspace E2E](./2026-12-05-mac-aws-native-workspace-e2e.md)。本轮只补充 D01/D02/D03/D05/D06/D07 的限定证据，状态仍为局部。

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| D01 | R03 | Mac 权威端/AWS FUSE 非 mirror | 局部 | 实际读写、AGY访问 Mac-only marker；其他平台/大项目；12-05 Mac mini M4↔AWS ARM64 实际 Native Connector + FUSE 双向读写、非 Mirror；隔离 Server/合成目录，SSH 转发，非 Agent 推理/生产。 |
| D02 | R04 | 读取/分页/随机访问/inode/symlink | 局部 | AWS/Mac 有实测；实体 MacBook x86_64 与 AWS ARM64 的 opt-in Linux 内核 FUSE 只读挂载、目录/文件读取、EROFS 写拒绝通过；PR #27 另验 Linux FUSE 内容/目录项失效和 delete notification（fake remote authority）；12-05 实际跨机 Connector/FUSE lookup/read 与 APFS SHA-256 校验；symlink、全 POSIX 语义及其他权威平台仍待验。 |
| D03 | R04 | 写入/创建/删除/rename/fsync/truncate | 局部 | 12-04 AWS ARM64 实际 `/dev/fuse` 可写挂载 Mac APFS：创建/写入/文件 fsync/父目录 fsync/根目录与子目录 fsync 全部通过，Mac 独立校验 SHA-256；go-fuse NodeFsyncer 正确委派 FileFsyncer。当前为隔离 scratch Workspace 的实验性挂载，生产可写挂载未注册；掉电/并发写、Windows NTFS 真机仍待验；12-05 真实 FUSE 操作矩阵 mkdir/create/write/append/rename/truncate/chmod/stat/unlink/rmdir 全 PASS；文件、子目录、FUSE 根目录 fsync PASS，Mac 独立 SHA-256 一致；Windows NTFS、并发写、掉电和生产可写挂载仍待验。 |
| D04 | R04 | 原子保存/替换、NTFS/ACL | 局部 | NTFS staged replacement、recovery、ACL 代码；Windows 实际完整写入/故障矩阵；PR #45 原生 Windows runner `Test RemoteFS and workspace connector (Windows)` PASS，覆盖 Windows RemoteFS 包内 NTFS 原子替换/目录 flush/ACL 现有回归；PR #51（run `47513698411`）补充 Junction 越界与外部硬链接拒绝回归 PASS；PR #51 首次尝试曾出现一次 `stale_handle`，失败 job 重跑通过；PR #52 的 50 次连续 NTFS 原子替换压力测试 PASS（0.979s），CI 保留压力门禁；真实 Windows 主机故障矩阵仍待验。 |
| D05 | R05 | Watch 双向变更 | 局部 | PR #26：Darwin/Linux native watch、topology reset、overflow、root identity、ack/replay；PR #27：AWS Linux `/dev/fuse` 内核内容/目录项失效、负目录项 create、identity-matched delete，50 轮/race 5 轮；PR #28：Mac mini M4 + AWS Ubuntu ARM64 各 30 轮验证 session replacement 后 watcher/generation/cursor 连续、race/vet PASS。12-05 真实 Mac↔AWS Connector Watch：Mac create、AWS FUSE create/write，darwin-fsnotify-v1 sequence 56–58、reset=false；经 SSH 转发。PR #51（run `47513698411`）原生 Windows runner：基础变更事件、拓扑 reset、ring overflow、root replacement 三项 Watch 测试 PASS（Windows fsnotify backend）；用户 Windows 主机、WSL2 和全 Harness watcher 验收仍待验。 |
| D06 | R04/R17 | Lease/身份/重连与正常退休 | 局部 | PR #22（取代旧 PR #17）已合并 `36637053`；AWS→Mac 三次 open/close、过期拒绝、1056ms Close；AWS ARM64 三类传输错误恢复原生复验与 go vet PASS；异常退休、模糊 open/崩溃待验；12-05 隔离 AWS Server 进程重启后 Connector 自动重连，Workspace/Connector ID 保持、Session ID 更新，原 FUSE mount 仍在线；生产部署重启及异常租约退休仍待验。 |
| D07 | R04/R17 | Durable descriptor/journal/cache | 局部 | 条件读 cache、write descriptor 恢复、namespace 见证；PR #22 已合并读句柄重绑回归；AWS ARM64 内核 FUSE 只读回归通过（fake Client）；Mac APFS↔AWS ARM64 实测同一读/写 FD 跨 SSH 隧道断线和 Connector Session 替换后继续读写、SHA-256 一致；Journal close/reopen：Intent/Ambiguous 保留并阻止写入、Committed 原结果幂等返回、Workspace/Authority scope mismatch 拒绝（Mac M4 race/vet PASS）；Linux FUSE 客户端新增 lost-response 单测（已提交但响应超时→同 ID Outcome 查询、不重复执行；unknown/ambiguous 关闭写门禁），PR #32 已合并；Linux 原生 Test/Race/Vet/CLI+Server Build PASS，Windows / Web CI PASS；authority helper-process 在真实 MutationWrite commit 后 os.Exit、父测试进程 reopen 并按原 ID 查询/重放不执行（Mac M4 race×3/vet PASS）；PR #37 Connector MutationOutcome writable/read-only/missing lease dispatch test/race/vet PASS；新增 before-Finish crash-window：文件写入/fsync/read-back 后、Journal Finish 前 helper 退出，重开后 Intent 保留、同 ID/新 ID 写入 fail-closed、marker 不覆盖（Mac M4 race×3/vet PASS；Linux ARM64/Windows AMD64 交叉编译 PASS）；Connector/Hub/WebSocket loopback 独立进程 lost-response E2E：commit 后 response frame 前退出，recoverable re-enroll 后 Outcome 恢复、同 ID replay 不重放、payload 冲突拒绝（Mac M4 full Test/Race、目标 Race×3、runtime、vet PASS；Linux/Windows test cross-build PASS）；原生 Linux CI 首轮 PASS；Windows 首轮发现首次绑定顺序冲突，已修复空私有 retained 目录误判并补正反测试；PR #42 最终 head 原生 Windows/Linux CI PASS。新增独立 Server/Hub 进程 pending-RPC crash/restart E2E：Connector commit 后 response frame 前阻塞，强制终止 HTTP/Hub 进程，复用 SQLite appstate 重启并 recoverable re-enroll，验证原身份、Outcome、同 ID 不重放、payload 冲突拒绝（Mac M4 目标 Race×5、adapter 全包 Test/Race、runtime、vet、Windows/Linux cross-build PASS；新测试原生 CI 待验）。AWS↔Mac 跨设备响应丢失、生产 Hub/Server/FUSE 部署重启、掉电及任意并发写一致性仍待验；12-05 同一打开的读写 FD 跨隔离 AWS Server/Hub 进程重启继续追加、fsync、seek/read；Mac APFS SHA-256 一致。未覆盖生产进程组、掉电、并发写和 24/48h soak。 |
| D08 | R08 | Windows 权威端及 NTFS 恢复 | 局部 | Job Object/NTFS恢复代码；真实 Windows 权威端完整读写及ACL；PR #45 原生 Windows runner `Test RemoteFS and workspace connector (Windows)` PASS；当前 authority 对 reparse point/readlink/symlink fail-closed，真实 Windows 主机完整写入、ACL、Job Object 与跨重启恢复仍待验。；Windows native authority 对多硬链接（link count>1）同样 fail-closed；hardlink 语义未支持。；12-05：AWS ARM64 上从当时 main `b86327e` 交叉构建 Windows AMD64 `aih.exe` 与 `aih-server.exe` 成功（PE32+）；main 代码验收基线 `55da9e5`。PR #51（run `47513698411`）原生 Windows RemoteFS/Connector tests、Junction/hardlink 边界回归、CLI/Server build PASS；PR #52（run `47514635539`）原子替换 50 次连续压力测试 PASS；真实 Windows 主机 Connector/Server E2E、ACL/Job Object/跨重启仍待执行。 |
| D09 | R08 | WSL2 authority FUSE 与隔离 | 待验 | dispatch、V4 supervisor、FUSE、PTY 实现/编译；真机断连/重启/ConPTY/bwrap |
| D10 | R08 | Ubuntu Desktop/MacBook 权威端 | 待验 | SSH 物理机已验不等于完整工作区；Ubuntu native FUSE/inotify/Agent |
| D11 | R04/R08 | Linux nsfs mountinfo 修复 | 闭环 | 24e2d4e9：AWS ARM64、实体 Ubuntu MacBook x86_64 实际 ext4 与 nsfs；三项 writer recovery 通过；新增 3 项 opaque-root 回归在 AWS ARM64 原生执行 PASS；不等于 WSL2 原生验收 |
| D12 | R04/R16 | 真实大仓库/多 Agent 并发/冲突 | 待验 | Shalou 等实际负载，权威端非受管写、原子覆盖、锁及恢复；不以 scratch 代替 |

## E — RemoteExec/PTY

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| E01 | R06 | 结构化远程执行、真实目标 cwd | 局部 | AWS AGY uname 返回 Darwin；所有命令路径/环境/退出码 |
| E02 | R06/R17 | 持久 PTY/attach/恢复/fencing | 局部 | 实现与局部验收；真实物理断网、持续任务不重复执行 |
| E03 | R06 | Native host runner lifecycle v2 | 局部 | 16ecf404 合并、Mac test/race/vet、多平台构建；整机/进程 crash 实验 |
| E04 | R06/R18 | Linux cgroup 与 macOS 进程隔离 | 待验 | delegated subtree crash cleanup、macOS group 非敌对隔离，严格 sandbox 待完善 |
| E05 | R06/R08 | Windows Job Object/WSL guest 进程族 | 待验 | 代码及编译；真实跨重启/断连清理 |
| E06 | R06/R07 | Hook install/recover/retire | 局部 | AGY live hook 清理；所有 harness 启动失败/崩溃/升级 |
| E07 | R06/R18 | 权限 broker/隔离执行/非受管竞争 | 待开发 | 完整 sandbox、外部写竞争、权限边界验收 |

## F — Agent/Harness 协作（关联工作线）

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| F01 | R07 | Provider-neutral workspace/harness | 局部 | 已有 AGY、Pi、Codex、Claude、DSH、OpenCode 原生 adapter；逐原生工具实测 |
| F02 | R03/R07 | AWS AGY→Mac 原生开发 | 局部 | gemini-4-hydrogen 真实读写/执行/正常退休，约0.3s metadata；长跑及对照未验 |
| F03 | R07 | Codex native App Server | 局部 | 0.173.0 0775→0755 staging、真实 thread/FUSE admission；未认证推理/真实写入；需正确账号配置 |
| F04 | R07 | Pi/DSH/Claude/OpenCode 原生远程工作区 | 局部 | 适配/部分持久会话证据；统一真实跨机 agent 读写/exec/recovery |
| F05 | R07 | 跨 Agent mailbox/ACK/幂等/持久/Canonical | 局部 | 既有 Pi/Codex/DSH 协议与 native session/ACK；所有 Harness 跨设备真实互调及不重复 |
| F06 | R07 | 真实 BYOK 多 Agent 推理 | 局部 | #25 多客户端真实消息账本；Qoder/Kiro 授权、DSH 503/限流、严格账号钉选仍开放 |
| F07 | R07/R17 | Thinking-on/无签名/Gateway 重启 | 局部 | 上游 #25 6/6，四原生客户端隔离 fixture 重启恢复；AWS `com.meadeo.ai_home.service` 已启用且运行，`Restart=always`/`RestartSec=5s`、`NRestarts=0`，journal 有一次 stop/start 后恢复监听记录；只证明监督配置，不证明真实 Gateway 状态/历史压缩/无签名推理恢复 |
| F08 | R07/R17 | 会话压缩/持久恢复/跨设备消息 | 局部 | 手动压缩与部分历史重组；全部自动压缩、跨设备及真实 provider 连续性 |
| F09 | R07 | 完整 Agent UI、拓扑及可观测 | 复核 | 独立 collaboration 工作线最新状态需复核，不能从协议 PASS 推断 UI |

## G — 性能

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| G01 | R16 | IPv4 UDP RTT 与丢包吞吐基线 | 局部 | Mini→Book RTT median9.85/P95 87.11ms；反向9.09/81.39ms；各20/20；短时2秒档位非链路极限 |
| G02 | R16 | 非对称吞吐根因 | 待验 | Mini→Book 约4–4.6 Mbps，反向79.91 Mbps；排除 harness/缓冲/CPU/WiFi/运营商 |
| G03 | R16 | QUIC/TCP 可靠吞吐、双向及并发 | 待验 | 30–60秒、预热、多轮、CPU/内存、p50/p95/p99、丢包/jitter/重传 |
| G04 | R16 | QoS/自适应拥塞/背压 | 局部 | Fabric weighted/bulk 有局部实现；真实广域网多业务相互干扰与控制 |
| G05 | R16 | 多路径聚合及独立故障域 | 局部 | 多lane/weighted/分片回退已验部分；独立物理路径、聚合增益、动态权重 |
| G06 | R16 | VS Code Remote SSH 同条件对照 | 待验 | 历史4KiB metadata p50 271.76/p95 345.03ms、6MiB约0.94MiB/s；未证明超越 |
| G07 | R16 | Tailscale/FRP/WireGuard/SSH 性能对照 | 待验 | 同端点、同时间、同负载、区分直连/relay |
| G08 | R16 | 网络路径/业务延迟遥测 | 局部 | 既有 health/path metrics；端到端 RPC、PTY首字节、文件保存、p99及错误原因统一 |

## H — 安全

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| H01 | R10/R18 | 主机/节点 pin、拒绝不可信路径 | 局部 | SSH/Fabric mTLS、scope/epoch/revoke负例；完整跨transport撤销 |
| H02 | R10 | 凭据不跨备用地址/明文/重定向 | 闭环 | 指定 C01/C02/D01 隔离门禁 PASS；不等于所有业务安全 |
| H03 | R18 | 签名插件、篡改及恢复隔离 | 局部 | WireGuard 0.1.3 signed；Tailscale0.3.1/SOCKS Bridge1.1.1 历史 unsigned，Cloudflared/TS 新制品发布迁移待复核 |
| H04 | R13/R18 | WireGuard 实际握手/Cloudflare origin | 阻塞 | 需管理员实际WG配置，Cloudflare origin公网字节未验；既有安全检查限制不绕过 |
| H05 | R10/R18 | E2EE/证书轮换/CA 生命周期 | 局部 | 实际三节点密钥交换、叶证书热换、错证拒绝；正式自动续期/CA治理 |
| H06 | R18 | 资源限额、抗耗尽、重放和审计 | 局部 | 有界 listener/queue、epoch/receipt；长期容量、DoS与日志脱敏全验 |
| H07 | R18 | 独立安全审查、生产权限/回退 | 待验 | 既有 reviewer 超时/模型不可用，仅限定 self_review；需独立结论 |

## I — 恢复与长期稳定性

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| I01 | R17 | transport 重连/路径中断 | 局部 | SSH故障注入、原生reverse close恢复、Fabric fallback；公网 P2P 与物理断网 |
| I02 | R17 | session/传输恢复、幂等/无重放 | 局部 | durable receipts/journal/lease/ACK；Journal close/reopen 的 Intent/Ambiguous/Committed 安全回归通过；in-flight 真实任务断网及跨机 mutation 响应丢失恢复仍待验；Linux FUSE 客户端 fake-authority lost-response 单测已新增并随 PR #32 合并；Linux 原生 Test/Race/Vet PASS；Mac M4 authority helper-process exit/reopen + race×3/vet PASS；PR #37 Connector MutationOutcome writable/read-only/missing lease dispatch test/race/vet PASS；before-Finish crash-window 独立进程恢复 + race×3/vet PASS；Connector/Hub/WebSocket loopback lost-response 独立进程 E2E：Outcome 恢复、同 ID 不重放、payload 冲突拒绝（Mac full/race、目标 race×3、runtime/vet PASS；Linux/Windows cross-build PASS；PR #42 最终 head 原生 Linux/Windows CI PASS；新增 Server/Hub pending-RPC process-exit/restart E2E（Mac M4 Race×5、adapter full Test/Race、runtime/vet、cross-build PASS；PR #45（`ec887f4`）已合并；原生 Windows/Linux package tests、Linux race/build/vet PASS） |
| I03 | R17 | Gateway/Hub/Agent/Connector crash | 局部 | 隔离重启与进程所有权有证据；AWS systemd user service 已启用 `Restart=always`，Journal close/reopen、authority helper-process commit/lost-response、before-Finish crash-window，以及 Connector/Hub/WebSocket loopback helper-process 在 commit 后 response 前退出、recoverable re-enroll 与 Outcome 恢复 E2E 已通过 Mac M4；PR #42 最终 head 原生 Linux/Windows CI PASS；新增独立 HTTP/Hub Server 子进程在 mutation commit 后、response frame 前被强制终止，SQLite Store 重开、Connector recoverable re-enroll 与 Outcome 恢复 E2E（Mac M4 Race×5、adapter full Test/Race、runtime/vet、cross-build PASS；PR #45（`ec887f4`）已合并；原生 Windows/Linux package tests、Linux race/build/vet PASS）。尚未对生产 AWS Server/FUSE 部署做 crash injection；跨设备 kill/重启/re-enroll、状态恢复与持久会话仍待验 |
| I04 | R17 | Wi-Fi/网络切换/睡眠/地址变更 | 待验 | IPv4/v6/NAT重绑定、TCP/QUIC、Agent任务和文件完整性 |
| I05 | R17 | 24h/48h soak | 待验 | 早前48h计划实际424秒中止；三节点持续负载门禁曾失败，不得宣告长期稳定 |
| I06 | R17 | 数据持久化/备份/灾难恢复 | 待验 | SQLite/lease/revision已有；正式备份回退、磁盘满、容量及一致性 |

## J — 产品化

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| J01 | R08 | 四平台编译 | 闭环 | SSH范围 Darwin arm64/Win amd64/Linux amd64+arm64；完整当前产品版本需各自回归 |
| J02 | R08 | 真机平台矩阵 | 局部 | Mini macOS/Book Ubuntu/AWS arm64/Windows/WSL SSH 已验；各自 native workspace、桌面及业务全矩阵 |
| J03 | R01/R10 | WebUI 路径状态/主机/配置/监测 | 待验 | 组件与部分隔离浏览器通过；完整实际操作链路/错误提示 |
| J04 | R18 | launchd/systemd/Windows SCM 常驻及开机 | 阻塞 | 前台 resident 三平台通过；服务注册验收被安全检查拒绝，未执行；真实开机恢复待验 |
| J05 | R18 | 生产升级/迁移/回滚 | 待验 | 隔离产品 CLI/server 已验局部；未宣称新版全部生产部署 |
| J06 | R18 | 文档/CLI/用户操作/诊断 | 局部 | 专项文档与 CLI 已有；统一 doctor、可读失败原因及运维手册 |

## K — 工程交付

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| K01 | R09 | PR12 SSH 合并/CI | 闭环 | 4c5373a6；合并前后 Go/Provider/Web 通过，后续源码版本另验 |
| K02 | R18 | 前端全仓 ESLint/tsc 技术债 | 待验 | PR12 基线828 errors，增量 gate 通过不等于全量 lint clean；最新错误数需复核 |
| K03 | R01–R18 | 统一总台账与证据 | 局部 | R01–R18 主线 + 本表完整 98 个历史实施编号；后续持续核对原始计划 |
| K04 | R18 | Worktree/branch/artifact 清理 | 局部 | 12-04 清理 6 个已合并且 clean 的历史 worktree、2 个失效 worktree 注册和本轮临时测试文件；保留 dirty、未合并及其他 Agent 工作树，不擅自删除 |
| K05 | R18 | 最终版本全量回归与独立评审 | 待验 | 并行主线变化，按固定候选 SHA 执行；记录编译与真机差异、CI、审查 |


## 2026-12-04 RemoteWatch / FUSE 补充

- [PR #26](https://github.com/madou1217/ai_home/pull/26) 与 [PR #27](https://github.com/madou1217/ai_home/pull/27) 已合并。原生 Watch 协议、消费端游标和 Linux FUSE 内核通知有了独立自动化回归。
- AWS Ubuntu ARM64：真实 `/dev/fuse` 内核通知集成 50 轮、race 5 轮，既有只读挂载集成、完整 remotefsmount 包测试、race、vet PASS。
- 仍不能将 fake authority 的内核测试写成真实 Mac↔AWS Connector E2E；D05 保持“局部”，不提升为“闭环”。


## 2026-12-04 RemoteWatch 会话连续性补充

- [PR #28](https://github.com/madou1217/ai_home/pull/28) 已合并（`3af3c0c7`）。Mac mini M4 与 AWS Ubuntu ARM64 分别重复 30 轮，race/vet 均通过。
- 这验证的是 connector session replacement 下本机 native Watch source 的生命周期与 cursor 连续性；不替代 Mac↔AWS 真实网络 E2E。


## 2026-12-04 RemoteFS Journal 重启安全补充

- R04/R17：Journal close/reopen 后 Intent/Ambiguous 不会自动重放，仍阻止新写；Committed 返回原结果且不重复执行；不同 Workspace / Authority 不能复用同一数据库。Mac mini M4 测试、race、vet 通过。
- 该项不提升 D07 / I02 / I03 状态：真实服务进程崩溃、跨机在途 mutation 响应丢失、掉电恢复和跨机故障注入仍待验。Linux FUSE 客户端 lost-response 单测已新增，Linux 原生 Test/Race/Vet/CLI+Server Build PASS。
- 详见 [Journal 重启安全验收](./2026-12-04-journal-restart-recovery.md)。

## 2026-12-06 协作追加恢复见证（待集成）

D03/D07、R04/R17：authority 追加前像/结果持久化、同挂载 FUSE 活跃 append peer 版本连续性已实现。Mac APFS native probe 六写者 reset 前后 120 条及 Journal 120 份回执通过，外部修改拒绝；不代表跨设备 FUSE/Windows 真机。D03/D07/I02/I03 不提升状态，待独立审查、真实同 FD 断线验收及 main 合并。[验收证据](./2026-12-05-mac-aws-native-workspace-e2e.md#9-2026-12-06-同挂载协作追加的-session-恢复见证)。

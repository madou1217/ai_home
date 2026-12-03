# AIH 远程开发与网络系统 — Master Closure Ledger V1.0

基准：2026-12-03。仓库 madou1217/ai_home。本地源码盘点 HEAD f4bfb2f7（并行 main 持续变化）；SSH 合并 PR #12 / 4c5373a6；原生反向隧道验收 f8e640ba；公网 UDP 独立探针日志 2026-12-03。本台账是需求与验收索引，不替代各专项证据，也不声明所有结果在同一最终提交重新运行。范围为 SSH、网络/P2P、远程工作区、远程 Agent 及相关生产交付；其他应用（Markdown、翻译、剪贴板 UI 等）的独立产品需求不在此范围，Fabric 剪贴板数据面在内。

状态：闭环=该行限定范围已开发、验收、合并；局部=有真实证据但存在未验范围；待验=实现已见、实际验收不足；待开发=功能缺失或不完整；阻塞=外部条件不足；复核=最新状态/历史证据不足。状态按证据更新，禁止以交叉编译代替真机、以同机多进程代替跨物理机、以中继冒充直连、以 fixture 冒充真实模型、以实验部署冒充生产。优先级 P0=安全/核心前置，P1=性能/完整性，P2=扩展/长期治理。每行独立，不做未经定义的百分比。

## A — SSH
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| A01 | Mac mini→Windows SSH | 闭环 | 实际认证、执行、浏览、文件操作；PR12 |
| A02 | Mac mini→物理 MacBook Ubuntu | 闭环 | Apple MacBookPro12,1、x86_64，真实文件操作及二次连接 |
| A03 | Mac mini→AWS Linux | 局部 | 已有真实 SSH/RemoteFS；统一矩阵复验 |
| A04 | macOS SSH 本机、MacBook→Mac mini | 闭环 | Darwin ARM64 本机；跨网段经 AIH native reverse 实际双向文件操作 |
| A05 | Windows→WSL2 动态跳板 | 闭环 | Debian wsl://、动态 NAT 地址、SSH 读写；不等于 WSL FUSE 权威端 |
| A06 | IPv4/IPv6 SSH、跳板与代理路由 | 局部 | Windows/Linux 既有 IPv6 SSH 成功含 overlay；原生公网 IPv6 全方向另验 |
| A07 | 主机密钥、密码/文件密钥/Agent | 局部 | 严格校验、稳定逻辑身份已验；所有认证组合及 launchd SSH_AUTH_SOCK 兼容未全面验收 |
| A08 | Windows PowerShell/cmd 与 POSIX argv | 局部 | 真实 cmdlet/文件操作通过；复杂 quoting/Unicode/路径及非默认 shell 矩阵 |
| A09 | SSH 断线重连、PTY 正常退出 | 闭环 | TCP 故障注入重连、Windows 正常退出不重连；非命令续跑 |
| A10 | 原生反向隧道生命周期 | 闭环 | 动态端口、手动重连、关闭底层后恢复、释放监听；非生产常驻 |
| A11 | 固定端口/所有方向/长期 SSH | 局部 | Windows 固定反向端口 fail-closed；Windows/AWS→其他节点全矩阵、休眠/24h 未验 |
| A12 | 完整 SSH WebUI 配置及生产常驻 | 待验 | PR12 UI 构建、局部 lint；完整浏览器操作和生产重启恢复未验 |
## B — P2P/NAT
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| B01 | Mini↔Book 公网 IPv4 UDP 打洞 | 局部 | 独立 STUN 探针，同 socket，双端各241认证包；不是 AIH native |
| B02 | AIH native rendezvous + QUIC | 局部 | 同机三进程认证/候选/QUIC 及服务器 opt-in 已有；物理公网链路未验 |
| B03 | IPv6 native Rendezvous | 待开发 | tcp4/udp4、IPv4 6-byte 地址编码限制；双栈版本化、兼容和 family 校验 |
| B04 | Book 公网 IPv6 | 阻塞 | 只有 link-local、无默认路由，errno101；Mini IPv6 STUN 两端点通过；检查 netplan/networkd RA、上游 RA/PD（变更需授权） |
| B05 | Fake-IP/DNS 与物理出站 | 待开发 | 域名返回198.18/虚拟IPv6，数字真实 STUN 地址成功；可信解析、显式路由、错误诊断 |
| B06 | 公网协调器 | 阻塞 | AWS 临时 TCP/UDP 监听探针被执行安全检查拒绝，未重试；合法现有/授权协调端待提供 |
| B07 | STUN/ICE 多候选 | 待开发 | host/srflx/relay、双栈、同 socket、候选时效、优先级、受信任信令；当前自研观测不是 RFC STUN |
| B08 | NAT 兼容矩阵 | 待验 | 两个 STUN 映射相同不能判定完整 NAT 类型；CGNAT/对称NAT/双重NAT/IPv6防火墙待验 |
| B09 | 打洞重试、保活及地址变化 | 待开发 | bounded retry、rebinding、路由切换，严格身份和端点证据 |
| B10 | IPv4/IPv6 自动择优及重新探测 | 待开发 | IPv6 优先不硬编码，按 RTT/损失/成功率择优，失败降级 |
| B11 | Relay fallback/恢复 direct | 局部 | 既有真实 UDP blackhole fallback/安全拒绝，公网完整 direct→relay→direct 未验 |
| B12 | TCP 打洞 | 待验 | 尚未实测；UDP/QUIC 首选，TCP 可行性与需求评估后开发 |
| B13 | Tailscale native direct 对照 | 局部 | 其他节点 CurAddr direct 历史证据；Book 当前未入 tailnet，两机对照未验 |
| B14 | P2P 可观测路径 | 局部 | 既有 mode/confidence/evidence；双端数据证据、路径变更、实际 relay 字节统计尚需统一 |
## C — Network Fabric
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| C01 | 统一 transport/service/path/policy | 局部 | NodeID+ServiceID、path registry 与版本、策略准入；业务全量迁移 |
| C02 | Identity/pair/trust epoch/mTLS | 局部 | 三平台身份持久、多个活跃连接撤销；所有 transport 和 key 生命周期 |
| C03 | TCP/LAN/SSH/QUIC adapters | 局部 | 真实局部数据面；LAN 跨物理机及公网 QUIC 路径证明 |
| C04 | Overlay/网络插件 | 局部 | Tailscale/WireGuard/Cloudflared 接入；不能默认当 direct |
| C05 | Relay/常驻接收 | 局部 | 隔离三进程、Mac/AWS relay、授权拒绝及有界接收；真实生产常驻和公网多节点 |
| C06 | TLS/WSS/受管 SSH | 局部 | Mac/AWS 和 Mac/Windows 实际 WSS 读64KiB及重连；生产部署未验 |
| C07 | 发现及健康监测/动态选路 | 局部 | LAN multicast、路径选择、健康监测有局部验证；跨设备完整自动发现/切换 |
| C08 | Clipboard E2EE/opaque mailbox | 局部 | 三物理机真实双向加密、轮换、撤销、路径版本、持久 outbox/inbox；生产迁移及运维未验 |
| C09 | Bulk/文本/分片传输 | 局部 | TCP/QUIC/relay、多lane、receipt、SHA、路径版本/缓存隔离；长期容量和公网性能 |
| C10 | Resident 前台 CLI | 局部 | Mac49/Linux49/Windows44 核心真实运行检查，基线9b5b33c；非宿主服务 |
| C11 | Proxy borrowing 出口借用 | 局部 | Mac→Windows、Mac→AWS→Windows 实测；P2P/Fabric 统一选路及安全全矩阵 |
| C12 | 所有业务迁移统一 Fabric | 待开发 | RemoteFS/Exec/PTY/Proxy/Agent RPC/Clipboard，逐业务验证并保留安全语义 |
## D — Remote Workspace / RemoteFS
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| D01 | Mac 权威端/AWS FUSE 非 mirror | 局部 | 实际读写、AGY访问 Mac-only marker；其他平台/大项目 |
| D02 | 读取/分页/随机访问/inode/symlink | 局部 | AWS/Mac 有实测；全平台语义矩阵 |
| D03 | 写入/创建/删除/rename/fsync/truncate | 局部 | Mac/Linux 权威端及 Mac-backed FUSE 真机；Windows 全量真机 |
| D04 | 原子保存/替换、NTFS/ACL | 待验 | NTFS staged replacement、recovery、ACL 代码；Windows 实际完整写入/故障矩阵 |
| D05 | Watch 双向变更 | 局部 | native watch、journal 实测；跨机 inotify/FSEvents/ReadDirectoryChangesW、溢出/rename顺序及重扫 |
| D06 | Lease/身份/重连与正常退休 | 局部 | AWS→Mac 三次 open/close、过期拒绝、1056ms Close；异常/模糊open/崩溃待验 |
| D07 | Durable descriptor/journal/cache | 局部 | 条件读cache、write descriptor恢复、namespace见证；掉电及任意并发写入一致性 |
| D08 | Windows 权威端及 NTFS 恢复 | 待验 | Job Object/NTFS恢复代码；真实 Windows 权威端完整读写及ACL |
| D09 | WSL2 authority FUSE 与隔离 | 待验 | dispatch、V4 supervisor、FUSE、PTY 实现/编译；真机断连/重启/ConPTY/bwrap |
| D10 | Ubuntu Desktop/MacBook 权威端 | 待验 | SSH 物理机已验不等于完整工作区；Ubuntu native FUSE/inotify/Agent |
| D11 | Linux nsfs mountinfo 修复 | 待验 | 3e9a97ed side branch 已实测 AWS 相关 Go/Python；未合并，需复核当前 main 是否已独立解决 |
| D12 | 真实大仓库/多 Agent 并发/冲突 | 待验 | Shalou 等实际负载，权威端非受管写、原子覆盖、锁及恢复；不以 scratch 代替 |
## E — RemoteExec/PTY
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| E01 | 结构化远程执行、真实目标 cwd | 局部 | AWS AGY uname 返回 Darwin；所有命令路径/环境/退出码 |
| E02 | 持久 PTY/attach/恢复/fencing | 局部 | 实现与局部验收；真实物理断网、持续任务不重复执行 |
| E03 | Native host runner lifecycle v2 | 局部 | 16ecf404 合并、Mac test/race/vet、多平台构建；整机/进程 crash 实验 |
| E04 | Linux cgroup 与 macOS 进程隔离 | 待验 | delegated subtree crash cleanup、macOS group 非敌对隔离，严格 sandbox 待完善 |
| E05 | Windows Job Object/WSL guest 进程族 | 待验 | 代码及编译；真实跨重启/断连清理 |
| E06 | Hook install/recover/retire | 局部 | AGY live hook 清理；所有 harness 启动失败/崩溃/升级 |
| E07 | 权限 broker/隔离执行/非受管竞争 | 待开发 | 完整 sandbox、外部写竞争、权限边界验收 |
## F — Agent/Harness 协作（关联工作线）
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| F01 | Provider-neutral workspace/harness | 局部 | 已有 AGY、Pi、Codex、Claude、DSH、OpenCode 原生 adapter；逐原生工具实测 |
| F02 | AWS AGY→Mac 原生开发 | 局部 | gemini-4-hydrogen 真实读写/执行/正常退休，约0.3s metadata；长跑及对照未验 |
| F03 | Codex native App Server | 局部 | 0.173.0 0775→0755 staging、真实 thread/FUSE admission；未认证推理/真实写入；需正确账号配置 |
| F04 | Pi/DSH/Claude/OpenCode 原生远程工作区 | 局部 | 适配/部分持久会话证据；统一真实跨机 agent 读写/exec/recovery |
| F05 | 跨 Agent mailbox/ACK/幂等/持久/Canonical | 局部 | 既有 Pi/Codex/DSH 协议与 native session/ACK；所有 Harness 跨设备真实互调及不重复 |
| F06 | 真实 BYOK 多 Agent 推理 | 局部 | #25 多客户端真实消息账本；Qoder/Kiro 授权、DSH 503/限流、严格账号钉选仍开放 |
| F07 | Thinking-on/无签名/Gateway 重启 | 局部 | 上游 #25 6/6，四原生客户端隔离 fixture 重启恢复；共享真实 Gateway 及自动压缩终态未验 |
| F08 | 会话压缩/持久恢复/跨设备消息 | 局部 | 手动压缩与部分历史重组；全部自动压缩、跨设备及真实 provider 连续性 |
| F09 | 完整 Agent UI、拓扑及可观测 | 复核 | 独立 collaboration 工作线最新状态需复核，不能从协议 PASS 推断 UI |
## G — 性能
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| G01 | IPv4 UDP RTT 与丢包吞吐基线 | 局部 | Mini→Book RTT median9.85/P95 87.11ms；反向9.09/81.39ms；各20/20；短时2秒档位非链路极限 |
| G02 | 非对称吞吐根因 | 待验 | Mini→Book 约4–4.6 Mbps，反向79.91 Mbps；排除 harness/缓冲/CPU/WiFi/运营商 |
| G03 | QUIC/TCP 可靠吞吐、双向及并发 | 待验 | 30–60秒、预热、多轮、CPU/内存、p50/p95/p99、丢包/jitter/重传 |
| G04 | QoS/自适应拥塞/背压 | 局部 | Fabric weighted/bulk 有局部实现；真实广域网多业务相互干扰与控制 |
| G05 | 多路径聚合及独立故障域 | 局部 | 多lane/weighted/分片回退已验部分；独立物理路径、聚合增益、动态权重 |
| G06 | VS Code Remote SSH 同条件对照 | 待验 | 历史4KiB metadata p50 271.76/p95 345.03ms、6MiB约0.94MiB/s；未证明超越 |
| G07 | Tailscale/FRP/WireGuard/SSH 性能对照 | 待验 | 同端点、同时间、同负载、区分直连/relay |
| G08 | 网络路径/业务延迟遥测 | 局部 | 既有 health/path metrics；端到端 RPC、PTY首字节、文件保存、p99及错误原因统一 |
## H — 安全
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| H01 | 主机/节点 pin、拒绝不可信路径 | 局部 | SSH/Fabric mTLS、scope/epoch/revoke负例；完整跨transport撤销 |
| H02 | 凭据不跨备用地址/明文/重定向 | 闭环 | 指定 C01/C02/D01 隔离门禁 PASS；不等于所有业务安全 |
| H03 | 签名插件、篡改及恢复隔离 | 局部 | WireGuard 0.1.3 signed；Tailscale0.3.1/SOCKS Bridge1.1.1 历史 unsigned，Cloudflared/TS 新制品发布迁移待复核 |
| H04 | WireGuard 实际握手/Cloudflare origin | 阻塞 | 需管理员实际WG配置，Cloudflare origin公网字节未验；既有安全检查限制不绕过 |
| H05 | E2EE/证书轮换/CA 生命周期 | 局部 | 实际三节点密钥交换、叶证书热换、错证拒绝；正式自动续期/CA治理 |
| H06 | 资源限额、抗耗尽、重放和审计 | 局部 | 有界 listener/queue、epoch/receipt；长期容量、DoS与日志脱敏全验 |
| H07 | 独立安全审查、生产权限/回退 | 待验 | 既有 reviewer 超时/模型不可用，仅限定 self_review；需独立结论 |
## I — 恢复与长期稳定性
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| I01 | transport 重连/路径中断 | 局部 | SSH故障注入、原生reverse close恢复、Fabric fallback；公网 P2P 与物理断网 |
| I02 | session/传输恢复、幂等/无重放 | 局部 | durable receipts/journal/lease/ACK；in-flight 真实任务断网恢复 |
| I03 | Gateway/Hub/Agent/Connector crash | 局部 | 隔离重启与进程所有权；跨平台全链路 kill/重启/re-enroll |
| I04 | Wi-Fi/网络切换/睡眠/地址变更 | 待验 | IPv4/v6/NAT重绑定、TCP/QUIC、Agent任务和文件完整性 |
| I05 | 24h/48h soak | 待验 | 早前48h计划实际424秒中止；三节点持续负载门禁曾失败，不得宣告长期稳定 |
| I06 | 数据持久化/备份/灾难恢复 | 待验 | SQLite/lease/revision已有；正式备份回退、磁盘满、容量及一致性 |
## J — 产品化
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| J01 | 四平台编译 | 闭环 | SSH范围 Darwin arm64/Win amd64/Linux amd64+arm64；完整当前产品版本需各自回归 |
| J02 | 真机平台矩阵 | 局部 | Mini macOS/Book Ubuntu/AWS arm64/Windows/WSL SSH 已验；各自 native workspace、桌面及业务全矩阵 |
| J03 | WebUI 路径状态/主机/配置/监测 | 待验 | 组件与部分隔离浏览器通过；完整实际操作链路/错误提示 |
| J04 | launchd/systemd/Windows SCM 常驻及开机 | 阻塞 | 前台 resident 三平台通过；服务注册验收被安全检查拒绝，未执行；真实开机恢复待验 |
| J05 | 生产升级/迁移/回滚 | 待验 | 隔离产品 CLI/server 已验局部；未宣称新版全部生产部署 |
| J06 | 文档/CLI/用户操作/诊断 | 局部 | 专项文档与 CLI 已有；统一 doctor、可读失败原因及运维手册 |
## K — 工程交付
| ID | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|
| K01 | PR12 SSH 合并/CI | 闭环 | 4c5373a6；合并前后 Go/Provider/Web 通过，后续源码版本另验 |
| K02 | 前端全仓 ESLint/tsc 技术债 | 待验 | PR12 基线828 errors，增量 gate 通过不等于全量 lint clean；最新错误数需复核 |
| K03 | 统一总台账与证据 | 局部 | 本文 V1，后续逐轮维护；历史会话不能完整恢复，需按仓库证据补齐 |
| K04 | Worktree/branch/artifact 清理 | 局部 | PR12 自有工作树分支已清；3e9a97ed 未合并不得删；0b2ee431 已入 origin/main 但1项dirty；9dbb7954 merged但11项dirty；b57cffe8 merged clean需确认归属/证据再清；16ecf404 merged但4项dirty。其他 Agent 不擅删 |
| K05 | 最终版本全量回归与独立评审 | 待验 | 并行主线变化，按固定候选 SHA 执行；记录编译与真机差异、CI、审查 |
 
## 近期 IPv4 UDP 证据（独立探针）
| 目标 Mbps | Mini→Book goodput Mbps | 丢包% | Book→Mini goodput Mbps | 丢包% |
|---:|---:|---:|---:|---:|
|5|4.63|5.76|4.87|0|
|20|4.41|77.53|19.65|0|
|50|4.03|91.77|47.93|0.48|
|100|4.43|95.49|79.91|16.96|
两端使用相同 UDP socket，真实公网 STUN 映射及认证 peer 流量；SSH 仅启动/候选交换。2s 档位和 Python 探针不证明上限或 ISP 限速。IPv6 Book 无路由；AWS 协调器测试被阻止。

## 执行顺序及验收
1. M0 基线治理：复核 side branch、已合并但 dirty 工作树归属及证据；固定本台账版本/提交。不因规划暂停现有有效开发。
2. M1 P2P P0（B02–B10、B14、G01–G03）：双栈候选协议向后兼容，可信解析/物理绑定，现有授权协调端，实际原生 QUIC/mTLS 两机 v4 打洞并证明无数据面中继；v6 有路由时真机，缺条件独立标阻塞；失败返回真实原因。两方向各三次、30–60s、分位数及 SHA/重传，记录基线，不以单次短包通过为交付。
3. M2 自适应网络（B11–B13、C03–C07、G04/G05/G07/G08、I01/I04）：NAT/family/网络变化测试，direct→relay→direct，证据准确、不中断/不重放可恢复业务；对照 Tailscale/WG/SSH/FRP、区分路径类型。TCP hole punching 可行性单独评估，不阻断 UDP 核心。
4. M3 Remote Workspace（D/E、C12、F01–F04）：真实 Mac/AWS/Windows/WSL/Ubuntu MacBook 多权威端，原子写、权限、watch、租约、进程隔离、Agent native 工具、实际项目多写者及 VS Code Remote SSH 对照。失败定位到明确子项。
5. M4 Agent/业务（F05–F09、C08–C11、I02/I03）：真实模型跨 Agent ACK、持久/重启/压缩/思考连续性及 Clipboard/Proxy/RemoteFS/PTY 统一传输；账号限流/授权独立阻塞。禁止已ACK任务盲目重放。
6. M5 生产门禁（A11/A12、H/J、I05/I06、K）：固定发布 SHA、三/四平台原生验收、24h+48h soak、资源及故障注入、独立安全审查、签名、宿主开机/重启、迁移/回退、生产授权。不绕过已拒绝的管理员/工具操作。

## 每轮固定汇报（强制）
- 首先读本台账和本轮相关专项文档/最新代码，复核并行 main 与状态。
- 本轮目标（ID）、新增成果、真实测试命令/平台/数据/退出码、失败和复测、commit/PR/main/CI、日志路径。
- **完整保留 A–K 所有 ID 及其最新状态**；无变化写“无变化”，不省略之前已完成或未完成项。新需求新增 ID，不覆盖或删除旧项；废弃必须说明原因并保留历史。若证据被清理/过时，明确降级为复核。
- 下一轮按 P0→P1→P2，外部阻塞单独列明，不循环重试，不把部分 PASS 升格为整模块闭环。
- 独立工作树，明确范围后提交/合并；确认祖先、clean、无运行占用，先保留轻量证据，再及时删除自己的已合并 worktree/branch/重复大制品；其他 Agent、dirty 或未合并工作保留。不要清理历史证据来制造全绿。

## 专项证据索引
- [SSH closure](../remote/2026-12-03-cross-platform-ssh-wsl-closure.md)
- [Remote Workspace v2](../remote/2026-11-29-remote-workspace-v2.md)
- [Network Fabric acceptance](../architecture/network-fabric-acceptance.md)
- [Network Fabric weighted acceptance](../architecture/network-fabric-weighted-acceptance.md)
- [Proxy borrowing and P2P](../architecture/proxy-borrowing-and-p2p.md)
- [Network Fabric P1 spec](../superpowers/specs/2026-11-30-network-fabric-p1.md)
- [Tailscale acceptance](../remote/2026-11-23-tailscale-tailnet-acceptance.md)
- [WireGuard acceptance](../remote/2026-11-23-wireguard-tunnel-acceptance.md)
- [Collaboration account25](../architecture/collaboration-acceptance-account25-20261129.md)
- [Thinking continuity](../architecture/collaboration-thinking-continuity-20261129.md)
- Mac mini ignored evidence: .test-artifacts/p2p-macbook-macmini-20261203/ and .test-artifacts/macbook-physical-acceptance-20261203/; latest independent UDP tests not AIH native.
- 本轮为规划与证据盘点，不修改运行时代码/生产配置，不新增 worktree，不声称新测试通过。历史完整原会话未能恢复，使用可见会话、历史摘要和仓库记录作为 V1；后续持续校对。

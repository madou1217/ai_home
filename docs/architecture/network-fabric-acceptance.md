# Network Fabric P0 验收台账

状态：源码基线已实现，部分隔离验收通过；P0 生产交付门禁仍开放。基线 edfc576e，验证环境 Mac（2026-11-30）。

| 门禁 | 期望 | 状态 |
|---|---|---|
| A01 | 原始需求与 ADR/计划 | 文档落地，含 5 个 ADR |
| B01 | NodeID 派生、信任、epoch、service/path/egress 拒绝 | 纯策略源码落地；生成真实 Ed25519 key，允许授权及撤销拒绝通过；其他字段组合未在本轮 Mac 探针中逐项覆盖 |
| B02 | 真实设备握手、密钥安全存储、撤销所有活跃连接 | 未实现；P1 依赖，不能当生产准入 |
| C01 | 未验证备用地址零凭据 | 代码门禁；真实隔离 HTTP 验证通过 |
| C02 | 307/308 不重放 key 或 bearer | 真实 307 探针通过；308 由同一全重定向拒绝策略覆盖，未单独实测 |
| C03 | 服务器同步加密与密钥归属 | 受信任服务器模式；独立端到端密钥交换未实现 |
| D01 | 公网 HTTP/WS 拒绝且不发送凭据 | 真实隔离探针验证通过；Workspace enrollment 和连接 URL 拒绝非 loopback 明文，HTTP redirect 拒绝 |
| D02 | WSS/受管隧道与实际远程工作区回归 | 本机真实 TLS/WSS enrollment、实际 Handler/Hub/RemoteFS 读文件 RPC、会话重连 4 项通过；跨设备、真实受管隧道仍待验 |
| E01 | 网络插件可信签名、启用拒绝未签名 | 临时实际制品验签：无签名/不受信任发布者拒绝、受信任签名接受；WireGuard 0.1.3 真实安装及启用成功；新增显式启用前重新核验当前信任根、制品摘要与解包文件；真实只读制品探针通过，新宿主源码尚未部署 |
| E02 | Tailscale 多 peer 不汇总直连 | 真实 tailscale status：Backend Running、1 个 online peer、mode unknown；本轮未覆盖多在线 peer |
| E03 | WG 接口无近期握手不宣称隧道 | WireGuard 0.1.3 签名制品已安装且插件实例已启用；wg/wg-quick/wireguard-go 实际可执行，未启动隧道；真实握手待验 |
| E04 | Cloudflare PID 不宣称 edge 可达 | Python 语法通过；实际已安装但未运行；临时真实 sleep 进程 PID 拒绝通过；真实 edge/origin 待验 |
| E05 | 旧已启用插件、所有恢复/安装入口一致 | Go 宿主恢复与候选代次重验签源码已落地；真实注册表只读检查隔离两未签名实例，保留两签名网络插件；旧制品迁移与部署待完成 |
| F01 | 主仓库聚焦测试、真实隔离负例、独立评审 | 6 个 Go 包聚焦 go test 成功；同范围 go vet 成功；隔离探针 17 项 PASS；3 插件语法通过。独立 reviewer 不可用，仅自审 |
| F02 | 三插件签名发布、生产跨设备验收 | 未发布/未部署 |

不得将 go test 无测试文件的包计为测试用例通过。无 Windows/AWS 实机、无签名发布、无生产重启时明确标记未验。历史证据只作追溯。


## 实际证据与复核
- `go test ./core/network ./internal/adapters/pluginartifact ./internal/adapters/workspaceconnector ./internal/adapters/workspaceconnectorapi ./internal/runtime/clipboardruntime ./internal/runtime/pluginhost`：退出 0。无测试文件的包只计编译。
- 同一范围 `go vet`：退出 0。
- `.test-artifacts/network-fabric-p0-20261130/probe-final.log`：退出 0，17 个 PASS；实际 SQLite + AIH HTTP Handler 传输 17 MiB、9 chunks、4 lanes；备用 HTTP 地址 0 请求。首次签名探针误将本地化错误文本当错误码，改为读取结构化 Code 后重新执行成功。
- `.test-artifacts/network-fabric-p0-20261130/plugin-observation.log`：真实只读状态，3 个 Python 源码语法通过；无关实际进程 PID 拒绝。未使用生产凭据进行写入，不修改系统网络。
- 复核：当前任务无独立 reviewer 工具可用；按 AGENTS.md 走 self_review / plan_check，逐路径核对 diff、依赖、实际探针及未完成门禁。记录此降级，仅提交本任务独立源码/文档，不发布或启用生产制品，不改变其他会话修改。
- 迁移提醒：旧 Clipboard transferEndpoints 保留但不使用；旧非 loopback 明文 profile 须迁移到 TLS 或明确本机转发；已有运行网络插件不自动停用。现有生产签名记录不等于恢复时实时重验信任。


## 2026-11-30：WireGuard 安装与签名复验补充
- 使用改进后的插件 JSON-RPC install 完成 macOS 真实安装：wireguard-tools 1.0.20260223、wireguard-go 0.0.20250522，wg 与 wg-quick 均存在。再次通过 AIH 正式插件调用 install 返回 ok=true/changed=false。
- 发现旧 0.1.0 实例仍启用；已使用现有受信任发布者签发 0.1.3、源目录试加载通过、正式安装并将同一实例升级（revision 166）。保留旧制品，没有创建隧道、配置私钥、改变路由或启动 VPN。
- 插件源码提交 0c834a6，修复依赖检测、Homebrew 路径、Darwin wg-quick 到实际 utunN 的映射、近期握手证据、配置换行注入、SSH host key 与本地中继目标约束。Linux 包管理器识别但不自动提权；未验 Windows。
- 本轮制品 SHA256：e601d1e05cafb43a369576bc55ff82f293cafb42be6d24fb5759f429d2e42962；正式安装验证 signed。CLI validate 对 .aih-plugin 文件目前失败（源目录 validate --load 通过，正式 install --require-signed 通过）；这是 CLI 易用性遗留问题，不能把失败冒充通过。
- 新增 VerifyInstalledNetworkArtifact：显式启用前检查当前发布信任、归档摘要、已登记清单及全部解包文件内容，拒绝额外文件/符号链接。真实已安装制品只读检查通过；隔离制品被篡改一字节后拒绝。证据 .test-artifacts/network-fabric-p0-20261130/verify-installed.log。go test/go vet 聚焦通过。仅显式启用路径；恢复时逐插件隔离、信任撤销传播及 TOCTOU/OS 沙箱仍未完成。
- Mac 远程工具禁止管理员命令；未执行真实特权 up/down，未建立第二端节点或完成握手。Tailscale 0.3.1 活跃实例仍为 unsigned，Cloudflared 0.1.5 为 signed；两者修复源码已有提交，新制品发布操作被安全检查阻止，未绕过限制。保留当前实例，不自动停用。
- 复核：本轮无独立 reviewer，仅 self-review；不推送、不重启服务器。P0 未关闭，P1 暂未实施。


## 2026-11-30：恢复验签补充
- 恢复及候选代次构建统一校验网络制品；失效实例从加载候选隔离，不改写持久化 enabled 意图，审计 network-plugin-quarantined，Doctor 报告失败原因；显式启用失败返回错误。若其他插件依赖被隔离实例，仍需验证依赖计划能否运行。
- 真实 Mac 注册表只读探针：隔离 network.tailscale 0.3.1、network.socks-http-bridge 1.1.1（均 unsigned）；WireGuard 0.1.3、Cloudflared 0.1.5 签名和解包校验通过。旧 Cloudflared 登记遗漏默认 kind，使用同一 ValidateManifest 规范化后通过，未跳过内容比较。
- 证据 .test-artifacts/network-fabric-continue-20261130/restore.log；pluginartifact/pluginhost go test、go vet 通过。未启动新版宿主，未变更生产注册表；先迁移 unsigned 实例再部署。上次制品签名发布受安全限制，未重复尝试；管理员命令仍未获授权，未执行真实 WireGuard up/down。
- self_review / plan_check：核对 diff、实际注册表结果和依赖边界；无独立 reviewer。现有运行代次信任撤销的即时传播、其他旧宿主入口、TOCTOU 及跨设备测试仍开放。只做 scoped commit，不发布生产。


## 2026-11-30：P1 基础与 WSS 回归
- P1 identity/trust/mTLS 基线 e66250de；真实本地双节点 TCP、SQLite、双向 TLS 1.3、14 项 PASS，路径适配及 P0 Authorize 准入又验证 7 项，均以 race detector 再运行通过。P0 B02 的本机身份/握手/撤销部分实现，生产生命周期、Windows 与跨节点撤销未验。
- WSS 本机真实服务使用隔离临时 SQLite、实际 Server Handler/Hub/Connector 与 TLS 校验证书的专用 transport，HTTPS enrollment、WSS enrollment/attach、RemoteFS 读取真实文件、会话 token 重连均成功。没有改系统证书信任、生产 profile 或实际远程工作区。证据 .test-artifacts/network-fabric-continue-20261130/wss.log。不能据此宣告 Windows/AWS 跨设备通过。
- 本轮仍未发布/替换 Tailscale 和 Cloudflared 新制品、未执行管理员命令或修改 VPN 路由，保留现有网络进程。


## 2026-11-30：持久化、SSH 及双进程验收入口
- P1 私有身份库独占所有权、pending/confirm 明确配对、路径持久化和重启恢复：12 项真实探针 PASS（ca428256），race detector 通过；Windows 仍未支持。
- P2 SSH forward adapter 复用现有 SSH 客户端、每 hop 严格 known_hosts；真实隔离 SSH server + direct-tcpip + mTLS，4 项 PASS（654eba41），race detector 通过；生产 resolver 与多跳跨机验收开放。
- 新增 aih network 实验性 CLI，完整 cmd/aih build 成功；独立两个 CLI 进程真实 TCP + TLS challenge probe，10 项 PASS；仅临时 identity、受限前台 listener，未部署或开放生产服务。证据 .test-artifacts/network-fabric-next-20261130/{persistence,ssh,cli,build}.log。
- P0 外部阻塞仍开放：管理员 WireGuard up/down、真实第二端设备、Tailscale/Cloudflared/SOCKS Bridge 签名迁移、生产宿主部署。没有再次尝试被安全检查拒绝的签名操作，没有绕过管理员命令限制。无独立 reviewer，仅 self-review/plan-check；其他 Agent 工作区保留。


## 2026-11-30：Windows 存储与安全回退
- Windows 用户级 DPAPI、NTFS ACL 验证及 LockFileEx 源码提交 861b17d2；amd64/arm64 相关 Go 包交叉编译通过，Mac 真实配对/持久化回归 12 项 PASS（persistence.log，race）；无 Windows 真机，不宣称 DPAPI/ACL/锁通过实机验收。
- Manager pending 32/active 256 资源门禁及关闭握手等待、显式路径健康排序和 TCP 建连失败回退实现。11 项真实连接/压力探针 PASS（selection.log，race）；真实 SSH 回归 4 项 PASS；新 CLI 全量构建与双进程 probe-any 4 项 PASS（cli-failover.log）；聚焦 go test（无测试文件的包只计编译）/go vet 通过。日志 .test-artifacts/network-fabric-stage3-20261130/。
- P0 未签名迁移、管理员 WireGuard up/down、跨设备与新版宿主部署仍开放。Mac 当前唯一在线设备；未绕过签名或管理员操作限制。P1 正式 Server 生命周期、WebUI、Windows 真机；P2 现有 overlay adapters；P3–P6 仍有门禁。无独立 reviewer，仅 self-review/plan-check；保留其他 Agent 变更，不 push、不部署。


## 2026-11-30：Overlay 与持续健康探测
- 1ea1df65：Tailscale nc 指定 daemon/peer 及 WireGuard 真实接口绑定、AllowedIPs 和握手检查；显式 CLI。主 Tailscale daemon Running/1 online peer，第二 socket 查询 timeout，WireGuard 无活跃接口；真实负向 6 项 PASS（overlay-check.log，race）；Mac/相关 Linux/Windows amd64 包编译、Go Vet 通过。不声称正向 overlay 传输、Direct/DERP 或 native UDP 验收。
- WatchProbes / probe-watch：真实独立 CLI 两周期、活/死路径、频率/未知路径拒绝、撤销及清理 6 项 PASS（watch.log）。完整 CLI build、相关包编译、Go Vet 通过。证据 .test-artifacts/network-fabric-overlay-20261130/。
- 仅 Mac 在线，仍需真实第二台设备与管理员 WG 操作；未迁移未签名制品，不部署或重启生产、不改路由、不 push。无独立 reviewer，self-review/plan-check；不覆盖其他 Agent。


- LAN adapter / probe-lan：Mac en1 /24 实际私有地址监听与接口绑定 TCP + mTLS challenge 成功，另有三项拒绝检查，共 4 PASS（lan-check.log，race）。短时隔离 listener 已关闭；无系统网络配置变更。LAN 自动发现及两台物理设备验收仍开放。完整 CLI build、Go Vet 通过，self-review/plan-check，不部署或 push。


## 2026-11-30：Server 生命周期与管理 API
实际 AIH Server opt-in 接入，默认关闭。两个隔离 Server 真机本地运行完成 12 项 PASS，证据 .test-artifacts/network-fabric-server-20261130/server-probe.log；完整 aih-server/aih build、宿主及相关包 go vet 通过。初次 vet 报既有 clipboard prune if true 控制流告警，改为等价块后复查通过。仅 loopback probe/private TCP 管理范围，不声称 Overlay/业务层生产或远端验收；未修改生产配置、未部署、不 push。独立 reviewer 不可用，采用 scoped self-review/plan-check。


- WebUI FabricTopologyPanel 接入现有网络连接器页面：真实 Chrome 渲染实际组件 + 真实 Server API，6 PASS（ui-browser.log；截图 fabric-topology-browser.png），组件 bundle 和 scoped ESLint 通过；全项目 tsc exit 2（其他模块诊断，无本轮组件诊断），未进行完整生产 WebUI build。保留 peer 工作区、未部署、未推送，独立 reviewer 不可用，self-review/plan-check。

2026-11-30：活动插件目录与显式 Overlay probe 管理 API，实际空根 AIH Server 6 PASS、build/vet PASS，证据 .test-artifacts/network-fabric-discovery-20261130/connectors.log。未签名迁移、实际活动实例正向与生产部署未完成；self-review/plan-check，不 push。

2026-11-30：真实 en1 IPv4 签名 multicast 发现、手工授权候选后 mTLS probe 7 PASS；首次收包失败已记录，FlagInterface + FlagDst 修正后复验通过。证据 .test-artifacts/network-fabric-discovery-20261130/{discovery,discovery-retry,multicast-diagnostic}.log；不宣称跨设备、自动信任或 P2P；临时公告/监听均退出，无生产更改。self-review/plan-check。

2026-11-30：Clipboard 首批真实业务迁移（显式单条文本、独立 scope 与 listener），3 个实际 AIH Server、真实 mTLS receipt 与既有 history ingest/去重 10 PASS；证据 .test-artifacts/network-fabric-discovery-20261130/clipboard.log；build/vet PASS。仅合成文本、loopback，无真实剪贴板/生产变更。现有 legacy history API/同步不变，不宣称完整业务迁移或数据隔离。独立 reviewer 不可用，self-review/plan-check；未部署、未推送。

2026-11-30：Server LAN discovery opt-in、scan-only、签名公告、显式信任及真实 LAN probe 8 PASS；证据 .test-artifacts/network-fabric-server-next-20261130/server-lan.log，build/vet PASS。self-review/plan-check（无独立 reviewer）；未部署/推送。

2026-11-30：Server Health Manager 独立周期探针、活/死路径、撤销清理及关闭 8 PASS；证据 .test-artifacts/network-fabric-server-next-20261130/server-health.log，build/vet PASS。无独立 reviewer，self-review/plan-check；未部署/推送。

2026-11-30：Fabric WebUI 操作闭环与 Clipboard 目标绑定，实际 Chrome+两个隔离 Server 9 UI PASS+1 目标错误拒绝，最终 exit 0；证据 .test-artifacts/network-fabric-server-next-20261130/ui-browser-destination-bound.log 与 fabric-topology-browser.png；初次 cleanup/二次 UI 等待失败日志保留。组件 lint/bundle、Go build/vet PASS，全局 tsc 既有诊断未清理。无独立 reviewer，self-review/plan-check；不部署、不推送。

2026-11-30：P3 自主 relay 协调与端到端 Fabric mTLS 实际三进程 9 PASS，证据 .test-artifacts/network-p2p-20261130/relay-probe.log；CLI build/vet PASS，peer-relay 非 direct-p2p。无生产部署、无跨设备验收。

2026-11-30：quic-go v0.66.0 真实 UDP/QUIC endpoint + inner mTLS 8 PASS，首次白名单失败已修复，证据 .test-artifacts/network-p2p-20261130/quic-probe-retry.log；完整 CLI/Server build 与 scoped vet PASS。依赖升级需全仓回归；无公网/跨设备或直连判定。self-review/plan-check，未部署/推送。

2026-11-30：自主 rendezvous 真实 Mac 三进程 9 PASS（rendezvous-probe.log），Relay/QUIC 回归 9+8 PASS，完整 CLI/Server build 和 scoped vet PASS。证据 .test-artifacts/network-p2p-20261130/；非标准 STUN，未完成公网 NAT 验收。原会话 TypeScript 修复已通过 aih claude --resume 派发，独立全量 tsc 复验仍 24 诊断，待原 owner 提交/验证；无独立 reviewer，self-review/plan-check；未部署/推送。

2026-11-30：P2P Server 与安全回退 13 PASS，证据 .test-artifacts/network-p2p-server-20261130/server-p2p-retry.log；首次 timeout 分类失败修复。build/vet PASS，未部署/推送。

2026-11-30：常驻 Relay 接收 12 PASS、build/vet PASS；证据 .test-artifacts/network-p2p-server-20261130/server-receiver.log。三次实际接收及 idle 续约，禁止不明确错误自动重试；未部署/推送。

2026-11-30：Mac darwin/arm64 与 AWS Linux aarch64 实际跨主机 Relay 验收。证据 .test-artifacts/network-p2p-cross-20261130/cross-retry.log：Linux ARM64 二进制 SHA256 一致、三独立身份、Mac 经既有 SSH local forward 到 AWS loopback coordinator 并由 AWS 独立节点接收、真实内层 mTLS challenge（连接及探针总耗时 2110ms，非 RTT）、临时远端目录清理，exit 0。首次 /tmp 配额及 SQLite I/O 失败（cross.log），移至隔离用户目录后通过。AWS 临时 UDP QUIC 公网端口探测未成功（具体原因未定位）；没有改安全组、生产监听、现有 SSH 配置或其他服务，不宣称公网直连或 NAT 穿透。Windows 尚未验收。

2026-11-30：Clipboard relay-text 业务，本机 8 PASS、Mac/AWS 跨设备 7 PASS（既有 SSH forward、内层 mTLS、合成文本真实入库及去重、隔离清理）。证据 .test-artifacts/network-business-20261130/{clipboard-relay,clipboard-cross}.log；Mac/Linux ARM64 build/vet PASS，未生产部署/推送。

2026-11-30：Clipboard 专用 QUIC UDP 文本 8 PASS、Relay 回归 8 PASS，证据 .test-artifacts/network-business-20261130/{clipboard-quic,clipboard-relay-regression}.log；build/vet PASS。未公网或生产部署/推送。

2026-11-30：Clipboard TCP/QUIC parallel bulk 文件+PNG、真实 UDP blackhole 中断后显式缺块续传、文本优先门控，最终17 PASS；初始与回归各11 PASS。证据 .test-artifacts/network-bulk-20261130/{bulk,bulk-resume-regression,bulk-resume}.log，build/vet PASS。12MiB+17文件25块TCP13/QUIC12，8MiB+9中断续传复用9/17、发送4194304 payload bytes；物化SHA256一致。同物理Mac，不宣称独立物理链路、持久续传或公网。self-review/plan-check，未部署/推送。

2026-11-30：持久化 Clipboard bulk SQLite 分块及回执，正常停止重启23 PASS，SIGKILL 隔离 Server 重启23 PASS；17块复用9、补发4194304字节、SHA256一致。证据 .test-artifacts/network-bulk-persistent-20261130/{restart,crash}.log，完整 Server build/vet PASS。15分钟窗口，32MiB限制，磁盘明文依赖私有目录权限，无断电/公网/生产部署或推送。

2026-11-30：发送端磁盘流式快照，真实32MiB边界65块（TCP33/QUIC32），多文件内容/名称与 SHA256 校验、SIGKILL重启续传及优先级回归25 PASS；证据 .test-artifacts/network-bulk-persistent-20261130/stream.log，build/vet PASS。未扩大32MiB边界或改变接收最终内存重组；未生产部署/推送。

2026-11-30：接收端磁盘流式物化，最终29 PASS（stream-in-final.log），前序25 PASS；冲突测试业务29项通过但Provider子进程导致临时清理失败，隔离进程组复验exit0。证据 .test-artifacts/network-bulk-stream-in-20261130/，build/vet PASS；32MiB仍保留，未生产部署/推送。

2026-11-30：显式128MiB扩容，随机文件257块TCP129/QUIC128、SHA256一致，默认32MiB、超限拒绝、DB配额降级拒绝及恢复配置实测通过；证据 .test-artifacts/network-bulk-capacity-20261130/{capacity,default,downgrade}.log，build/vet PASS。未生产部署/推送。

2026-11-30：adaptive bulk 14 PASS，真实延迟TCP与QUIC，33块分配1/32，SHA256一致，原固定模式与失败终止回归；证据 .test-artifacts/network-bulk-adaptive-20261130/adaptive.log，build/vet PASS，未部署/推送。

2026-11-30：adaptive-failover 真实11 PASS，UDP blackhole/TCP refused 各恢复17块、重分配1块，SHA256一致；双失败/ALPN/错误peer/撤销终止；原 adaptive 回归14 PASS。证据 .test-artifacts/network-bulk-failover-20261130/{failover,adaptive-regression}.log，build/vet PASS；同Mac，未部署/推送。

2026-11-30：bulk长任务16 PASS，实际28MiB延迟TCP 62.65s、SHA256一致、取消/关闭/重启后显式续传；证据 .test-artifacts/network-bulk-jobs-20261130/jobs.log，build/vet PASS，未部署/推送。

2026-11-30：bulk磁盘余量检查11 PASS，128MiB回归31 PASS；证据 .test-artifacts/network-bulk-space-20261130/{space,capacity-regression}.log，build/vet PASS，Linux ARM64/Windows AMD64 diskspace cross-build PASS；仅Mac实测，非磁盘预留或ENOSPC验收，未部署/推送。

2026-11-30：真实1GiB随机非稀疏文件，adaptive-failover TCP1516/QUIC533、2049块、16.55秒、SHA256一致、重发零载荷，15 PASS；128MiB回归31 PASS。证据 .test-artifacts/network-bulk-gib-20261130/{gib-adaptive,capacity-regression}.log；fixed首次watcher变量问题修复，后续QUIC拨号不稳定见gib-retry.log与gib-diagnostic-3.log，根因未定位；同Mac、未部署/推送，90秒最终确认边界未压力验收。

2026-11-30：quic-mux任务级连接复用，固定1GiB两轮17+17 PASS（TCP1025/QUIC1024，1外层QUIC连接，1024独立stream，SHA256一致，最终23.104s）；旧128MiB回归31 PASS、旧/新故障切换各11 PASS。证据 .test-artifacts/network-bulk-mux-20261130/{mux-gib,mux-gib-final,legacy-regression,failover-regression,mux-failover}.log。完整Server build/vet PASS。同Mac、非WAN性能、原QUIC拨号失败根因未定位，未生产部署/推送。

2026-11-30：bulk Relay 单路径及Relay+QUIC-MUX混合真实11 PASS，3MiB+17字节7块、SHA256一致、零载荷重发；文本Relay回归8 PASS，Mac build/vet、Linux ARM64 Server cross-build PASS。证据 .test-artifacts/network-bulk-relay-20261130/{relay,text-regression}.log。未生产部署/推送。

2026-11-30：Mac darwin/arm64 → AWS Linux ARM64 真实跨主机 clipboard-bulk Relay，既有严格 host-key SSH local forward 承载，三独立Server身份，2MiB+17随机文件5块，14.843秒完整回执、AWS实际物化文件SHA256与Mac一致；新任务重发10.843秒、5块回执复用零文件载荷；协调器无业务scope、远端receiver停止、隔离AWS目录清理，共9 PASS，exit0。证据 .test-artifacts/network-bulk-relay-20261130/cross.log。未更改生产或安全组，无原生公网UDP或GB跨主机验证。

2026-11-30：Relay Session 同Mac四Server真实32MiB 65块/1会话、0.552秒、SHA256一致、零载荷重发及混合33/32，11 PASS；旧bulk11、文本8 PASS。证据 .test-artifacts/network-bulk-relay-session-20261130/{session,legacy,text-regression}.log；Mac build/vet、Linux ARM64 Server cross-build PASS。未生产部署/推送。

2026-11-30：Mac ARM64 → AWS Linux ARM64，严格host-key SSH local forward承载 Relay Session，三独立Server身份。2MiB+17随机文件5块/1会话，7.250秒完整回执，AWS实际文件SHA256一致；重发5块回执复用零文件载荷，3.591秒；协调器无业务scope、receiver停止、隔离AWS目录清理，共9 PASS，exit0。旧逐块Relay同大小独立运行14.843秒/重发10.843秒，非控制变量benchmark。证据 .test-artifacts/network-bulk-relay-session-20261130/cross.log。未公网直连/GB跨主机验收，未生产部署/推送。

2026-11-30：TCP Session 真实活跃取消/续传/撤销15 PASS，128MiB TCP Session129/QUIC-MUX128（各1连接）2.952秒、SHA256一致及完整回归32 PASS，证据 .test-artifacts/network-bulk-tcp-session-20261130/{active,capacity}.log。build/vet PASS，同Mac，未部署/推送。

2026-11-30：TCP Session+QUIC-MUX 固定1GiB真实18 PASS，TCP1025/QUIC1024、各1连接、20.873秒、SHA256一致、零载荷重发。AWS 16MiB+17字节33块/1 Relay Session 25.342秒、实际SHA256一致，重发12.074秒零载荷；后续活跃源撤销HTTP超时，完整脚本exit1且隔离目录清理完成。定位嵌套Channel锁重入并修复，本机协调器撤销9 PASS、Relay11/TCP15回归，build/vet及Linux ARM64 cross-build PASS。证据 .test-artifacts/network-bulk-tcp-session-20261130/；AWS复验另记，未部署/推送。

2026-11-30：嵌套Channel锁修复后AWS复验 cross16-retry.log，ARM64二进制SHA256验证通过，但SSH管理端口转发未就绪（forward not ready），未进入业务/撤销阶段；隔离AWS临时目录清理完成，exit1。仍需跨主机活跃撤销复验。Mac只读检查 tailscaled Running/1 online peer，wg show interfaces 0，未改变VPN/路由。

2026-11-30：跨任务 quic-mux-shared 真实15 PASS，两不同8MiB+17文件先1新后0新/1复用、同步重发0新/1复用零载荷，哈希一致，20秒空闲/路径删除/远端信任撤销自动回收，旧128MiB回归32 PASS。证据 .test-artifacts/network-bulk-shared-20261130/{shared-retry,legacy}.log；首次shared.log脚本缩进失败后修正。build/vet PASS，同Mac，未部署/推送。

2026-11-30：WebUI QUIC共享连接池只读快照面板，显示实际空闲数/容量、命中/未命中、LRU淘汰/失效回收、可选逐路径详情及快照时间；旧Server未知字段不显示虚假零值，沿用本机管理权限及远端profile切换清空。真实Chrome单Server空池页面7 PASS、旧Server兼容页面7 PASS，均exit0；组件bundle PASS；全仓tsc exit2（已有其他模块诊断，本次组件无诊断）。证据 .test-artifacts/network-pool-ui-20261130/{browser,legacy-browser,bundle,typecheck}.log 与页面截图。未验证有连接的逐路径列表或LRU行为；上轮LRU真实验收调用被拦截，后端quic_bulk_cache.go保留未提交，未再次执行该操作。本次UI独立兼容旧Server；self-review，无独立reviewer，未部署/推送。

2026-11-30：WebUI Session 文件传输任务列表，显式读取真实 clipboard-bulk-jobs，显示确认进度、状态、目标、会话统计、取消请求与最终回执语义，保留本机管理scope、请求身份复核及profile变更清空。真实Chrome单Server页面与旧连接池兼容共10 PASS，exit0；组件bundle PASS；全仓tsc exit2（其他模块23条诊断，本次组件无诊断）。仅验收空任务列表/刷新/无取消按钮/无新建任务/远端scope切换及既有连接池回归，未实测非空活跃任务进度或取消按钮的端到端行为。证据 .test-artifacts/network-session-ui-20261130/{browser,bundle,typecheck}.log 和 session-browser.png。多节点LRU后端仍保留未提交，未重试此前受阻的操作。self-review，无独立reviewer，未部署/推送。

2026-11-30：WebUI 文件任务自适应轮询，首读/活跃2秒/空闲10秒/失败30秒/请求25秒超时，串行查询、可关闭、后台及取消确认期间暂停定时请求、切换profile中止并清空。Chrome真实隔离单Server 14 PASS，exit0，实际Network请求记录验证首读/空闲约10秒/关闭无请求/手动刷新/重新开启/无变更请求/远端切换停止；首轮验收脚本选择器引号错误导致超时，修正后通过。组件bundle PASS，全仓tsc exit2（其他模块23条诊断，本次组件无诊断）。活跃2秒/隐藏页/失败退避/取消确认暂停尚未真实端到端验收。证据 .test-artifacts/network-session-poll-20261130/{browser,browser-final,bundle,typecheck-final}.log。多节点LRU后端仍保留未提交，未部署/推送。

2026-11-30：GET /v1/management/network-fabric/sessions（原本机bearer权限）提供Manager被动认证Channel诊断：注册/ready/握手数量及上限，进程内ID、peer/scope/epoch/方向/ready时间、成功内层TLS读写字节及最近活动。ready仅在认证交换及deadline恢复完成后发布，detach后移除；计数为独立原子采样，嵌套Relay及QUIC stream可能独立计数，不是物理连接数、业务有效载荷或实时可达性，不注入心跳、不自动拨号、不输出原始地址或payload。真实慢速TCP Session双Server专项及回归22 PASS，exit0：权限、空状态、双端真实认证行、读写计数和活动时间、稳定ID、取消/撤销回收、恢复及退出。Server build/scoped vet PASS。证据 .test-artifacts/network-session-state-20261130/active-session.log；构建工作树仍含上轮未提交LRU文件，本次验收走TCP Session/原quic-mux，不验收LRU。未验证独立干净树、QUIC/Relay统计专项或跨主机，未实现主动heartbeat、未部署/推送。自审，无独立reviewer。

2026-11-30：Session Dashboard合并已有认证Channel诊断与独立显式TCP Probe watch历史采样；GET sessions增加watches，不引入新业务流心跳或主动拨号，沿用本机管理权限及watch快照的授权/60秒有效期检查。WebUI按需手动刷新、响应Node ID复核、切换profile中止清空、旧接口缺字段显示未知，不合成在线状态。真实双Server定时认证探测与合并API回归12 PASS（成功/不可达、撤销清除历史、停止及退出）；新版Chrome空状态8 PASS、旧sessions无watches版8 PASS，最终均exit0。首轮health.log业务断言12 PASS但隔离临时目录清理失败exit1，修正隔离进程组清理后health-final.log通过；首次残留临时目录未额外删除。证据 .test-artifacts/network-session-dashboard-20261130/{health,health-final,browser,legacy-browser,bundle,typecheck}.log及截图。Server build/vet及组件bundle PASS，全仓tsc仍23条其他模块诊断、本次组件无诊断。非空通道及探测列表Chrome渲染、同一长连接Heartbeat、跨主机仍未验收。工作树含此前未提交LRU，未纳入本次提交或验收；无独立reviewer，self-review，未部署/推送。

2026-11-30：显式 tcp-session-heartbeat / relay-session-heartbeat 复用既有专用TCP session listener及relay session wire label、原bulk scope；新增op=2固定32随机字节挑战/精确回显，首次块前及后续距上次成功10秒或64确认块时在分块边界执行，5秒I/O截止。每边界最多一次、最多4096块及有界总操作数，仍15分钟会话。无并发心跳、无空闲后台探活、无自动重连/降级/重放；心跳失败是认证后终止错误，同步409 fabric_bulk_heartbeat_failed，长任务仍receipt_not_confirmed并含sessionHeartbeatFailures。sessionHeartbeats/sessionHeartbeatMs统计确认挑战数与逐次整毫秒累计耗时，不是物理链路RTT（亚毫秒可为0）。TCP Heartbeat+QUIC-MUX 128MiB真实33 PASS exit0（257块、TCP129块/1会话/3挑战、QUIC128 stream/1连接、5.238秒、SHA256一致、原续传与冲突等回归）；旧实际Server兼容8 PASS exit0（初始挑战拒绝、零确认块、错误分类、显式旧模式成功）。Relay 32MiB 65块/1会话/2挑战、0.491秒、SHA256一致及混合/回执/权限业务11 PASS，但进程组清理PermissionError、脚本exit1，不计完整通过；活跃TCP取消/恢复/撤销16 PASS、Server退出断言通过，但临时目录非空清理失败exit1，不计完整通过。未重试被拒绝的进程组操作，遗留测试资源未全部确认回收。证据 .test-artifacts/network-bulk-heartbeat-20261130/{tcp,relay,legacy-receiver,active-final}.log。完整Server build/scoped vet PASS；构建树含此前未提交LRU，未纳入提交或验收。10秒时间触发、静默链路超时、跨主机及QUIC业务内Heartbeat未单独验收；self-review，无独立reviewer，未部署/推送。

2026-12-01：QUIC shared借用前主动认证健康检查。新bulk mux health ALPN仅shared客户端与新版接收端协商，流类型字节区分业务/控制，控制流沿用独立内层mTLS、匹配外层peer/epoch、32随机字节精确回显、5秒截止，不进入文件接收器；检查失败关闭借用连接并终止任务，不重拨/重放。健康控制流占4096总stream预算且预留下一最大任务2049块+1控制流，业务muxStreams计数不含控制流。旧端初次ALPN协商仍可用原mux协议传输，但新版sender不缓存旧协议连接，旧task-local mux保持兼容。sessions.channels.quicReuseHealth暴露本进程confirmed/failed/legacyConnections/challengeMicros累计诊断，非在线证明；不启动空闲后台心跳、不延长20秒缓存寿命。真实同Mac双Server shared.log 18 PASS、legacy.log 9 PASS，均exit0：两个不同文件独立确认及SHA256，第二任务及同步零载荷重发各一次认证复用挑战，旧模式、到期/删除路径/撤销回收、旧实际receiver不缓存且下次新建连接、正常退出。Server build/scoped vet PASS。证据 .test-artifacts/network-quic-health-20261201/{shared,legacy}.log。未专项验证借用时静默网络导致挑战超时、恶意错误回显、活跃信任竞态、跨主机或真正后台idle heartbeat；工作树含其他会话TCP/Relay idle改动及此前未提交LRU，本次不修改/提交这些文件，未进行独立干净树构建，未部署/推送。自审，无独立reviewer。

2026-12-01：显式 health-preferred 文件调度，在原有完整批准的两条不同模式TCP/QUIC候选及固定目标epoch验证后，单次选择一个path，执行原fixed单lane；sync响应/async job含selection.pathId/reason，async保留requested schedule，result.schedule为实际fixed。无新拨号探测、任务内切换、自动重试或授权扩展，原三种模式不变。进程内最多64条60秒证据，绑定完整Candidate/目标epoch，成功任务的>=1MiB且无复用块的payload操作统计，或成功adaptive-failover中的typed unavailable；取消/通用失败/纯重发不作为速度记录。已知成功优先未知，未知优先已知拨号不可达，均成功比较单位payload累计操作ms（1ms下限），同分保持批准顺序。非链路RTT或吞吐保证。GET clipboard-bulk-path-health 本机管理接口过滤失效授权、路径及过期记录，path-remove清理记录并递增revision避免旧任务覆盖；Relay不参与本阶段。真实同Mac loopback双Server验收17项业务断言通过：初始无历史/管理权限、冷启动顺序、TCP慢速代理8MiB+17/17块累计13735ms、QUIC独立8MiB+17/17块189ms、异步实际优选QUIC/17块并SHA256一致、零payload不污染历史、真实拒绝TCP拨号后的failover证据及规避、删除/重加/撤销隔离、两Server退出断言。脚本随后临时目录Homebrew缓存非空导致exit1，不计完整验收，不重试此前受阻进程组清理；残留目录未确认回收。证据 .test-artifacts/network-bulk-health-scheduler-20261201/scheduler.log。Server build/scoped vet PASS。60秒真实到期、64条容量边界、并发变化竞态及跨主机仍待验收；工作树含其他会话TCP/Relay改动及此前未提交LRU，不纳入本次提交；未独立干净树build，无独立reviewer，未部署/推送。

2026-12-01：POST clipboard-bulk-weight-plan 只读建议接口，复用原bulk管理权限、完整候选/endpoint/目标epoch验证，限定两条不同TCP/QUIC路径，不接收发送确认、item或Relay coordinator，不发起拨号/文件任务。两路径样本同锁读取，近期明确不可达建议0权重（双不可达0/0），缺任一成功载荷样本默认50/50，两成功按已确认payload/累计操作ms比例计算10..90边界，计划有效期5秒且不超过样本有效期，advisoryOnly=true，不是授权token或实际分块比例。真实同Mac loopback双Server 16项断言通过exit0：权限/重复及发送参数拒绝、真实8MiB+17 TCP/QUIC各17块落盘SHA256，TCP累计15479ms/QUIC572ms、10/90建议、实测反序一致、未知50/50、真实拨号不可达0/100、无任务创建、删除重加/撤销隔离、Server退出。证据 .test-artifacts/network-bulk-weight-plan-20261201/plan.log；隔离运行目录按脚本输出有意保留，未尝试此前受阻进程组清理，非全部资源回收验收。Server build/scoped vet PASS。实际加权分块执行器尚未接入：fabric_bulk.go含其他会话Idle Heartbeat改动，本轮保持其原状；旧LRU未纳入。未独立干净树build、未测试双不可达/有效期真实到期/精确舍入边界/跨主机，无独立reviewer，self-review，未部署/推送。

2026-12-01：独立fabric_bulk_weighted.go封装实际载荷成本权重函数及最多20块窗口的纯索引分配器，使用整数累计舍入均匀分布，零权重不分配、两个正权重且窗口至少2块各至少1块；输入校验、索引溢出保护。已有只读weight-plan共享该函数并增加previewWindowChunks/previewIndices，双不可达无分配，仍advisoryOnly，不发文件。真实同Mac loopback双Server 18 PASS exit0：分别真实8MiB+17 TCP/QUIC各17块SHA256一致，累计14197/560ms，10/90建议对应TCP索引4、14和QUIC其余18块、50/50及0/100不重不漏、反序权重、权限/路径删除重加/撤销/无任务创建、Server退出。证据 .test-artifacts/network-weight-window-20261201/window.log；隔离运行目录有意保留，未执行此前受阻进程组清理。Build/scoped vet PASS。实际发送循环未接入，fabric_bulk.go及session文件含其他会话未提交Idle Heartbeat修改，未编辑或纳入本次提交；不宣称动态实时重分配、实际加权发送、短尾窗口或跨主机已验收。独立reviewer不可用，self-review，未部署/推送。

2026-12-01：独立worktree实现显式weighted实际执行器，限定两条TCP/QUIC已批准路径，首窗口50/50，每20块分配后双lane join，用该窗口确认payload/累计operationMs调整下一窗口权重10..90；任一lane零payload/复用或无样本保留当前权重。每lane一个在途块、两个复用缓冲、无任务内失败转移/重放，沿用原授权、gate、receipt及session finish；result.weightWindows仅记录完整窗口及实际归属数量。真实同Mac loopback双Server 28MiB+17随机文件57块，窗口20/20/17，权重50/50→10/90→10/90，实际TCP14/QUIC43，1 TCP session+1 QUIC外层连接、43 streams、SHA256一致；零payload重发57复用块保持50/50；fixed回归29/28且SHA一致，拒绝单路径、拒绝拨号终止无reassignment、Server退出，共14 PASS exit0。独立基线0bd603cd构建/vet PASS，未包含主树其他未提交Idle Heartbeat/LRU。证据 .test-artifacts/network-weight-executor-20261201/executor.log，隔离运行目录有意保留，未执行此前受阻进程组清理。窗口barrier可能等待慢路径、连接长时间无业务可能触发已有超时；不是拥塞控制、不保证性能提升。取消/撤销专项、跨主机及历史权重预热待验收。独立reviewer不可用，自审。主树共享发送文件仍有其他改动时保留临时分支待合入，不覆盖peer修改，未推送/部署。

2026-12-01：在已提交的Idle修复aceb556d与原weighted执行器65b10681的隔离合并树中，唯一冲突BulkResult保留WeightWindows及SessionIdleHeartbeats两字段；相对aceb556d仅原weighted四文件差异。独立build/vet PASS，真实组合回归38 PASS exit0（executor15、active-weighted14、idle-strict9），TCP使用idle-capable mode+QUIC实际28MiB 57块（TCP14/QUIC43、50/50→10/90→10/90、2边界心跳0失败），SHA一致、零payload/fixed/失败无重放、活跃取消/恢复/撤销及两端channel回收、严格10s代理下单路径优先级暂停6次idle挑战/8总/0失败17块SHA一致。证据 .test-artifacts/network-weight-integration-20261201/{executor,active-weighted,idle-strict}.log。未专项验证weighted窗口barrier本身空闲保活、跨主机或LRU；隔离目录保留，自审，未推送部署。


2026-12-01：多节点 QUIC idle LRU 实现 4a895502（容量2、逐条独立授权截止、借出前复核、控制流预算及逐路径诊断）。同Mac loopback四独立Server专项74 PASS exit0，7个不同文件实际落盘SHA256一致，2次LRU淘汰、2次失效回收、定向路径删除/远端撤销保留无关连接，四Server正常退出；双Server复用回归18 PASS exit0。继续使用相同实际aih-server制品进行三Server静默UDP丢包专项32 PASS exit0：A缓存命中后复用认证失败耗时5.021秒，零确认块、零业务载荷、零新建mux连接、未发布文件，health.failed及cache.hits各增1；B保留且继续认证复用，恢复代理后显式新A任务重新建连，4个实际文件SHA256一致，三Server正常退出。制品SHA256 93ee3eddfb0928c4eba9ec2a38b59a56e0fb184555014ca2ce0f10aeb2a30e32。证据 .test-artifacts/network-lru-review-20261201/{shared.log,lru-final.log,reuse-fault.log}。Claude #25实现探针，ChatGPT独立审查并修正包身份摘要/HTTP 201/代理端点断言，直接复验；本轮仅补验收证据，不修改产品源码。故障脚本未测试活跃业务stream取消、授权存储故障注入、10分钟上限或跨物理设备原生UDP；同Mac真实传输，不宣称跨机或生产验收，隔离证据目录保留，未部署/推送。


2026-12-01：原生跨主机 TCP/QUIC 路径专项诊断（基线888c6600）。Mac ARM64及Linux ARM64完整aih CLI构建、networkfabric/networktransport vet通过，远端Linux制品SHA256一致（02fe1d46b759e159564e74cfaecc5fab27901eb53e4f0b8a381e4f7f78e1c953）。通过既有严格host-key SSH准备隔离AWS目录，三独立身份仅授予fabric-probe；真实AWS私网接口上依次启动TCP/QUIC临时认证监听，AWS独立控制节点两种协议均认证成功（各20ms连接及探测耗时，非RTT）；Mac向对应AWS公网端点进行原生TCP/UDP探测均返回network_transport_unavailable，未使用业务转发或Relay。两个35秒远端监听wrapper均exit124，完整专项exit2（直连未通过）。AWS无Tailscale接口，Mac默认Tailscale socket连接失败；具体网络不可达原因未确定。现有bulkCandidate仅允许私有IPv4/loopback，保留安全门禁，不宣称公网文件传输或独立物理双链路验收。Claude #25生成探针，ChatGPT review修正TCP注册命令、同一身份库串行监听及两协议对照/退出码。证据 .test-artifacts/network-native-cross-20261201/native.log；隔离证据保留，不修改安全组/防火墙/路由、生产配置或其他并行代码，不部署不推送。

2026-12-01：weighted + quic-mux-shared 联合真实同Mac双Server专项21 PASS exit0，76.48秒；同LRU已验收制品（SHA256 93ee3eddfb0928c4eba9ec2a38b59a56e0fb184555014ca2ce0f10aeb2a30e32）。两不同28MiB+17文件各57块，窗口20/20/17、权重50/50→10/90→10/90，TCP14/QUIC43，首任务1新建、次任务0新建1复用，SHA256一致；同步零载荷57块已有收据且0新建1复用、50/50权重；fixed回归TCP29/QUIC28且0新建1复用、SHA256一致；失败无发布/自动重分配，显式新任务重新建连并完成SHA256，双Server正常退出。Claude #25生成探针，ChatGPT修正API字段/缩进并独立验收。证据 .test-artifacts/network-weight-shared-20261201/weighted-shared.log；未覆盖shared模式长时间任务内认证保活，未宣称跨主机或生产验收。仅记录验收，不部署不推送。

2026-12-01：quic-mux-shared 协商新增独立 shared-idle/1 ALPN（仍可协商既有health/legacy），分离复用认证tag1及任务内idle tag2；接收端拒绝首业务前控制、每两个业务流间最多一次复用挑战、idle最短8秒间隔及192次连接生命周期上限；发送端96次任务上限、借出重置任务计数不重置生命周期，缓存统一预留2049业务+96 idle+1 reuse流ID，旧协议预算不变，gate及weighted barrier接入任务内认证保活。Claude #25两轮实现6文件，ChatGPT独立源码Review、Build/vet/gofmt检查及真实传输验收。制品SHA256 d947feb0fcfad868f46304bbd62c4c5fa8e49b479587a2b9207fc1888cdd5ea4；同Mac实际隔离Server六组共286 PASS exit0：weighted 20（两28MiB+17文件各57块、TCP14/QUIC43、50/50→10/90→10/90、各1次idle认证、次任务0新建1复用，零载荷57块复用）；gate 12（暂停>30秒确认块不推进、4次idle认证0失败、17块恢复SHA256一致、随后新8MiB文件0新建1复用并独立复用计数+1）；LRU 74；UDP静默丢包32；新→旧及旧→新各74（旧制品为4a895502已验收health版本，SHA256 93ee3eddfb0928c4eba9ec2a38b59a56e0fb184555014ca2ce0f10aeb2a30e32）。证据 .test-artifacts/network-combined-20261201/{weighted-combined,gate-combined,lru,reuse-fault,new-to-old,old-to-new}.log。未覆盖极限stream/idle预算耗尽、旧legacy端点专项及旧health端点长暂停、组合协议活跃取消/撤销或跨物理主机；不宣称生产验收，未部署或推送。

2026-12-01：组合协议活跃取消/远端撤销真实专项，基线696ceae1，同已验收Server制品SHA256 d947feb0fcfad868f46304bbd62c4c5fa8e49b479587a2b9207fc1888cdd5ea4。同Mac三独立Server，A经隔离loopback限速UDP代理、B直连；两个独立4MiB文件在1/9确认块且发送端存在活跃clipboard-bulk通道时分别主动cancel及远端epoch3 revoke，终态cancelled/failed，实际0.108s/0.230s，确认块均停在1/9、0新建1复用、2已打开业务流、0重分配；2.5秒观察窗口无额外job、无发布、无最终落盘文件、状态/进度/finishedAt不变、两端业务通道释放。A故障连接不缓存，B保留且实际继续复用；取消后显式新A任务新建连接成功。5个成功文件SHA256一致、所有候选文件不同、三Server正常退出，55 PASS exit0，13.43秒。Claude #25实现探针，ChatGPT独立Review修正jobs接口及重分配/通道断言后实际运行。证据 .test-artifacts/network-combined-20261201/active-cancel-revoke.log 与 active-cancel-revoke-evidence-20261130T195557Z/。本次未发现需改产品源码的问题；单活跃发送槽位在终态后可重新使用，不宣称多并发发送、最后收据竞态、长期资源压力或极限预算已覆盖。未部署/推送。

2026-12-01：组合协议Stream预算轮换真实专项，基线05693cff，同696ceae1已验收Server制品SHA256 d947feb0fcfad868f46304bbd62c4c5fa8e49b479587a2b9207fc1888cdd5ea4。同Mac双独立Server loopback真实31MiB+17随机文件63业务流，30次明确确认的同文件重复发送各63收据业务流+1复用认证流、零文件载荷/重分配/新建连接，逐次校验streamsUsed；第29次后1919仍缓存，第30次完成后1983>1950预算主动退休（不是LRU eviction或invalidations），无提前淘汰或过期，30次复用挑战独立确认。后续两个不同4KiB文件首个新建连接、次个复用，新连接累计3流；三个不同文件实际落盘SHA256一致，33个任务均成功，双方注册业务通道及待握手归零，双Server正常退出。209 PASS exit0，运行21.37秒。Claude #25生成探针，ChatGPT独立Review纠正退休发生于跨阈值任务完成后、非LRU淘汰的断言并补充认证/通道计数，实际执行；证据 .test-artifacts/network-combined-20261201/stream-rotation.log 与 stream-rotation-evidence-20261130T200224Z/。未修改产品源码或生产预算；尚未覆盖精确1950边界、4096绝对耗尽、idle生命周期预算、10分钟年龄轮换或长时间RSS/FD压力（删除了不准确的可选lsof计数），未宣称跨主机/生产验收，未部署/推送。

2026-12-01：组合协议连续任务/资源稳定性短时压力专项，基线fb5d0c26c，同696ceae1已验收Server制品SHA256 d947feb0fcfad868f46304bbd62c4c5fa8e49b479587a2b9207fc1888cdd5ea4。同Mac双独立Server、一个31MiB+17随机文件63业务流，初次真实载荷后155次明确确认重复任务均零文件载荷/重分配，156任务成功，5次预算退休发生在重复任务30/61/92/123/154，均由下一任务重新建连（63业务流、无复用认证流），150次复用认证确认/0失败，最终空闲缓存过期归零并增加1次invalidations，文件SHA256保持一致，21次采样均为最近至多32条精确任务ID、全部已完成、双端注册通道及待握手归零。1443 PASS exit0，总进程68.05秒、传输/采样/空闲过期66.259秒；ps RSS KiB及lsof -nP -a -p PID -F f仅数字FD记录，所有采样均成功。发送端RSS初始/峰值/最终97.97/108.12/108.12MiB，FD 51/59/55；接收端RSS135.34/135.34/106.77MiB，FD57/64/62；5次退休FD分别52/52/57/57/57与61/59/64/64/64，后3次趋稳，但相对热身基线最终仍+4/+5 FD，未定位FD类别，不能宣称无泄漏。磁盘最低4689.16MiB空闲，超过2GiB安全门槛。Claude #25生成探针，ChatGPT独立Review修正新连接流计数、超阈值缓存断言及精确最近32条任务历史，实际执行。证据 .test-artifacts/network-combined-20261201/resource-soak.log 和 resource-soak-evidence-20261130T221836Z-85804/{telemetry.jsonl,resource-soak.json}。双Server正常退出，不改产品源码/生产配置；非长时间或多发送端并发验收，下一阶段需FD类别差分和延长同负载采样。未部署/推送。

2026-12-01：组合协议FD类别差分专项，基线ccefeae0，同696ceae1已验收Server制品SHA256 d947feb0fcfad868f46304bbd62c4c5fa8e49b479587a2b9207fc1888cdd5ea4。同Mac双隔离Server复用resource-soak全部断言，156任务成功、155次重复零载荷、5次预算退休、150次认证成功0失败、最终缓存空闲过期归零并额外观察10秒，22次采样双端注册通道/待握手为0、SHA256一致、双Server退出0，1519 PASS exit0，82.13秒。Claude #25生成fd-diff.py，ChatGPT独立Review保留整数总数接口、同一lsof快照分类/唯一数字FD及TCP状态，实际执行。发送端FD热身48→过期54→10秒后54，接收端59→62→62；发送UDP热身1、五次退休及最终均0，接收UDP全程3个loopback监听；loopback TCP数量分别5/7始终基线=最终。最终差分发送SQLite+2（aih.db与-wal）、非loopback TCP+1、NPOLICY+1、CodeBuddy项目目录DIR+3、UDP-1；接收非loopback TCP+1、NPOLICY+1、CodeBuddy目录DIR+3、PIPE-2。其余类别基线=最终，PIPE暂增后回落。观察到全Server其他后台组件打开外部HTTPS及目录FD，未发起额外外部探测；具体组件归因仍需无bulk对照及后台组件配置审查，不能以本轮证明全进程长期无泄漏。无QUIC UDP随轮换累积证据；未修改产品源码、未关闭后台组件、未部署/推送。磁盘最低4158.07MiB，超过2GiB安全门槛，未清理其他文件。证据 .test-artifacts/network-combined-20261201/fd-diff.log 与 resource-soak-evidence-20261130T231655Z-7415/{fd-diff.jsonl,telemetry.jsonl,resource-soak.json}。

2026-12-01：多发送节点并发及接收包容量真实专项，基线93fe8cc6c，同696ceae1已验收Server制品SHA256 d947feb0fcfad868f46304bbd62c4c5fa8e49b479587a2b9207fc1888cdd5ea4。同Mac三个独立发送端A/B/C、一个接收端，A/B独立loopback限速UDP代理，C直连，三条已认证shared缓存连接预热。源码确认QUIC监听外层16、TCP session监听4、单发送端活跃任务1、接收端未完成文件包2（预检与写事务均检查）；Claude #25首轮读字段耗尽轮次，第二轮生成四路并发探针但其全成功前提不适用包容量，未执行该脚本；ChatGPT独立Review后复用Claude既有隔离节点及限速代理实现concurrent-capacity.py。两组真实A/B重叠均在各确认1/9且接收端同时存在两peer认证业务通道时干预。第一组只读查询隔离接收库证实恰有2个未完成peer包，C借出缓存连接后被拒绝（failed,receipt_not_confirmed,0确认/0发送字节/0重分配,0新建1复用），无第三未完成包/无发布，A/B仍partial并最终各9/9、SHA256一致，未完成包归零，C显式重试新建连接、实际载荷成功且SHA256一致。第二组远端epoch3撤销A，0.238秒终止、停在1/9、无发布/最终文件/重分配、A缓存归零；B继续9/9且SHA256一致，随后新文件复用原连接成功。只读查询确认被撤销A仍保留一个未完成收据包（现有15分钟保留策略）；该容量占用需进一步Review，不宣称撤销立即释放持久包槽位。四节点业务通道及待握手归零、四Server正常退出，62 PASS exit0，28.95秒。证据 .test-artifacts/network-combined-20261201/concurrent-capacity.log 与 concurrent-capacity-evidence-20261201T013829Z-61426/scenarios.json。未覆盖QUIC外层16槽饱和、长期并发及15分钟实际过期，无产品源码修改、未部署/推送。磁盘可用恢复至约156GiB，未执行清理。

2026-12-01：失效信任收据容量治理实现及真实验收，基线9c4bb09f3。BulkReceiver注入当前持久信任查询（store.Get），启动/15秒周期/准入及写入事务检查至多2个未完成peer/epoch，正向确认epoch递增或已失去bulk授权才按peer+epoch删除complete=0（外键级联）；不删除仍有效的partial或已完成收据/历史，保留原TTL、两未完成包容量及磁盘配额。每次查询1秒context并检查返回后的context.Err；存储错误、无效记录、epoch倒退、异常容量均失败关闭，不以未知状态推断撤销；当前写入peer/epoch/scope重新授权。不在撤销API内同步删除，无跨数据库原子提交保证。Claude #25三文件实现（末尾达到轮次限制），ChatGPT独立diff Review、补超时和异常容量检查、gofmt/build/vet及实际验收。Server制品SHA256 d265cbcb94d522f54329a5e644a51dfa59fdc286ead4e8841ad78d5226fe0fb0（构建工作树另有并行request_id_middleware.go修改，未纳入本提交）。同Mac四Server主专项90 PASS exit0 62.04秒：A/B并发1/9、C容量拒绝0载荷后显式重试；第二组A撤销0.259秒终止、C趁B仍partial立即成功，A旧未完成包消失而已完成2包/10块收据保留；B普通cancel保留当前epoch已确认块、显式重试复用并SHA256一致；B epoch3→4后新任务零旧收据复用；最后撤销B无后续准入，周期清理6.239秒内回收，最终无未完成包及残留块、双端业务通道/握手归零、四Server正常退出。LRU74、静默丢包32（两组13.84秒exit0）、weighted+TCP/QUIC组合20（42.14秒exit0）回归通过，合计216 PASS。证据 .test-artifacts/network-receipt-reclaim-20261201/{reclaim,lru,reuse-fault,weighted-combined}.log 与 receipt-reclaim-evidence-20261201T014551Z-67305/scenarios.json。尚未实测重启回收、授权存储锁/超时故障、最后收据竞态和16外层槽饱和；不宣称立即API回收或生产验收，未部署/推送。

2026-12-01：持久信任存储锁故障与旧版收据升级重启真实专项，基线034f4b22a，同已验收Server SHA256 d265cbcb94d522f54329a5e644a51dfa59fdc286ead4e8841ad78d5226fe0fb0（原构建含并行request_id_middleware.go，未纳入该提交）。重启专项由ChatGPT复用既有Claude隔离探针：旧制品SHA256 d947feb0fcfad868f46304bbd62c4c5fa8e49b479587a2b9207fc1888cdd5ea4运行A/B发送及共同接收端，两路真实4MiB+17传输同时部分确认，撤销A、取消B，确认两个持久未完成包及真实块存在，旧接收端正常退出且收据快照未变；新版以原身份目录启动0.905秒，在首次传输前仅删除A旧未完成包及级联块，B有效包和全部已完成收据逐行/哈希/长度一致，B显式重试新建连接复用1块512KiB、9/9确认且SHA256一致，A无发布，全部Server退出0。31 PASS exit0 5.89秒，前两次探针因文件名completed-命中现有COM前缀保护而在预热失败，修正为warm-后通过，保留失败日志。锁专项Claude #25生成探针，ChatGPT独立Review要求锁持有时自主failed（无取消兜底）、在已认证入站流readBytes 64KiB至400000字节之间注入、严格收据快照和job ID断言；仅对隔离接收端identity.db BEGIN EXCLUSIVE/ROLLBACK，无信任数据修改或密钥读取。4MiB+17任务1/9确认时加锁，6.220秒内自主failed/receipt_not_confirmed，0新建1复用、0重分配、无自动任务/无发布，锁前/持有中/释放后收据行及块哈希和长度完全相同；解除锁后显式新连接复用1块并完成9/9，SHA256一致、未完成槽释放、双端通道及握手归零、双Server退出0，35 PASS exit0 20.98秒。合计66 PASS。端到端6.220秒并非1秒查询硬截止证明；identity store busy_timeout(5000)与底层驱动/传输阶段需分离测量，尚未隔离具体调用耗时，也未覆盖同时多peer锁竞争、损坏记录或最终收据竞态。证据 .test-artifacts/network-receipt-reclaim-20261201/{restart-reclaim.log,restart-reclaim-v2.log,restart-reclaim-v3.log,trust-lock.log} 及 restart-reclaim-evidence-20261201T020543Z-78361、trust-lock-evidence-20261201T020648Z-78999 的scenarios.json。无产品源码修改、未部署/推送。

2026-12-01：授权读取期限治理，Claude #25实现networkidentity/store.go，ChatGPT独立Review增加连接恢复/释放之后ctx.Err检查、错误返回零trust、恢复失败丢弃物理连接并返回错误、默认timeout单一常量。真实隔离Store.Get在独占SQLite锁下原1s/250ms Context均5.044/5.052s；有期限Get从原单连接池取得专用Conn后按剩余期限临时设置连接级busy_timeout，查询后独立清理Context恢复5000ms，不改变写入/无期限读取默认、不增池/不改schema、不以超时结果授权。首次制品SHA256 9529e5527aa3080a0575581eebacd0a3dd17b37844ca6b277a8f4607bf98f99a，180 PASS（Get8、锁35、LRU74、静默丢包32、重启31）；Get 1.013s/260ms，端到端锁故障2.333s对比原6.220s。期间并行Session切换release/aih-launcher-rc-20261201并stash保存本次源码；仅从已核对stash取回store.go blob 685802f8518b42b4ae97d8ef8eaa57b0a6f8dbb1，在独立main worktree /tmp/aih-trust-deadline.PnXKeL、base 2fcd8e7f3c51394838c398fd646cbac8f3143e2e干净基线重建，未pop/drop stash或更改release分支。独立制品SHA256 ede411391dfa158cc1cb230a312f141f315b68033e6153019553a8780573123f；Build/Vet exit0，真实Get 1.021s/258ms、200ms池等待201ms、无期限5.048s、原信任恢复/CAS可见/预取消通过；锁专项1/9确认时独占锁自主失败2.388s、收据未变、无发布/自动任务/重分配、解除后显式新连接复用1块并SHA256一致。LRU/静默丢包/旧制品重启收据回归全部exit0；独立重验180 PASS（8+35+74+32+31），与首次验收重复计数须分开。证据 .test-artifacts/network-trust-deadline-20261201/{baseline-get,fixed-get,trust-lock,lru,reuse-fault,restart-reclaim}.log 及 .test-artifacts/network-trust-deadline-clean-20261201/{fixed-get,trust-lock,lru,reuse-fault,restart-reclaim}.log。SQLite锁等待近似期限而非硬实时保证，清理、驱动调度及传输耗时仍可能超出；未覆盖无deadline的取消中途锁等待、恢复PRAGMA失败注入、跨平台硬截止、最终收据竞态和16外层槽饱和。未部署或推送。

2026-12-01：QUIC外层16连接槽位真实传输层饱和验收，main基线cc791ebf9907af4ddc58be9c8b818107b24432b5，独立worktree /tmp/aih-trust-deadline.PnXKeL，真实networkidentity SQLite持久身份18个（receiver+17 sender）、显式双向bulk信任、真实loopback UDP及生产ServeQUICService/QUICBulkPool/QUICBulkCache/Manager mTLS路径，32字节独立随机业务挑战回显（非完整clipboard文件业务，故不受2个未完成包限制）。16条冷建连各完成一个业务流且缓存，首次第17条明确remote ApplicationError 0x1 capacity（0.862ms），拒绝连接无业务handler及缓存；原16全部原连接复用成功。主动关闭sender0缓存、等待300ms后sender16显式新建成功，15原连接及新占用者均继续复用，保持16；再次饱和时sender0明确capacity拒绝（3.402ms），无业务handler/缓存；接收端撤销sender1空闲信任、客户端不主动关闭该连接，等待1.5s后sender0显式重试新建成功（撤销至完成1.508s，非精确槽释放时刻），其他15及替代连接全部复用成功。总计66次成功认证业务回显，2次容量拒绝均未调用业务handler；拒绝侧pool统计new1/streams1系握手后打开流即被拒绝，不等于服务端准入。18个manager最终registeredChannels/pendingHandshakes归零，listener/manager/store清理正常，92 PASS exit0 5.49秒。Claude #25启动探针编写但长时间未落盘，ChatGPT独立实现reviewer-capacity.go并实际执行，停止本次自有Agent。证据 .test-artifacts/network-quic-capacity-20261201/{reviewer-capacity.go,reviewer-capacity.log,capacity-evidence-490508413/}；未改产品源码、未部署/推送。未覆盖多主机、同时17条握手竞态、长期饱和或完整18 Server业务级容量。既有两文件包容量专项独立有效。

2026-12-01：同时17路QUIC握手容量竞争与最终收据取消边界真实验收，main基线10deefcb9142bc42c408cce589cfc41b0748fe60（产品源码同cc791ebf9），独立main worktree /tmp/aih-trust-deadline.PnXKeL。Claude #25在既有18持久身份传输层探针上完成并发改造，ChatGPT独立Review修正listener变量重名、结果摘要、缓存断言并增加ready WaitGroup和统一start barrier。五轮新建独立真实SQLite身份及loopback QUIC/mTLS监听，每轮17 sender同时开始，恰16冷成功、1 remote ApplicationError 0x1 capacity且无缓存/业务handler，冷轮耗时211.661/215.596/208.519/217.181/211.686ms；16胜者并发复用均成功；关闭一个缓存等待300ms后失败者显式冷重试成功，替代后的16再次并发复用，49次成功业务回显/轮、合计245，5次明确拒绝，全部18 manager注册通道/待握手归零且listener、store、manager正常关闭。57 PASS/轮，285 PASS exit0，五轮含探针构建5.83秒。证据 .test-artifacts/network-quic-race-20261201/{concurrent.go,round-1.log,round-2.log,round-3.log,round-4.log,round-5.log}。最终收据专项ChatGPT基于既有Claude隔离Server工具实现仅loopback的TCP双向门控代理，使用cc791ebf9独立制品SHA256 ede411391dfa158cc1cb230a312f141f315b68033e6153019553a8780573123f。单块128KiB+17文件，前向累计到32KiB后丢弃反向数据而保留前向；确认接收库complete=1、分块payload已NULL、发布唯一历史项且原始文件SHA256一致，代理前向133815字节/反向丢弃164字节，发送端仍sending 0/1确认且未终止；此时显式cancel后cancelled/receipt_not_confirmed，0确认、0重分配、无自动新job，接收端已完成文件和收据保持不变；解除门控后显式重试received 1/1、reusedChunks1、sentBytes0、历史ID/seenCount及收据逐行不变、无重复发布，双端通道/握手归零且两Server正常退出，18 PASS exit0。首次代理将接收端EOF立即转成发送端EOF导致未满足取消前提，保留失败日志，修正仅测试代理在门控时延迟该EOF后通过。证据 .test-artifacts/network-final-receipt-20261201/{final-receipt.py,final-receipt.log,final-receipt-v2.log,final-receipt-evidence-20261201T023247Z-2491/result.json}。合计303 PASS。明确语义：发送端取消不回滚已完成的远端发布；确认前失败不等于远端未收。未证明撤销与最终发布跨库原子性、QUIC最终收据丢失、10分钟真实连接年龄轮换或长期满载；未改产品源码、未部署/推送。

2026-12-01：最终发布与远端信任撤销窗口、QUIC最终收据丢失真实专项，main基线9fe451508e807608fb371815593f95451716a6ae，独立main worktree /tmp/aih-trust-deadline.PnXKeL，使用cc791ebf9干净构建Server SHA256 ede411391dfa158cc1cb230a312f141f315b68033e6153019553a8780573123f。两组各双独立Server，真实shared QUIC warm 4KiB及新128KiB+17随机文件；仅对自有隔离接收端aih.db BEGIN IMMEDIATE/ROLLBACK（无数据修改），等待最终目录文件存在且原始SHA256匹配、入站已认证通道活跃、sender 0/1未确认、历史未提交，锁在5秒busy timeout前释放。撤销窗口：远端epoch3 revoke API 1.280ms，锁未释放时已无该peer注册bulk通道，释放后任务自主failed/0确认/0重分配，无新历史/无新收据/无自动job，旧完成记录保持，借出outer未缓存，双端通道/握手归零，22 PASS exit0 4.03秒；但新文件仍残留于最终内容寻址目录（未登记历史），明确未通过文件残留回收要求，需设计并发安全、引用保护及崩溃恢复，不能直接删除共享内容目录；未宣称跨库原子性或文件无残留。QUIC最终收据：loopback UDP门控代理，第二任务在历史写锁等待时封锁反向datagrams后释放锁；实际complete=1及分块data=NULL、唯一历史和SHA256一致、旧完成收据未变、反向丢弃561字节时sender仍sending 0/1。显式cancel后cancelled/receipt_not_confirmed，0确认/0重分配/无自动job，借出outer 0新1复用、缓存归零；解除门控显式重试新建outer、1/1确认/reusedChunks1/sentBytes0，历史ID/seenCount及收据逐行不变，第三个不同4KiB文件实际复用替代outer且SHA256一致，双端通道及握手归零、proxy和Server正常退出，38 PASS exit0。该代理阻断全部反向UDP而非解密识别具体收据包；以真实持久化与发送端未确认状态为验收依据。Claude #25启动探针编写未及时落盘，ChatGPT独立实现两份探针、执行并终止自有Agent。合计60 PASS（含明确验证残留观察，不等于缺陷已修复）。证据 .test-artifacts/network-quic-receipt-20261201/{revoke-publication.py,revoke-publication.log,reviewer-quic-receipt.py,reviewer-quic-receipt.log,revoke-publication-evidence-20261201T024131Z-8825/result.json,quic-final-receipt-evidence-20261201T024251Z-9578/result.json}。未修改产品源码、未清理残留证据、未部署/推送；仍未覆盖发布后历史已提交但收据commit前撤销的竞态、10分钟连接年龄及心跳生命周期。

2026-12-01：历史写锁期间撤销导致未登记物化文件残留的针对性修复，main基线65d4619a0fb9c6775583f16207b5ba879af23644。Claude #25修改application/clipboard/stream_files.go及internal/adapters/clipboardstore/{stream_files,store}.go；ChatGPT独立Review增加发布后ctx检查、必需Cleanup端口校验、新建私有已验证并fsync暂存成功rename后不再重复读整个文件（已有目录仍严格检查文件集合、权限、长度、inode、BLAKE3）。PrepareStream仅生成私有stage、内容哈希与目标路径，UpsertStreamItem在原历史写事务成功INSERT及查询且ctx有效后调用Publish再commit，任意返回清理本次stage，不删除共享最终目录；普通UpsertItem沿用原SQL逻辑，无schema/路径变更。干净main worktree完整Build/Vet exit0，Server SHA256 213870ddd6c7a135be651ee4f17e455b4d9894bce1ef3f6bccd3789988669229。真实QUIC专项47 PASS：隔离receiver aih.db持有BEGIN IMMEDIATE，实际128KiB+17文件哈希匹配且停留stage、目标路径不存在、入站业务通道活跃；撤销epoch3并释放锁后failed/0确认、旧历史/收据不变、无新历史/收据/最终文件及stage。第二独立peer发送已发布的同身份文件，在相同写锁窗口撤销，既有文件、历史及收据保持原样；第三可信peer成功发布原失败内容及已有相同内容，SHA256一致，重复历史ID不变且seenCount仅增加一次。四个隔离Server正常退出。QUIC最终收据门控回归38 PASS，调整为等待stage及确认最终路径不存在后阻断反向UDP，解除历史锁后实际完成收据，取消未确认任务、显式新连接零载荷重试、无重复历史、后续正常复用。另LRU74、trust-lock35、restart-reclaim31、reuse-fault32、weighted-combined20，均exit0，五组回归102.98s，合计277 PASS。证据 .test-artifacts/network-publication-fix-20261201/{publication-fix.log,quic-receipt-fix.log,lru.log,trust-lock.log,restart-reclaim.log,reuse-fault.log,weighted-combined.log}，专项证据publication-fix-evidence-20261201T025703Z-15850、quic-receipt-fix-evidence-20261201T025708Z-15997。已消除此前复现的历史写锁撤销残留；不保证文件rename与SQLite commit跨存储原子性，进程崩溃或rename后commit前取消仍可能留下未登记目录，暂存异常退出恢复、并行旧物化路径引用协调及遗留残留治理仍需专项，未实施不安全的共享目录删除。未部署/推送。

2026-12-01：Fabric私有暂存崩溃恢复实现，main基线e2fd342a5c405178dec8adcd42e1f4b1ba99ebdf。Claude #25实现clipboardstore的stream_stage.go及darwin/linux、windows、other平台锁适配，修改store.go/stream_files.go；ChatGPT独立Review补1秒总锁申请预算、打开前普通私有文件校验、Windows单字节非阻塞锁及错误失败关闭、prepare失败清理日志、rename成功后不再清理旧stage路径（避免名称复用误删）。新v2 stage仅在持有固定永久.fabric-stage.lock共享OS锁时创建，保持至本次cleanup；Store.Open best-effort独占非阻塞恢复，只删除精确.fabric-stage-v2-<decimal>私有真实目录，锁忙跳过，不删除旧stage、最终SHA目录、非目录/符号链接，不改schema。真实独立helper调用生产PrepareStream，两进程共享锁并发持有，强制杀A留下stage，B仍活跃时独立Store.Open跳过两者，B正常清理退出后再次Open回收A；旧版stage、畸形名称、符号链接及外部目标、已发布真实文件均保持。真实隔离QUIC receiver在历史BEGIN IMMEDIATE阻塞、128KiB+17完整stage且未发布时被kill，sender显式cancel/未确认无重分配（非自主超时验收），旧收据不变；同目录真实Server重启保持身份并回收stage、无新历史/最终文件，显式新连接重试SHA256一致。独占锁期间新Prepare返回context deadline exceeded且无新stage，解除锁后正常；初次完整子进程1.018秒、最终制品2.148秒（包含Store.Open及启动，非单独锁调用硬截止）。最终Server SHA256 0a954c6d1dc5fde090102fd4cfb92440ebc2860234f7e6ad4e8a141dfa58cd06，完整macOS build/vet及clipboardstore Linux arm64/Windows amd64交叉编译通过，非跨平台运行验收。最终stage-crash42、publication-fix47、quic-receipt-fix38、LRU74、reuse-fault32，共233 PASS exit0，37.77秒含构建；上一版同组重复通过不累加。证据 .test-artifacts/network-stage-recovery-20261201/{stage-helper.go,stage-crash.py,stage-crash-ownership.log,publication-fix-ownership.log,quic-receipt-fix-ownership.log,lru-ownership.log,reuse-fault-ownership.log}及stage-crash-evidence-20261201T032234Z-32458/result.json。仍未解决rename后commit前最终目录崩溃残留或旧版本stage回收；仅在Store.Open尝试恢复，锁忙时需后续Open，不保证运行期主动GC；不宣称对恶意本地同权限进程的目录替换攻击防护或Windows实际权限/锁语义已验收。未部署/推送。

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
| A06 | R09/R12 | IPv4/IPv6 SSH、跳板与代理路由 | 闭环（限定范围） | 12-06 修复 IPv6 方括号地址格式化与 `DialContext`（`d26b23a84`）；12-09 经 Go `aih-server` (`sshremote`) 实测连接 AWS (`Linux/aarch64`) / Ubuntu (`Linux/x86_64`) / Windows 11 (`Windows/AMD64`) 三台实体 `[::]:22` `sshd`（裸 `::1` 与方括号 `[::1]` 全部 `reachable`）、`app_kv/ssh_known_hosts` 规范 `[::1]:port` 钉扎及篡改拒止，以及 Chrome `/ui/ssh-hosts` 渲染 PASS；公网双机原生 IPv6 可选非阻塞 |
| A07 | R09 | 主机密钥、密码/文件密钥/Agent | 局部 | 严格校验、稳定逻辑身份已验；12-06 补齐 Windows named pipe Agent、macOS `SSH_AUTH_SOCK` 解析与 passphrase 交互（`d26b23a84`）；全认证矩阵待逐项实测 |
| A08 | R09 | Windows PowerShell/cmd 与 POSIX argv | 局部 | Mac 到四台设备的 Git 文件摘要一致。Windows cmd 与 PowerShell 执行同一条原生参数命令，保留 9 个参数、二进制 stdin 和退出码。桌面及移动视口各完成 13 次真实目录导航，Windows 原生客户端的反向矩阵另验。[路径与参数](./2026-12-07-ssh-directory-browser.md) |
| A09 | R09 | SSH 断线重连、PTY 正常退出 | 闭环 | TCP 故障注入重连、Windows 正常退出不重连；非命令续跑 |
| A10 | R09 | 原生反向隧道生命周期 | 闭环 | 动态端口、手动重连、关闭底层后恢复、释放监听；非生产常驻 |
| A11 | R09 | 固定端口/所有方向/长期 SSH | 局部 | Windows 固定反向端口 fail-closed；Windows/AWS→其他节点全矩阵、休眠/24h 未验 |
| A12 | R09 | 完整 SSH WebUI 配置及生产常驻 | 局部 | 12-06 WebUI 构建/ESLint 0/TS 0 通过且 `/ui/ssh-hosts` 真实无头 Chrome 渲染与视觉规范审计 PASS；生产重启恢复待验 |

## B — P2P/NAT

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| B01 | R11 | Mini↔Book 公网 IPv4 UDP 打洞 | 局部 | 独立 STUN 探针，同 socket，双端各241认证包；不是 AIH native |
| B02 | R11 | AIH native rendezvous + QUIC | 局部 | 同机三进程认证/候选/QUIC 与服务器 opt-in 已有；完整 Rendezvous→UDP punch→QUIC TLS identity→Fabric channel→challenge echo 的 IPv4/IPv6 loopback 集成测试在 Mac mini、实体 Ubuntu x86_64、AWS ARM64 各 3 轮通过；这不是跨设备公网验收。AIH 原生公网双机握手/业务数据仍未验 |
| B03 | R12 | IPv6 native Rendezvous | 闭环（限定范围） | 12-09 在 Mac mini M4（含真实全局单播 `240e:...` `692ms` + `[::1]` `697ms`）、AWS ARM64（`700ms`）、Ubuntu Desktop x86_64（`705ms`）与原生 Windows 11 x64 Build 26300（`711ms`）四实体机全部完成双栈 Rendezvous v1/v2、同族配对与跨族拒止实测；公网 IPv6 双机测试可选非阻塞 |
| B04 | R12 | Book 公网 IPv6 | 可选（非阻塞） | 只有 link-local、无默认路由；公网 IPv6 双机直连不作为验收门禁，不修改用户网络 |
| B05 | R11 | Fake-IP/DNS 与物理出站 | 局部 | 12-06 扩展至 IPv4+IPv6 Fake-IP（`198.18.0.0/15`、`fc00::/7` 等）及 `utun`/`br-` 虚拟网卡过滤与自动物理接口选择（`378328f7b`、`58d43925a`、`5149e6d0c`），5 环境实机 `p2p-gather` 通过；公网双机全场景待 B06 |
| B06 | R11 | 公网协调器 | 阻塞 | AWS 现有 aih-server 为旧制品 `1.0.17-rc.1`、仅 loopback 监听且未启用 Fabric/P2P；只读检查确认入站仅 TCP 22、无 Rendezvous TCP/UDP 3478。实例角色 `AuthorizeSecurityGroupIngress(DryRun=True)` 返回 `UnauthorizedOperation`；未改安全组/防火墙。需管理员提供受限于两端公网 IPv4 /32 的临时协调器端口或已有合法协调端；SSH 22 来源过宽另列加固项 |
| B07 | R11 | STUN/ICE 多候选 | 局部 | 12-06 实装 RFC 5389/8489 STUN/ICE 多候选采集（host/srflx/relay 双栈同 socket、优先级）与 `signaling_v3`（`378328f7b`、`5149e6d0c`）；5 环境实机 `aih network p2p-gather` 采集到真实 STUN `srflx`；跨公网双机验收待 B06 |
| B08 | R11 | NAT 兼容矩阵 | 待验 | 两个 STUN 映射相同不能判定完整 NAT 类型；CGNAT/对称NAT/双重NAT/IPv6防火墙待验（受 B06 协调器入站端口阻塞） |
| B09 | R11/R17 | 打洞重试、保活及地址变化 | 局部 | 12-06 实装有界重试 HMAC 打洞（零 nonce 防护与 `prflx` 限额）、QUIC keepalive 与 `UDPDemuxConn`/`connectedUDPConn` 对端过滤（`378328f7b`、`5149e6d0c`）；真实跨公网地址变化待 B06 |
| B10 | R12/R13 | IPv4/IPv6 自动择优及重新探测 | 闭环（限定范围） | 12-06 实装 Happy-Eyeballs 路径评分（`378328f7b`）；12-09 新增 `aih network probe-happy-eyeballs` 并在四物理主机实测断 IPv6→IPv4、断 IPv4→IPv6、QUICv6 优先、撤销即刻中止（不降级）、Mac `[::1]` IPv6 TCP/QUIC `proxy-borrow` 64 KiB 与直连物理局域网 Windows 11→Ubuntu 断 IPv6→LAN IPv4 自动切换（`31ms` + 64 KiB SHA-256）；真实跨公网双栈对照待 `B06` |
| B11 | R13/R17 | Relay fallback/恢复 direct | 局部 | 既有真实 UDP blackhole fallback/安全拒绝，12-06 Mac↔Ubuntu 实测 Direct mTLS TCP（41ms）与 Peer-Relay mTLS（77ms）；12-07 专用 Ubuntu 来宾双向实测本地 IPv4 路由撤除后 `adaptive-failover` 改派至 IPv6 TCP 收齐 17/17 块，路由恢复后不中断原作业，显式双路新作业 2.201s 即重用 QUIC，`health-preferred` 在 60 秒路径健康 TTL（实测 60.221s / 60.253s）先后过期后按 `confirmed-order` 自动回到 QUIC（7/7 块、双端字节一致，见[路径恢复实测](./2026-12-07-reliable-throughput.md#原-quic-路由恢复后的路径选择r10--r13)）；公网完整 direct→relay→direct 仍待 B06 |
| B12 | R11 | TCP 打洞 | 待验 | 尚未实测；UDP/QUIC 首选，TCP 可行性与需求评估后开发 |
| B13 | R13 | Tailscale native direct 对照 | 局部 | 12-04 Mac mini M4↔AWS Ubuntu ARM64：AIH Fabric Tailscale adapter 经 tailnet-only Serve 的 IPv4/IPv6 endpoint probe 均 PASS；独立 ping 观察到 IPv4 direct，但未证明每条 AIH stream 的底层路由；未覆盖 MacBook，不计为 AIH 原生 UDP P2P |
| B14 | R10/R11 | P2P 可观测路径 | 局部 | 12-06 补齐路径字节统计与 Relay 遥测（`378328f7b`、`efc641c76`）；**12-09 补验**：三物理主机（Windows 11 → Ubuntu Desktop 协调器 → Mac）`peer-relay` 64 KiB `proxy-borrow` 实测协调器 `GET /sessions` `relayBytes: 0 → 79,265`（`+79,265 B`），WebUI `FabricTopologyPanel` 实测渲染诚实 `Mode:`/`Transport:`/`Evidence:` 标签；公网双端数据面长跑待 `B06`。[R10 闭环验收](./2026-12-09-network-fabric-r10.md) |

## C — Network Fabric

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| C01 | R10 | 统一 transport/service/path/policy | 闭环（限定范围） | 12-09 补齐 CLI `path-add* --service` 与只读 `peers`/`paths`、管理面 `proxy-borrow-authorize`/路径注册与 7 项安全守卫（`401`/`XFF`/`Forwarded`/`Host`/Query/未知字段/非 JSON），四物理机实测服务作用域隔离、Fake-IP 拒止、缺 `--allow-relay` fail-closed、`path-remove` 立即阻断探测与诚实路径证据；隔离 Server 口径，生产全量业务切换归属 R18。[R10 闭环验收](./2026-12-09-network-fabric-r10.md) |
| C02 | R10 | Identity/pair/trust epoch/mTLS | 闭环（限定范围） | 12-09 四物理机（Mac/AWS/Ubuntu/Windows 11 Build 26300）实测持久 Ed25519 身份、Windows 11 原生受保护 NTFS DACL + `AIH-DPAPI-1` 磁盘加密 + Win32 `LockFileEx` 与 Unix `flock` 排他锁；配对确认/CAS Epoch/错误引脚/未信任节点全部 fail-closed；实时多活跃通道撤销（`readyChannels=3` → `1.8 ms` 撤销 → Ubuntu 双活跃流 `13.2 ms`/`0.0 ms` EOF 清零、Client B 通道存活回显、Mac Server 重启持久化 `revoked`/`epoch=4`、Windows 11 本地撤销返 `network_node_revoked`）；分布式撤销与证书自动轮换另属 R18。[R10 闭环验收](./2026-12-09-network-fabric-r10.md) |
| C03 | R10/R13 | TCP/LAN/SSH/QUIC adapters | 局部 | 12-09 补齐跨物理机真实局域网直连验收：Windows 11 (`192.168.3.76/以太网`) → Ubuntu Desktop (`192.168.3.8/wlp3s0`，零 SSH 转发) 实测 `lan-interface`（77ms）、`tcp-endpoint`（24ms）、`quic-endpoint`（35ms）及 TCP/QUIC `proxy-borrow` 各 64 KiB SHA-256 精确一致，并验证 AWS→Mac `tcp-endpoint` 与三物理主机 `peer-relay`；跨公网原生 QUIC 仍待 `B06`。[R10 闭环验收](./2026-12-09-network-fabric-r10.md) |
| C04 | R13 | Overlay/网络插件 | 局部 | Tailscale adapter 已验证 Mac mini→AWS 的 IPv4/IPv6 tailnet-only TCP Serve。12-07 专用 Ubuntu 来宾两个独立内核 WireGuard peer 的 AIH 双栈双向认证探测通过，四次隧道文件传输逐字节相符。AWS 的具名 Cloudflare 应用回源已验。Tailscale 反向与跨物理机的原生 WireGuard UDP 路径待验。[Overlay 实测](./2026-12-07-overlay-inventory.md) |
| C05 | R13 | Relay/常驻接收 | 局部 | 隔离三进程、Mac/AWS relay、授权拒绝及有界接收；真实生产常驻和公网多节点 |
| C06 | R10/R13 | TLS/WSS/受管 SSH | 局部 | Mac/AWS 和 Mac/Windows 实际 WSS 读64KiB及重连；生产部署未验 |
| C07 | R13 | 发现及健康监测/动态选路 | 局部 | LAN multicast、路径选择、健康监测有局部验证；跨设备完整自动发现/切换 |
| C08 | R15 | Clipboard E2EE/opaque mailbox | 闭环（限定范围） | 结合 12-03 至 12-07 离线备份指纹、独立见证、v10 逐代磁盘归并/换代与 Linux X11（`Xvfb :177/:178`）实测，**12-09 补齐 macOS (`pbcopy`/`pbpaste`) 与 Windows 11 (`Get-Clipboard`/`Set-Clipboard`) 原生 `OSBridge` 跨三机实测及物理局域网零隧道无头控制台/`SIGHUP` 热重载/IPv6 E2EE 闭环（Suite 1 17/17 PASS）**：修复 `bridge.go` 与 `clipboard_windows.go` 5s 超时及粘贴失败状态回滚；Mac ↔ AWS ARM64 中继 ↔ Windows 11 双向自动采集粘贴（0 初始外发/0 回声/双端 `item_too_large` 拦截/Windows 崩溃重启断点续拉/AWS 中继 196,608 B 0 明文 0 密钥/双端 `backup-verify`/`capacity-prune-expired`/双端 `revoke` 拒止 `network_node_revoked`）；零隧道物理局域网 Ubuntu (`192.168.3.8`) ↔ Windows 11 (`192.168.3.76`) 密钥交换 + `sync-console-path --headless --credential-file`（`0600`/`401`/加解密/清空）+ `SIGHUP` CA 热重载（`rootReloadCount=1`）+ Mac `[::1]` 纯 IPv6 E2EE；生产常驻服务部署归属 `R18`。[R15 闭环验收](./2026-12-09-clipboard-e2ee-r15.md) · [X11 自动采集粘贴与密文证明](./2026-12-07-clipboard-e2ee-gui.md) |
| C09 | R15/R16 | Bulk/文本/分片传输 | 闭环（限定范围） | **12-09 完成跨四物理主机 + 无头 Chrome 全量验收（Suite 2 10/10 PASS）**：统一 4 类剪贴板路径 API 拒止 Fake-IPv4/IPv6/`::ffff:`/`fe80::`（12/12 HTTP `409`）；零隧道物理局域网 Windows 11 (`192.168.3.76`) → Ubuntu (`192.168.3.8`) 6 MiB 真实 UDP 丢包 `adaptive-failover` 切 TCP（`5.52s`，SHA-256 一致）与 16 MiB TCP-session（`2.76s`）；`BulkGate` 交互 QUIC 文本 `21.4ms` 抢占 16 MiB 在途分块；24 MiB（49 块）中途取消后断点续传命中 `reusedChunks=2`（复测 3–5 块）；双活 QUIC(4)+TCP(9) `adaptive`、PNG 图片分块、Mac→AWS ARM64 Peer-Relay `relay-session`、纯 IPv6 `[::1]` 文本+3 MiB 分块、实时撤销返 `409` 且保留历史，以及无头 Chrome `/ui/clipboard` 审计零违规；长期广域性能与 24/48h 压测归属 `R16`/`R17`。[R15 闭环验收](./2026-12-09-clipboard-e2ee-r15.md) |
| C10 | R18 | Resident 前台 CLI | 局部 | Mac49/Linux49/Windows44 核心真实运行检查，基线9b5b33c；非宿主服务 |
| C11 | R14 | Proxy borrowing 出口借用 | 局部 | Mac→Windows、Mac→AWS→Windows 实测；12-06 补齐 `--fabric`/`--fabric-path`/`--allow-relay`、`--peer` 重连、peer 绑定 `ProxyBorrowBackend` 与严格 WebUI API 校验（`d26b23a84`、`5149e6d0c`）；公网 P2P 借用待 B06 |
| C12 | R10 | 所有业务迁移统一 Fabric | 闭环（限定范围） | 12-06 实装 `ServiceListener`/`ServiceDialer`/`FabricHTTPTransport`/`ServiceProxyBorrow` 并接入 `aih-server`；**12-09 补齐 QUIC `ServiceListener` 复用、优雅写半关闭 `CloseWrite()` 修复 QUIC 64 KiB 尾帧截断、CLI `--service` 与 Relay 业务接收**，在四物理机完成零远端管理密钥 `aih proxy serve --fabric` 经物理局域网 TCP、物理局域网 QUIC 与三物理主机 `peer-relay`（各 65,536 B SHA-256 一致）全链路闭环；RemoteFS/Exec/PTY/Clipboard 生产全量切换与长跑归属 R17/R18。[R10 闭环验收](./2026-12-09-network-fabric-r10.md) |

## D — Remote Workspace / RemoteFS

最新跨机非 Mirror 开发与四物理机全生命周期闭环验收见 [2026-12-08 R03 AWS Agent 非 Mirror 开发 Mac 项目闭环验收](./2026-12-08-aws-agent-mac-dev-r03.md)、[2026-12-08 R04 RemoteFS 闭环验收](./2026-12-08-remotefs-r04.md) 与 [2026-12-08 R05 RemoteWatch 闭环验收](./2026-12-08-remotewatch-r05.md)；历史跨机实测见 [2026-12-05 Mac ↔ AWS Native Workspace E2E](./2026-12-05-mac-aws-native-workspace-e2e.md)。

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| D01 | R03 | Mac 权威端/AWS FUSE 非 mirror | 闭环（限定范围） | 12-08 修复 `hub.go` 共享 WebSocket 取消竞态、`ManagedHook` 卸载空父目录元数据冲突与零 TTL FUSE ACP 握手超时后，完成 Mac mini M4 APFS ↔ AWS ARM64 `/dev/fuse` 双套件实测：非 Mirror 挂载 `fuse.aih-remotefs` 直读 Mac 独占哨兵、双向实时可见（`origin: aih_remotefs`、`conflicts=0`）、外部覆写 `EAGAIN` 单路径隔离、FUSE 直跑 `git commit` + Mac `git fsck --full --strict`、会话中 `SIGKILL` Mac `aih-server` 同 FD 续写，以及真实 AWS `AGY 1.5.20` + `Codex 0.174.0` 在同一 Mac 项目接力产出 3 个 Darwin ARM64 Mach-O 并跨 Server 重启 `--codex-resume` 续接（Suite 2 6/6 PASS）；隔离 Server + SSH 转发口径，非生产可写挂载注册。[R03 闭环验收](./2026-12-08-aws-agent-mac-dev-r03.md) |
| D02 | R04 | 读取/分页/随机访问/inode/symlink | 闭环（限定范围） | 12-08 四物理机 + 跨机 `/dev/fuse` 全套实测通过（Mac APFS 600 项分页 2 页 + `lookup_batch.v1` + 随机 `pread` + `pread_conditional.v1` 命中/未命中 + 逃逸软链 `open` 拒绝；Windows 11 NTFS 550 项分页 2 页 + 条件读 + Junction/多硬链接/`readlink` 明确 fail-closed；AWS ARM64 / Ubuntu x86_64 `ext4` + 跨机 Mac APFS ↔ AWS `/dev/fuse` 相对软链、逃逸 `EACCES` 与随机读全过）；Windows 不宣称 POSIX symlink/hardlink 兼容。[R04 闭环验收](./2026-12-08-remotefs-r04.md) |
| D03 | R04 | 写入/创建/删除/rename/fsync/truncate | 闭环（限定范围） | 12-08 四物理机 + 跨机 `/dev/fuse` 全套实测通过（Mac APFS、AWS ARM64 `ext4`、Ubuntu x86_64 `ext4`、Windows 11 NTFS 及跨机 Mac APFS ↔ AWS `/dev/fuse` 均验证只读/缺失租约拒写、`create`/`write`/`append`/`fsync`/`truncate`/`chmod`/`times`/`mkdir`/非空与空 `rmdir`、文件/子目录/FUSE 根目录 `fsync`、4 并发 `O_APPEND` 160/160 唯一行、乐观锁 `version_conflict` 及外部等长覆写 `EAGAIN`）；隔离 Server + SSH 转发口径，生产可写挂载与物理掉电另计。[R04 闭环验收](./2026-12-08-remotefs-r04.md) |
| D04 | R04 | 原子保存/替换、NTFS/ACL | 闭环（限定范围） | 结合 12-06（Mac↔AWS 270 次并发原子替换 + 在线 quarantine 压缩 + `0444` 只读对象与完整 `git fsck --full`）与 **12-08 四物理机全量实测**：Mac APFS 仅大小写重命名 + `ReplaceAtomicDestination`、跨机 Mac↔AWS `/dev/fuse` 20× 原子替换 + `0444` 写入 + 仅大小写重命名、AWS/Ubuntu `ext4` 原子替换、Windows 11 NTFS 15× `ReplaceAtomicDestination` SHA-256 一致、`inherit-native-acl`/`private-native-acl`、`ReadOnly` 属性切换及 `private-acl` 提权属主拒绝（`permission_denied`）→当前 `TokenUser` 收紧至 `private-protected` + 幂等；Windows 对 symlink/reparse/hardlink 保持 fail-closed。[R04 闭环验收](./2026-12-08-remotefs-r04.md) |
| D05 | R05 | Watch 双向变更 | 闭环（限定范围） | 12-08 四物理机 + 跨机 `/dev/fuse` 全生命周期验收 **101/101 PASS**：Mac APFS `darwin-fsnotify-v1`（31/31）、AWS ARM64 `ext4`（19/19）与 Ubuntu x86_64 `ext4`（19/19，`linux-inotify-mutation-v1` 原生 `NativeMask` + 成对 `RenameCookie`）、Windows 11 Build 26300 NTFS `windows-fsnotify-v1`（20/20，`ReplaceFileW` 原子替换），四端均通过真实 Server 重启同 `generation` 离线重放、`ring_overflow` 显式重置与恢复、空叶目录零 reset 删除及根目录替换保护；跨机 Mac APFS ↔ AWS `/dev/fuse`（10/10）双向字节 SHA-256 即时一致、`getcwd()` 跨 watch 重置存活、`watchEvents=19`/`watchInvalidations=13`/`watchDeleteNotifications=2`/`watchFailures=0`；结合 12-07 WSL2 Debian 与 GIO/Vim 边界记录（不向第三方 `inotify`/`GIO` 合成远端事件，有界 2,048 环不作无损审计流）。[R05 闭环验收](./2026-12-08-remotewatch-r05.md) · [GIO 与 Vim 真机记录](./2026-12-07-workspace-editor-watch.md) |
| D06 | R04/R17 | Lease/身份/重连与正常退休 | 闭环（限定范围） | 结合 PR #22/#25、12-06 AWS Server `SIGKILL` 续写与 **12-08 四物理机实测**：只读/缺失租约拒写、双租约显式退休（`closed: true`）、跨机 Mac APFS ↔ AWS `/dev/fuse` 开放读/写 FD 跨真实 Mac Server `SIGKILL`（PID `19563`→`25533`）续传且 Mac SHA-256 逐字节一致、`SIGTERM` 正常卸载与零残留；生产常驻部署重启与整机休眠归属 R17。[R04 闭环验收](./2026-12-08-remotefs-r04.md) |
| D07 | R04/R17 | Durable descriptor/journal/cache | 闭环（限定范围） | 12-08 修复管理面 `CodeMutationUnresolved`/`CodeRemoteExecUnresolved`→HTTP `409 Conflict`，在 Mac APFS、AWS ARM64 `ext4`、Ubuntu x86_64 `ext4` 与 Windows 11 NTFS 四台真机完整实测：存储预检（拒 `tmpfs`/状态目录内嵌）、同 ID 幂等重放不覆盖外部字节 + 异载 `409 version_conflict`、`mutation_outcome`、崩溃窗口 `Intent` 返回 HTTP `409 mutation_unresolved` 阻断写门禁、离线 `aih workspace recovery inspect|ack|audit`（`rangeMatches=True`）、`retained list|inspect|restore|purge` SHA-256 精确还原、`journal stats|compact|reclaim` 以及重启后写门禁重开且原 `intent` 永不重放；物理掉电与 24/48h soak 归属 R17。[R04 闭环验收](./2026-12-08-remotefs-r04.md) |
| D08 | R08 | Windows 权威端及 NTFS 恢复 | 闭环（限定范围） | 结合 12-07 祖先目录并发刷新与 12-08 R04（15/15 NTFS 离线恢复/ACL）/R05（20/20）/R06（44/44 ConPTY + Named Job Object）以及 **12-08 R08 同基线（`2dade32ba`）跨机实测（5/5 PASS）**：Windows 11 Build 26300 NTFS 私有 DACL 权威端经 `--allow-native-acl-inherit` 挂载至 AWS `/dev/fuse`，完成双向 SHA-256、10× NTFS 原子替换、`windows-fsnotify-v1` `aih_remotefs` 归因、内核 `FILE_SHARE_READ` 独占阻断 + 关闭句柄后大小写变体 `Tracked.txt` 单路径隔离清除、跨 Mac Server `SIGKILL`（PID `63635`→`64940`）开放读写 FD 续写 SHA-256 一致、`--native` 无 WSL 拒绝 `run_command`（HTTP 403）与标准 Connector 审批执行 PowerShell + `permission_broker.db`；保留明确 fail-closed 边界（NTFS reparse/symlink/hardlink 不支持；整机断电重启归属 R17）。[R08 五环境闭环验收](./2026-12-08-cross-platform-5env-r08.md) · [Windows 实测](./2026-12-07-windows-ntfs-state-ancestor.md) |
| D09 | R08 | WSL2 authority FUSE 与隔离 | 闭环（限定范围） | 结合 12-07 WSLg 修复与 **12-08 R08 同基线（`2dade32ba`）双角色全量实测（5/5 PASS）**：WSL2 Debian 13 `ext4`（`6.6.87.2-microsoft-standard-WSL2`）通过 `doctor`（`/dev/fuse` R/W + `bwrap`）与 `storage`（共存 WSLg 并拒绝 `/mnt/wslg/distro` 只读路径）；委托 cgroup v2 权威端挂载至 AWS `/dev/fuse` 完成 10× 原子替换、`linux-inotify-mutation-v1`、外部覆写 `EAGAIN` 单路径隔离、跨 Mac Server `SIGKILL`（PID `64940`→`66495`）开放 FD 续写；`sudo` HTTP 403 + 审批 `bwrap` `RemoteExec`/`RemotePTY` + `__job-runner` `SIGKILL` 零孤儿；崩溃 `Intent` HTTP `409` 阻断与离线 `recovery`/`journal compact|reclaim` 重开写门禁（含 `wsl2-native-linux-filesystem-v1`）；**首次实测 WSL2 Debian 作为 `/dev/fuse` 客户端直接挂载 Mac APFS**（5× 原子替换 + `conflicts=0` + `watchFailures=0`）；Windows→WSL2 桥在 `workspace wsl inspect` 校验 `9p` DrvFS 并对开启 Windows interop 的发行版按契约 fail-closed 拒绝。[R08 五环境闭环验收](./2026-12-08-cross-platform-5env-r08.md) · [WSL2 历史记录](./2026-12-07-wsl-workspace.md) |
| D10 | R08 | Ubuntu Desktop/MacBook 权威端 | 闭环（限定范围） | 结合 12-08 R04/R05/R06（79/79 PASS）与 **12-08 R08 同基线（`2dade32ba`）实体 `MacBookPro12,1`（Ubuntu Linux 7.0 x86_64 `ext4`）双角色全量实测（3/3 PASS）**：权威端委托 cgroup v2 挂载至 AWS `/dev/fuse` 完成 `0444` 只读对象、相对软链与越界 `EACCES`、5× 原子替换、`linux-inotify-mutation-v1`、外部覆写 `EAGAIN` 单路径隔离、`sudo` 403 + 审批 `bwrap` `RemoteExec`（`Linux x86_64` `/workspace`）与跨 Mac Server `SIGKILL`（PID `70589`→`72959`）开放 FD 续写；**首次实测实体 Ubuntu Desktop x86_64 作为 `/dev/fuse` 客户端直接挂载 Mac APFS**（10× 原子替换 + APFS 仅大小写重命名 + 跨 Mac Server `SIGKILL` PID `72959`→`73622` 开放 FD 续写与零残留）；多 Agent 长跑归属 R07/R17。[R08 五环境闭环验收](./2026-12-08-cross-platform-5env-r08.md) |
| D11 | R04/R08 | Linux nsfs mountinfo 修复 | 闭环 | 24e2d4e9：AWS ARM64、实体 Ubuntu MacBook x86_64 实际 ext4 与 nsfs；三项 writer recovery 通过；新增 3 项 opaque-root 回归在 AWS ARM64 原生执行 PASS；不等于 WSL2 原生验收 |
| D12 | R04/R16 | 真实大仓库/多 Agent 并发/冲突 | 局部 | 12-06 通过 6 并发无批量写者 1200→1320、外部等长改写冲突保护、270 次并发原子替换及真实 `git` 仓库工作流 + `git fsck --full`；大型真实代码仓（如 Shalou）多 Agent 长跑待续 |

## E — RemoteExec/PTY

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| E01 | R06 | 结构化远程执行、真实目标 cwd | 闭环（限定范围） | 12-08 四物理机实测（Mac ARM64 SBPL、AWS ARM64 / Ubuntu x86_64 委托 cgroup v2 + `bwrap` `/workspace`、Windows 11 x64 + 12-07 WSL2 Debian）：审批门禁、`RequireStructured` 策略拒止（`403`）、宿主凭据剥离、Journal 幂等/冲突（`409`）与封存重提拒绝（`409`）全通过；隔离 Server + SSH 转发口径（[R06 闭环验收](./2026-12-08-remoteexec-pty-r06.md)） |
| E02 | R06/R17 | 持久 PTY/attach/恢复/fencing | 闭环（限定范围） | 12-08 实测：Mac ARM64 租约 PTY 拒绝无租约 I/O（`capability_not_allowed`）、围栏并发抢占与旧 gen 1（`409`）、序列幂等/冲突、`40x120` resize 与真实 Server 重启续接同一 Shell PID（`1257`）；AWS ARM64 与 Ubuntu x86_64 原生 `aih workspace pty attach-init/input/read/resize/status` 持久化检查点跨 Mac Server 重启续接同一 `bwrap` Shell 且 `cancel_owned` 零残留；WSL2 Debian 12-07 实测通过；物理断电/休眠另属 R17（[R06 闭环验收](./2026-12-08-remoteexec-pty-r06.md)） |
| E03 | R06 | Native host runner lifecycle v2 | 闭环（限定范围） | 12-08 四物理机真实独立 `__job-runner` 强杀崩溃恢复全通过：Mac `SIGKILL` PGID 清理、AWS ARM64 × 3 轮与 Ubuntu x86_64 × 3 轮 `SIGKILL` cgroup 清理（删除 cgroup 目录、槽位回收）、Windows 11 `TerminateProcess` 强杀后 `KILL_ON_JOB_CLOSE` + `recoverWindowsRunnerCrash` 清零，全部落盘 `FamilyConfirmed: true`；整机掉电重启另验（[R06 闭环验收](./2026-12-08-remoteexec-pty-r06.md)） |
| E04 | R06/R18 | Linux cgroup 与 macOS 进程隔离 | 闭环（限定范围） | 12-06 收紧 macOS SBPL 与 Linux 环境变量剥离；**12-08 补齐 Linux cgroup 崩溃清理真机压测与 SBPL 负例**：AWS ARM64 与 Ubuntu x86_64 未委托 cgroup 均拒绝 `403`，委托 `systemd-run --user --property=Delegate=yes` + `bwrap` 完成 6 轮独立 `__job-runner` `SIGKILL` 崩溃清理（`cgroup.kill`、`cgExists=false`、0 孤儿、0 `bwrap`/`pty-scratch` 残留）；Mac SBPL 实测阻断越界读取（`Operation not permitted`）与凭据零透传（[R06 闭环验收](./2026-12-08-remoteexec-pty-r06.md)） |
| E05 | R06/R08 | Windows Job Object/WSL guest 进程族 | 局部 | 12-08 修复 `native_windows.go` ConPTY `UpdateProcThreadAttribute` 非指针句柄（三端 `go vet` 零告警），在 Windows 11 x64 Build 26300 实测 3 轮 ConPTY 输入/resize/关闭保活、Named Job Object 3 进程树在 `interrupt_job`/`timeout`/强杀 `__job-runner` 三路径全清零且 `FamilyConfirmed: true`，以及 `--isolated-pty` 缺 `--wsl-distribution` fail-closed 拒绝；结合 12-07 WSL2 Debian 实测。Windows→WSL2 桥（受发行版 interop 配置限制）与整机异常重启另验（[R06 闭环验收](./2026-12-08-remoteexec-pty-r06.md) · [WSL2 实测](./2026-12-07-wsl-workspace.md)） |
| E06 | R06/R07 | Hook install/recover/retire | 局部 | AGY live hook 清理 + 12-06 多 Harness 启动适配（`3b164e07a`）；全 Harness 崩溃/升级矩阵待续 |
| E07 | R05/R06/R18 | 权限 broker/隔离执行/非受管竞争 | 闭环（限定范围） | 12-08 完成持久化 SQLite `permissionbroker`（R02/R06，`RequireStructured` HTTP 403 + 四物理机不可变审计）与实时 `WriteConflictTracker` 全平台接入闭环（R05）：`conflict_tracker.go` + `BeginInFlightMutation` 在途写保护 + `MountWatchEvent` `origin`/`quarantined` 归因 + `GET`/`DELETE .../conflicts` 对账接口；Mac ARM64（RemoteFS/RemoteExec/隔离 RemotePTY 归因 + 外部并发覆写单路径隔离且兄弟文件不受影响）、AWS ARM64 `ext4`、Ubuntu x86_64 `ext4`、跨机 Mac↔AWS `/dev/fuse`（0 误隔离）与 Windows 11 NTFS（大小写不敏感 `Managed.txt` vs `managed.txt` 隔离与小写清除）四物理机全过；隔离 Server + SSH 转发口径，WebUI 冲突展示随 J03 续进（[R02 验收](./2026-12-08-workspace-connector-r02.md) · [R06 验收](./2026-12-08-remoteexec-pty-r06.md) · [R05 验收](./2026-12-08-remotewatch-r05.md)） |

## F — Agent/Harness 协作（关联工作线）

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| F01 | R07 | Provider-neutral workspace/harness | 闭环（限定范围） | `HarnessRegistry` + 6 个原生 Linux `/dev/fuse` 适配器（AGY、Codex、Pi、DSH、Claude、OpenCode）共用 `NativeWorkspace` / `AuthorityTerminalHost`；**12-08 修复 Pi 1.4 `--tools`/umask 与 DSH 扁平依赖/`session/list` 后**，AWS 上 4 款原生适配器（AGY 1.5.20、Codex 0.174.0、Pi 1.4.0、DSH 0.2.1-rc.5）已在真实 Mac APFS 项目完成跨机非 Mirror 开发闭环（R03 + R07 Suite 1 5/5 PASS）；长尾 Harness 另计。[R07 闭环验收](./2026-12-08-multi-harness-r07.md) |
| F02 | R03/R07 | AWS AGY→Mac 原生开发 | 闭环（限定范围） | 12-08 修复 `hook_lifecycle_linux.go`（空父目录 `rmdir` 刷新最新元数据）、`session_linux.go`（WAN 零 TTL FUSE 默认握手 300s）与 `hub.go`（共享 WebSocket 取消竞态）后，AWS 真实 `AGY 1.5.20`（`acct_0ea957d4866d74953fcd`，`gemini-4-neon-low`）经 `/dev/fuse` 改写 Mac APFS C 工程并经 `.agents/hooks.json` + 人工 `APPROVE` 在 Mac 编译运行出 `Mach-O 64-bit executable arm64`（`AGY-CANARY-0A66B13D7F mul_add=47`、`Darwin arm64`）、第 2 轮 `touch denied_marker.txt` 经人工 `DENY` 阻断、`/exit` 退出码 `0` 且 `.agents/` 完整卸载、`conflicts=0`、`broker_audit=3`、`watchFailures=0`；隔离 Server + SSH 转发口径，长跑与性能对照归属 R16/R17。[R03 闭环验收](./2026-12-08-aws-agent-mac-dev-r03.md) |
| F03 | R07 | Codex native App Server | 闭环（限定范围） | 结合 12-07 首验与 **12-08 R03 Suite 2 实测**：AWS `Codex 0.174.0`（`gpt-6.2-sol`）在同一 Mac APFS C 工程上接力 AGY 开发并生成第 2 个 Darwin ARM64 Mach-O（`Turns=1`/`Dirty=False`），在真实重启 Mac `aih-server`（PID `22936`→`29203`）并写入新 Mac 文件后，全新 AWS Codex 进程 `--codex-resume` 精确续接、回忆首轮标记并生成第 3 个 Mach-O（`Turns=2`/`Dirty=False`/`rollout_sha_match=True`/Mac `git fsck` RC=0）；断电中止归属 R17。[R03 闭环验收](./2026-12-08-aws-agent-mac-dev-r03.md) · [AWS Codex 回执](./2026-12-07-codex-native-fuse.md) |
| F04 | R07 | Pi/DSH/Claude/OpenCode 原生远程工作区 | 闭环（限定范围） | 结合 12-07 Mac `OpenCode 2.4.2`（9/9 上游 HTTP 200、权限拒绝预检与跨进程恢复）与 `Gemini CLI 0.72.0` 实机回执，**12-08 修复 4 处 Linux 原生适配缺陷（`af5d58465`）并完成 AWS↔Mac APFS 实机闭环（Suite 1 5/5 PASS，20/20 HTTP 200）**：AWS `Pi 1.4.0`（`PI.1` 改写 `app.py` + `APPROVE` 跑出 `Darwin arm64`，`Turns=1`/`digest_match=True`；`PI.2` Mac Server 重启 PID `16409`→`17139` 后 `--pi-resume` 续接，`Turns=2`）与 AWS `DSH 0.2.1-rc.5`（`DSH.1` 共用同一 Mac 项目保留 Pi 令牌并写入 `DSH_1`，`SessionID=0edfa6c0-...`；`DSH.2` `--dsh-resume` 续接、输出全部 4 令牌并实测人工 `DENY` 阻断 `touch denied_dsh.txt`）；同时 Mac `Claude Code 2.1.337 --print` 经临时代理真实读取哨兵通过；长尾 Harness 与物理断电另计。[R07 闭环验收](./2026-12-08-multi-harness-r07.md) · [OpenCode 实机回执](./2026-12-07-opencode-native-resume.md) |
| F05 | R07 | 跨 Agent mailbox/ACK/幂等/持久/Canonical | 闭环（限定范围） | 结合 12-06（13 Harness + Windows 路径）与 12-07（Pi↔DSH 真实模型重复调用零重复、4 条全 ACK），**12-08 完成 5-Harness 协作室与跨机 Ubuntu `canonical-bridge` 全流程实测（Suite 2 `F05.1` PASS）**：`pi`/`dsh`/`claude`/`codex`/`codebuddy` 5 成员入房、`watch-pi`/`watch-dsh` 2 条在线租约、非绑定 `aih collab mcp` 冒充原生绑定成员被 fail-closed 拒止、`mcp-live` 重复 `request_id` 幂等返回同一 `msg_id`、`collab_reply_ack` 原子回执，以及 Mac→实体 Ubuntu Desktop x86_64 隔离 `aih-server` `canonical-bridge` 投递在刻意切断 SSH 隧道后 fail-closed 退出（`rc=1`）、重连重投返回 `duplicate=true`（同 `queueId`/`commandId`、Ubuntu 队列仅 1 项）；隔离 Server + SSH 转发口径。[R07 闭环验收](./2026-12-08-multi-harness-r07.md) · [原生会话验收](./2026-12-07-harness-matrix.md) |
| F06 | R07 | 真实 BYOK 多 Agent 推理 | 闭环（限定范围） | 结合 12-06/12-07 实测与 **12-08 R07 Suite 1 + Suite 2 `F06.1` 全过**：Gateway OpenAI 协议 `claude` #25（`deepseek-v4.1-flash`）、`codebuddycn` #1（`glm-5.3-flash`）、Anthropic `/v1/messages` 协议均返回 HTTP `200` 精准哨兵；真实 `Claude Code 2.1.337 --print`（Anthropic 协议 `Read` 工具）、本地 `Pi 1.4.0 --print`（`codebuddycn` `glm-5.3-flash`）、AWS `Pi 1.4.0` 与 AWS `DSH 0.2.1-rc.5`（20/20 HTTP 200）、以及 R03 AWS `AGY 1.5.20` 与 `Codex 0.174.0` 全部完成真实模型推理与工具执行。[R07 闭环验收](./2026-12-08-multi-harness-r07.md) |
| F07 | R07/R17 | Thinking-on/无签名/Gateway 重启 | 闭环（限定范围） | **12-08 修复 OpenAI Chat Completions SSE 模式下 `thinking_continuity` 在写出 `[DONE]` 后落库被客户端断连取消的竞态（`af5d58465`）并完成实机 `SIGKILL` 验收（Suite 2 `F07.1` PASS）**：隔离 `aih-server`（PID `28057`）工具回合 Turn 1 在 `[DONE]` 前持久化 `thinking_continuity`（`reasoning_len=142`、`tool_calls=1`、SQLite `rows=1`），真实 `SIGKILL` 并重启新实例（PID `28257`）后 Turn 2 HTTP `200` 准确复述 `VAULT-96BD5D4BDE`（`rows=2`），且非法 scope / 缺 `X-Account-Ref` / `X-AIH-Chat-Reasoning: none` 冲突 3 项负例均 fail-closed 返回 HTTP `400`；限定于显式绑定账号的 `deepseek-unsigned` 模式。[R07 闭环验收](./2026-12-08-multi-harness-r07.md) |
| F08 | R07/R17 | 会话压缩/持久恢复/跨设备消息 | 闭环（限定范围） | 结合 12-07 Pi 手动/自动压缩新范围恢复（17/17 HTTP 200，原进程/重启/分支切换/取消）与 DSH/CodeBuddy 国内外版重启回执，**12-08 补齐跨物理机持久化会话恢复与跨设备队列交付实测**：AWS `Pi 1.4.0` `--pi-resume` 跨 Mac Server 重启（PID `16409`→`17139`）校验 SHA-256 摘要一致并回忆首轮令牌（`Turns=2`）、AWS `DSH 0.2.1-rc.5` `--dsh-resume` 经 `session/list`+`session/resume` 精确续接同 ACP 会话（`Turns=2`）、R03 AWS `Codex 0.174.0` `--codex-resume` 跨 Mac Server 重启（`rollout_sha_match=True`），以及 Mac→Ubuntu Desktop 跨设备 `canonical-bridge` 断链幂等续投。[R07 闭环验收](./2026-12-08-multi-harness-r07.md) · [原生会话验收](./2026-12-07-harness-matrix.md) |
| F09 | R07 | 完整 Agent UI、拓扑及可观测 | 闭环（限定范围） | 结合 12-07 Chrome 租约归零/防切房竞态复核，**12-08 完成 5-Harness 协作室管理 API 与无头 Chrome 全量审计（Suite 2 `F09.1` PASS）**：`/rooms`、`/topology`（5 节点、5 边）、`/messages`（5 条）、`POST /ack`（操作员确认 `#6`）全返回 HTTP `200`；真实无头 Chrome 访问 `/ui/projects/office` 切换至 `协作拓扑` 并截图留证，5 成员、2 条在线租约、5 条边与 ACK 延迟、5 条邮箱账本完整渲染，视觉约束零违规（`alertCount=0`、`thickLeftBarCount=0`、`runtime_exceptions=0`、`collab_network_failures=0`）；大规模长跑归属 R17。[R07 闭环验收](./2026-12-08-multi-harness-r07.md) · [断线与房间切换](./2026-12-07-native-harness-reconnect.md) |

## G — 性能

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| G01 | R16 | IPv4 UDP RTT 与丢包吞吐基线 | 局部 | Mini→Book RTT median9.85/P95 87.11ms；反向9.09/81.39ms；各20/20；短时2秒档位非链路极限 |
| G02 | R16 | 非对称吞吐根因 | 局部 | 原设备改走已登记 SSH/TCP 路径后，Mini→Book 单向三轮中位 68.122 Mbps，反向 5.626 Mbps。旧公网 UDP 的同路径根因仍待复测。[双向实测](./2026-12-07-reliable-throughput.md) |
| G03 | R16 | QUIC/TCP 可靠吞吐、双向及并发 | 局部 | 9 组物理机 SSH/TCP 共 12 条方向流、1,296,678,912 字节，保留 30 秒计分窗及 CPU、RSS、RTT、重传。来宾两条私网的三个 QUIC 文件作业覆盖双向中途换址，另三次 QUIC/TCP 同时分块，接收盘与 HTTP 下载逐字节一致。Windows→Book 的原生 HTTP/3 在入站策略处被拒，广域 QUIC 吞吐待验。[传输测量](./2026-12-07-reliable-throughput.md) |
| G04 | R16 | QoS/自适应拥塞/背压 | 局部 | Fabric weighted/bulk 有局部实现；真实广域网多业务相互干扰与控制 |
| G05 | R16 | 多路径聚合及独立故障域 | 局部 | 多lane/weighted/分片回退已验部分；独立物理路径、聚合增益、动态权重 |
| G06 | R16 | VS Code Remote SSH 同条件对照 | 局部 | 12-06 已完成 AWS FUSE 挂载与同链路 Mac↔AWS SSH ControlMaster 真实对照：`aih bench fs` 零 TTL FUSE `statCold` p50 `2238ms`/p95 `2556ms`/p99 `2622ms`、`2MiB` W=`0.087`/R=`0.031 MiB/s`（并发遇 WS 断连 15.3s 安全 `EIO`），SSH ControlMaster `stat` p50 `621.65ms`、W=`0.317`/R=`0.535 MiB/s`；**如实结论：实验性零 TTL FUSE 尚未超越 SSH/VS Code Remote SSH**。 **12-07 复核。** 已取得官方 VS Code Remote-SSH 与 AIH 的同机同盘对照、六种三方读取顺序和独立字节校验。二进制读减少 SSH 传入字节 24.99%；小文件编辑另存中位耗时上升。随后在 AWS 的同一个官方 VS Code 客户端、同一 Mac APFS 权威端完成 18 对操作。官方 Remote-SSH 逐对更快，编辑保存 P50 为 2.185 秒，FUSE 为 18.214 秒。随后六组配对中，打开写句柄由 3 次往返降到 1 次，完整编辑保存 P50 从 17.086 秒升至 17.769 秒。PTY 和 QoS 仍待验。[配对性能数据](./2026-12-07-performance.md) |
| G07 | R16 | Tailscale/FRP/WireGuard/SSH 性能对照 | 局部 | 12-06 完成 Mac↔Ubuntu TCP（`96.87 Mbps`）与 Mac↔AWS TCP（`9.01 Mbps`）基线；完整 Tailscale/FRP/WireGuard 同端点对照待 H04/B06 |
| G08 | R16 | 网络路径/业务延迟遥测 | 局部 | 12-06 实装统一遥测注册表与 `aih bench fs/net` CLI（`efc641c76`），已输出真实 p50/p95/p99/SHA-256 报告；全业务长跑聚合面板待续 |

## H — 安全

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| H01 | R10/R18 | 主机/节点 pin、拒绝不可信路径 | 局部 | SSH/Fabric mTLS、scope/epoch/revoke 负例；**12-09 补验**四物理机错误 NodeID 引脚（`network_identity_mismatch`）、未信任第三方（AWS）、线缆级服务作用域越权、Fake-IP `198.18.0.5`、SSRF `CONNECT 127.0.0.1` `403` 及多活跃流撤销持久化；生产级跨全 transport 分布式撤销仍属 R18。[R10 闭环验收](./2026-12-09-network-fabric-r10.md) |
| H02 | R10 | 凭据不跨备用地址/明文/重定向 | 闭环 | 指定 C01/C02/D01 隔离门禁 PASS；不等于所有业务安全 |
| H03 | R18 | 签名插件、篡改及恢复隔离 | 局部 | 12-06 实装 `AIH_REQUIRE_SIGNED_PLUGINS=1` 强制签名策略与防吊销密钥静默恢复（`acdd3f096`、`5149e6d0c`）；隔离 Server 实测无签名包在 `/install` 与 `/install-upload` 均拒绝 HTTP 400（`plugin_signature_required`），Ed25519 信任密钥签名包接受 HTTP 200（`status:signed`）；生产全量旧插件重签迁移待续 |
| H04 | R13/R18 | WireGuard 实际握手/Cloudflare origin | 局部 | 12-07 AWS 公网与回环 origin 的 522 字节回执一致，隧道请求计数增加一次。Ubuntu 来宾两个隔离 peer 原生 UDP 握手成功，AIH 双向 IPv4/IPv6 探测与收发计数均已核对。登记设备的生产 WireGuard 对端仍待验证。[握手与 origin 实测](./2026-12-07-overlay-inventory.md) |
| H05 | R10/R18 | E2EE/证书轮换/CA 生命周期 | 局部 | 12-06 补齐 SIGHUP CA 热重载（`acdd3f096`）与既有叶证书热换；正式自动续期/生产 CA 治理待续 |
| H06 | R18 | 资源限额、抗耗尽、重放和审计 | 局部 | 12-06 新增 `RateLimiter` 与脱敏 `SecurityAuditLogger`（`efc641c76`）并修复 `WriteConflictTracker` 与 `prflx` 限额（`5149e6d0c`）；长期 DoS 压测待续 |
| H07 | R18 | 独立安全审查、生产权限/回退 | 闭环（代码审查） | 12-06 独立安全与架构审查员完整审阅全部代码与安全边界，20 项发现（2 CRITICAL / 4 HIGH / 7 MEDIUM / 7 LOW）在 `5149e6d0c` 全部修复并连同 `5d0988e2d`/`a73401e1c`/`4d694c516`/`06270f4f6` 复审确认 **FINAL VERDICT: `APPROVE`**；生产发布变更审批仍由管理员执行 |

## I — 恢复与长期稳定性

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| I01 | R17 | transport 重连/路径中断 | 局部 | SSH故障注入、原生reverse close恢复、Fabric fallback；公网 P2P 与物理断网 |
| I02 | R17 | session/传输恢复、幂等/无重放 | 局部 | durable receipts/journal/lease/ACK；Journal close/reopen 的 Intent/Ambiguous/Committed 安全回归通过；in-flight 真实任务断网及跨机 mutation 响应丢失恢复仍待验；Linux FUSE 客户端 fake-authority lost-response 单测已新增并随 PR #32 合并；Linux 原生 Test/Race/Vet PASS；Mac M4 authority helper-process exit/reopen + race×3/vet PASS；PR #37 Connector MutationOutcome writable/read-only/missing lease dispatch test/race/vet PASS；before-Finish crash-window 独立进程恢复 + race×3/vet PASS；Connector/Hub/WebSocket loopback lost-response 独立进程 E2E：Outcome 恢复、同 ID 不重放、payload 冲突拒绝（Mac full/race、目标 race×3、runtime/vet PASS；Linux/Windows cross-build PASS；PR #42 最终 head 原生 Linux/Windows CI PASS；新增 Server/Hub pending-RPC process-exit/restart E2E（Mac M4 Race×5、adapter full Test/Race、runtime/vet、cross-build PASS；PR #45（`ec887f4`）已合并；原生 Windows/Linux package tests、Linux race/build/vet PASS） |
| I03 | R17 | Gateway/Hub/Agent/Connector crash | 局部 | 隔离重启与进程所有权有证据；AWS systemd user service 已启用 `Restart=always`，Journal close/reopen、authority helper-process commit/lost-response、before-Finish crash-window，以及 Connector/Hub/WebSocket loopback helper-process 在 commit 后 response 前退出、recoverable re-enroll 与 Outcome 恢复 E2E 已通过 Mac M4；PR #42 最终 head 原生 Linux/Windows CI PASS；新增独立 HTTP/Hub Server 子进程在 mutation commit 后、response frame 前被强制终止，SQLite Store 重开、Connector recoverable re-enroll 与 Outcome 恢复 E2E（Mac M4 Race×5、adapter full Test/Race、runtime/vet、cross-build PASS；PR #45（`ec887f4`）已合并；原生 Windows/Linux package tests、Linux race/build/vet PASS）。尚未对生产 AWS Server/FUSE 部署做 crash injection；跨设备 kill/重启/re-enroll、状态恢复与持久会话仍待验 |
| I04 | R17 | Wi-Fi/网络切换/睡眠/地址变更 | 局部 | Ubuntu 来宾双私网切换三次后 Connector 自动重连，原 FUSE FD 经一次约 10 秒读超时继续可读，前后写入经权威盘核对。另三次换址时原 QUIC 文件连接均收齐 17 块，覆盖双向。另核对 IPv6 TCP 新作业及分块重分配。物理 Wi-Fi、睡眠、IPv6 地址迁移、真实公网 NAT 与 Agent 任务待验。[工作区网络切换](./2026-12-07-workspace-network-change.md) / [QUIC 文件](./2026-12-07-reliable-throughput.md) |
| I05 | R17 | 24h/48h soak | 运行中（三窗零失败门槛均已失败） | 三个独立窗口于北京时间 12 月 7 日 00:39:52、01:03:22、09:42:12 开始。原窗与第二窗已完成 12 小时双盘核验（679/721、673/721 成功，成功轮 1,358/1,346 文件物理零错配）；截至 20:14 CST 分别累计 1,134/42 与 1,104/48（自 10:44 后连续 574/571 轮零失败、无漏轮无重启）。第三窗序号 0–199 成功 198/失败 2，序号 200 起因观察脚本 `relay.py` `tail -c 4096 connector.log` 滚过首行 socket 记录报错（产品 `ssh-link` 23/19 代与原 Workspace/Connector 均在线存活），历史失败保留记录。三窗继续按原时钟运行至 24/48 小时检查点。[三机观察与 12 小时盘检](./2026-12-07-soak.md#12-小时盘检与晚间实况复核2014-cst) |
| I06 | R17 | 数据持久化/备份/灾难恢复 | 局部 | 12-06 实装 `aih backup snapshot/verify-snapshot/restore-snapshot`（`VACUUM INTO` + SHA-256 manifest + 路径/符号链接/驱动器号校验，`acdd3f096`、`5149e6d0c`），实机验证快照、校验、篡改拒绝与预备份恢复 PASS；12-07 修复预演实际写入、目标目录参数与恢复写入锁。Mac、Windows 真机校验通过。磁盘写满及第二个库替换失败时，原库与日志可以保留或恢复。专属 Ubuntu 虚机在第二库重命名后强制断电，重启后原快照续跑，原备份摘要保留，服务健康 200。Mac、Windows 也均成功续跑四项。在线备份和启动配置跨过完整恢复时已能检测并拒绝。修复快照发布后，八进程并发创建、强停、冷启动共校验 32 项。生产物理机与整站切换待验。[离线恢复实测](./2026-12-07-snapshot-restore.md) |

## J — 产品化

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| J01 | R08 | 四平台编译 | 闭环 | 12-06 按 `06270f4f6` 完成 Darwin arm64、Linux arm64、Linux amd64、Windows amd64 四平台 `aih` + `aih-server` 编译并记录 SHA-256；AWS Linux 7.0 与 Windows 11 原生回归全过 |
| J02 | R08 | 真机平台矩阵 | 闭环（限定范围） | 12-08 同基线（`2dade32ba`）四平台五产物在全部 5 套真实环境完成 `aih doctor --json` 与角色矩阵实机复验（18/18 PASS）：Mac mini M4（`10/2/0`，精确分辨空 Home `warn` 与实时 `pid=73622`，APFS + `sandbox-exec`）、AWS ARM64（`8/4/0`，`/dev/fuse` + `bwrap`）、Ubuntu Desktop x86_64（`9/3/0`，权威端 + `/dev/fuse` 客户端双角色）、Windows 11 Build 26300（`8/4/0`，`WinFsp.Launcher running` + `wsl.exe ready` + NTFS 权威端）、WSL2 Debian 13 x86_64（`9/3/0`，权威端 + `/dev/fuse` 客户端双角色）；macOS 与 Windows 执行 `workspace native --mount-only` 明确 fail-closed 退出 1；五端零残留。[R08 五环境闭环验收](./2026-12-08-cross-platform-5env-r08.md) · [平台诊断](./2026-12-07-platform-diagnostics.md) |
| J03 | R01/R10 | WebUI 路径状态/主机/配置/监测 | 局部 | 12-06 升级全部远程/Fabric/Proxy/协作页面并对齐严格 API 契约（`a1942a70c`、`5149e6d0c`）；12-07 完成执行目标页与 Connector 终端双页并发关闭实测；12-08 完成 `/ui/ssh-hosts` 与 `/ui/projects/office` `[协作拓扑]` 无头 Chrome 视觉审计；**12-09 补验**无头 Chrome 访问 `/ui/toolkit?panel=network-access`（`FabricTopologyPanel` + `FabricSessionDashboard`）真实渲染本机 NodeID、已信任/已撤销节点、`tcp-endpoint`/`quic-endpoint`/`peer-relay` 路径证据与 42 ms 探测采样（`alertCount=0`/`thickLeftBarCount=0`/`jsExcs=0`/`fabricNetworkFailures=0`，见[R10 闭环验收](./2026-12-09-network-fabric-r10.md)）；其余页面全交互长跑待续 |
| J04 | R18 | launchd/systemd/Windows SCM 常驻及开机 | 局部 | 12-06 补齐 Windows SCM、Linux linger 与多角色 autostart 渲染器/代码（`acdd3f096`）；生产宿主机实际开机服务注册需管理员显式授权，未越权执行。 **12-07 四机复核。** AWS 与 Ubuntu Desktop 的用户服务已 enabled/active 且 Linger=yes；Mac 使用 GUI LaunchAgent，Windows 使用交互登录任务，四机健康请求成功。修复空数据目录首次自举后，独立 Ubuntu 虚机强制停机、冷启动，在零登录会话下 5.036 秒返回 200，先于首次 SSH。同一虚机的 Connector 连续三次冷启动保持原工作区身份，第三次在零登录会话下 3.914 秒完成 4 KiB 读写与回读。Clipboard 中继冷启动后 3.920 秒解密停机前的消息，首次 SSH 为 4.438 秒。无头接收端经用户服务解密 183 字节。Mac GUI 中继连续两次终止后在 5.087、5.101 秒恢复，第三次用尽额度后停止。物理机断电与 Mac/Windows 登录前常驻待验。[现有开机注册与进程](./2026-12-07-autostart.md) |
| J05 | R18 | 生产升级/迁移/回滚 | 局部 | 12-06 实装 `aih install rollback`（含 `QuickCheckSQLite` 校验，`acdd3f096`、`5149e6d0c`）与 DR 快照恢复；实体 Ubuntu 的独立安装目录完成官方 1.0.6 → 1.0.16 → 1.0.6。修复活动回滚点被默认清理后，真实 Server 留下 1 个可用事务，回滚保留升级前后数据库见证。Mac 用固定源码重建的完整发行包 1.0.16 → 1.0.17-rc.1 → 1.0.16 → 1.0.17-rc.1，四次健康检查均为 200。Windows 普通用户用官方 x64 SFX 完成 1.0.0 与 1.0.17-rc.1 的双向安装和数据复核。正式生产切换演练待续。[Mac 与 Ubuntu](./2026-12-07-install-rollback.md) · [Windows 发行包](./2026-12-07-windows-package-lifecycle.md) |
| J06 | R18 | 文档/CLI/用户操作/诊断 | 局部 | 隔离与常规 Home 的 doctor 在实体 Mac、AWS 和 Windows 上复核，能区分同机其他服务与本目录的存活进程。Windows 查询 WinFsp 权限不足时报告无法查询，具备查询权限时报告实际运行状态 4。[五环境诊断](./2026-12-07-platform-diagnostics.md) |

## K — 工程交付

| ID | 原始需求 | 项目 | 状态 | 证据/剩余门禁 |
|---|---|---|---|---|
| K01 | R09 | PR12 SSH 合并/CI | 闭环 | 4c5373a6；合并前后 Go/Provider/Web 通过，后续源码版本另验 |
| K02 | R18 | 前端全仓 ESLint/tsc 技术债 | 闭环 | 12-06 `a1942a70c` + `5149e6d0c` 清零全仓 ESLint（901 errors → **0 errors, 0 warnings**）与 TypeScript（31 errors → **0 errors**），`pnpm build`（SW 215 files）PASS |
| K03 | R01–R18 | 统一总台账与证据 | 闭环（12-06 基线） | R01–R18 主线 + 本表完整 98 个历史实施编号（A01–K05）已于 2026-12-06 全量同步更新，证据归档 `.test-artifacts/r01-r18-delivery-20261206/` |
| K04 | R18 | Worktree/branch/artifact 清理 | 局部 | 12-06 清理全部远端与本地临时实测目录，保留 `.test-artifacts/r01-r18-delivery-20261206/` 证据与并行会话脏文件；12-07 接续任务已获统一条件清理批准。逐棵核对提交归属、工作区和进程占用后，已清理 R01、R16、Windows 原生验收、Connector UI、A08 及 R13（`aih-r13-return-*`）全部本任务临时树，并回收 OpenCode 与 R15 来宾临时目录、正常停止任务专用 Lima 虚机 `r18`；并行会话工作树及运行中三窗 soak 进程保持原状 |
| K05 | R18 | 最终版本全量回归与独立评审 | 局部 | 12-06 固定交付基线 `06270f4f6`：Mac M4 `go test -race`/`go vet`、AWS ARM64 Linux 7.0 真实 `/dev/fuse` `-race`、Windows 11 原生回归、Web lint/tsc/build、四平台构建与独立安全审查 **APPROVE** 全部完成；外部阻塞项（B06/H04/J04/I05）如实保留。 **12-07 复核。** 旧交付 4be6933ff 的 Provider 路径契约失败。952ebcbf8 修复后该提交三项远端 CI 通过。55732c0c7 的契约和 Web 通过，Windows 初始化工作区一例返回 stale_handle，重跑因后续主干工作流取消。Go 源码相同的后续提交 33400fcc7 已通过[跨平台 Go 回归](https://github.com/madou1217/ai_home/actions/runs/47676204390)，Windows 11 已复现并定位同级目录变化，修复 2e5ae7c7d 后三组各 30 次均成功，另有 14 项原生回归及产品登记。[Windows 实测](./2026-12-07-windows-ntfs-state-ancestor.md) [后续主干 Go CI](https://github.com/madou1217/ai_home/actions/runs/47677809291)。完整候选的最终放行仍待复验。[契约修复 CI](https://github.com/madou1217/ai_home/actions/runs/47674064494) · [Windows 首轮](https://github.com/madou1217/ai_home/actions/runs/47675474385/attempts/1) |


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


## 2026-12-06 R01–R18 全面并行开发、四物理机验收与独立审查同步

- 本轮交付覆盖全部 10 个工作包（P01–P10，代码基线 `0dfb8b36b..06270f4f6`），严格遵守不新建/修改测试文件、不触碰并行 C08 `internal/adapters/networkidentity/clipboard_*` 约束。
- 独立安全与架构审查员发现的 20 项问题在 `5149e6d0c` 全部修复，连同后续真实 Git/FUSE 缺陷修复（`5d0988e2d`、`a73401e1c`、`4d694c516`、`06270f4f6`）复审维持 **`APPROVE`**。
- K02（WebUI 全仓 ESLint 901→0、TS 31→0）、H07（独立代码安全审查）、J01（四平台构建）达到闭环；R01/R09/R14 达到限定范围已通过；其余 R02–R08、R10–R13、R15–R18 如实记录进展与剩余门禁，不越界拔高。
- 明确外部阻塞项保持原状：B06（AWS 协调器 3478 入站）、H04（WireGuard/CF 生产配置）、J04（宿主机开机服务注册权限）、I05（24/48h soak 与真实掉电）、B04（MacBook 公网 IPv6 可选非阻塞）。详见 [原始需求核对表第 19 节](./requirements-audit-2026-12-03.md#19-2026-12-06-r01r18-全面并行开发四物理机真机验收与独立安全审查)。

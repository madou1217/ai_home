# 实体设备双向可靠传输（G02 / G03）

## Mac mini 与 Ubuntu MacBook 的已登记 SSH 路径

2026-12-07 北京时间 03:11:08 至 03:18:29，使用原探针的两台机器完成 9 组传输，12 条方向流共落盘 **1,296,678,912 字节**。两端逐流核对文件长度和 SHA-256，全部一致。单独发送时，Mini → Book 的三轮中位数为 **68.122 Mbps**，反向为 **5.626 Mbps**。同时发送时分别为 **5.330** 和 **5.468 Mbps**。

| 接收盘统计 | 三轮各自 30 秒平均有效 Mbps | 1 秒有效 Mbps，P50 / P95 / P99 |
| --- | --- | --- |
| Mini → Book | 72.456 / 68.122 / 46.102 | 64.487 / 106.430 / 109.576 |
| Book → Mini | 5.539 / 5.626 / 5.627 | 5.759 / 6.289 / 6.319 |
| 同时，Mini → Book | 3.076 / 5.330 / 9.227 | 5.243 / 15.204 / 16.253 |
| 同时，Book → Mini | 5.468 / 5.451 / 5.574 | 5.276 / 6.243 / 16.744 |

Mac mini 是 `Mac16,10`，Ubuntu 通过 DMI 读到 `Apple MacBookPro12,1`。两端无线接口位于不同 IPv4 `/24`。通过 AIH 已登记并校验主机密钥的 OpenSSH 连接进行数据传输，两个方向各使用独立 TCP 连接。Mac 的 `nettop` 确认实际出口为 `utun4`，连接目标由本机代理映射到 `198.18.0.0/15`。Book 从物理 Wi-Fi `wlp3s0` 接收已登记 SSH 服务的连接。两条连接共用这一路径。

先用标准 SFTP 在两个方向分别传输 8 MiB 随机文件，核对 APFS 与 ext4 上的摘要。长测关闭 SSH 压缩，以同一个已验证的 8 MiB 随机文件循环作为数据源。系统 `cat` 和 OpenSSH 连续发送 40 秒，接收端用 `dd` 写入独立文件并执行 `fsync`。完整摘要按接收长度从源端数据独立计算。三轮轮换单向与并发的先后顺序，每条流排除前 5 秒，在接收机单调时钟上取随后 30 秒的实际文件增长量。表中 P50、P95、P99 对每行 90 个约一秒区间取最近秩。握手、最后排空与落盘均包含在另存的全程耗时里。

| 方向 | Mac SSH / Book sshd CPU，中位数，单核 % | Mac / Book 两个端点各自的峰值 SSH RSS，KiB | Book 侧平滑 RTT，P50 / P95 / P99，ms | Book TCP 重发字节，三轮合计 |
| --- | ---: | ---: | ---: | ---: |
| Mini → Book | 2.37 / 11.13 | 10,912 / 9,724 | 236 / 414 / 436 | 36 |
| Book → Mini | 1.17 / 0.67 | 1,472 / 8,416 | 2,898 / 3,101 / 3,190 | 0 |
| 同时，Mini → Book | 0.20 / 0.83 | 1,408 / 7,944 | 2,812 / 3,143 / 3,203 | 108 |
| 同时，Book → Mini | 1.10 / 0.50 | 1,472 / 8,416 | 2,948 / 3,136 / 3,177 | 330,840 |

Book 的 `ss -ti` 按专属 SSH 四元组读取内核 RTT、RTT 变化量与重传计数，统计仅涵盖 Book 所见 TCP 段。Mac 代理段有 11 条方向流覆盖完整计分区间，重发字节增量均为零，首条缺完整 Mac 段采样。两个方向同时发送时，Book 的反向 TCP 段观察到三轮合计 330,840 个重发字节。实际无线丢包率、运营商整段时延与 UDP 包间抖动仍缺独立测量。两套原 I05 观察器均持续运行，两个窗口的漏轮数保持为零，第二窗口期间另记一次失败。

12 月 3 日直接向两端公网映射发送的两秒 UDP 档位曾测得 Mini → Book 约 4.0–4.6 Mbps，逆向最高 79.91 Mbps。本轮同一 MacBook 通过已登记 TCP 入站可持续接收 46–72 Mbps，说明 4 Mbps 并非这台设备固定的接收上限。原探针与本轮的传输协议、代理、路由、时长均不同，旧 UDP 结果的非对称根因仍待在原路径上复测。[原 UDP 探针](./2026-12-03-p2p-macbook-macmini-probe.md)

本机原始回执位于 `.test-artifacts/r01-r18-reliable-transport-20261207/`。`pilot.json` 为 SFTP 双机摘要，`ssh-summary.json` 含逐流区间、资源和重传明细，`a1` 至 `c3` 的 JSONL 包含两端秒级原数；`run-transfers.py` 与 `summarize-ssh.py` 记录实际命令与统计规则。

## Windows 与 Ubuntu MacBook 的原生私网 HTTP/3 尝试

12 月 7 日北京时间 03:21 至 03:25，已登记 Windows 主机从活动以太网直达 Book 的 `wlp3s0`。两端位于同一 `/24`，内核均选择无网关的本地路由，双方邻居表中的 MAC 地址与对端实际网卡一致。Book 向 Windows 的 ICMP 应答和 Windows 向 Book 现有 SSH 端口的 TCP 建连都成功。这次业务流使用 Windows 与 Book 的物理局域网。

Book 在自己的私网地址和同一个随机高端口监听 TCP 与 UDP。任务目录内的 Ubuntu Nginx 1.28.3 启用了 HTTP/3、WebDAV 和 TLS 1.3，只允许已核实的 Windows 地址和任务 CA 签发的客户端证书。Windows 运行官方 x64 `curl 8.23.0_11`，归档 SHA-256 与发行页一致。客户端固定目标私网地址、任务 CA 和客户端证书，并关闭代理。[curl 官方 Windows 发行页](https://curl.se/windows/)

| 从 Windows 发起的操作 | Book 物理无线接口观测 | 客户端与应用结果 |
| --- | --- | --- |
| HTTPS / TCP | 一次 4 秒复查实收 3 个 SYN，未见 SYN-ACK | 首次 HTTP/1.1 GET 在 8 秒连接期限到期，curl 退出 28 |
| HTTPS / QUIC | 唯一的 HTTP/3-only 尝试实收 6 个 UDP 数据报，反向 0 个 | curl 退出 28，HTTP 状态 000，下载 0 字节 |

Book 的内核日志按两端地址、任务端口和 `wlp3s0` 匹配出 **9 条 TCP、6 条 UDP `UFW BLOCK`**。9 条 TCP 覆盖首次请求及后续连接复查，表中的 3 个 SYN 来自其中一次单独抓包。防火墙的默认策略拒绝入站。Nginx 访问日志为零，两种协议均在 TLS 建连前终止，因此本组没有可计分的吞吐或丢包率。此处确定的原因仅适用于这次私网入站；G02 的历史公网不对称、G03 的原生跨机 QUIC 吞吐与 G05 的多路径仍待验证。

任务 Nginx 和私网双协议监听均已退出，三台设备的临时目录、便携客户端与临时证书已清理。双向邻居、TCP 握手与 QUIC 抵达量分别见同一证据目录的 `lan-filter-observation.json`、`lan-udp-observation.json`，精确拒绝事件见 `lan-task-firewall-events.json`，清理验据见 `cleanup.json`。

## Ubuntu 来宾双私网的 QUIC 文件传输与地址切换

12 月 7 日北京时间 10:33 至 10:36，三个独立的 AIH 文件作业均在已确认 2/17 个分块时切换私网。两个方向都在原有 QUIC 连接上完成。每轮发送一个新的 8,388,652 字节 WAV 文件。接收端从自己的物化目录读取一次，再通过 WebUI 文件接口下载一次，两份数据都与源文件逐字节相同，且接收端都只出现一个对应条目。

| 轮次与方向 | 源地址变化，UDP 源端口保持不变 | 新链发送端观测到的 QUIC 短头 / 长头数据报 | 作业耗时 / 文件有效速率 | 源文件与两份接收数据的 SHA-256 前 16 位 |
| --- | --- | ---: | ---: | --- |
| 1，A → B | `10.219.31.1` → `10.219.32.1`，36427 | 1,531 / 0 | 5.147 秒 / 13.040 Mbps | `200e58e202c0e269` |
| 2，A → B | `10.219.31.1` → `10.219.32.1`，59057 | 1,460 / 0 | 5.315 秒 / 12.627 Mbps | `cca526b0c722d1a3` |
| 3，B → A | `10.219.31.2` → `10.219.32.2`，36804 | 1,416 / 0 | 5.180 秒 / 12.954 Mbps | `f48def755b856a1d` |

三轮都使用正式 `clipboard-bulk-job-start`，固定选择 `quic-mux`。切换前后作业 ID、接收节点身份和目标 UDP 地址不变。初始链路观测到 QUIC Initial，换源后双向继续传输短头数据报。产品回执每轮都是 `received`、1 条外层 QUIC 连接、17 个流和 17 个已确认分块，跨作业连接复用、已存分块复用及分块重分配计数均为零。第 3 个分块的确认在切换后 304–423 毫秒被状态轮询观察到。该结果覆盖内核换路后的 QUIC 地址重绑定。产品尚无主动选择两个 QUIC 接口并迁移既有连接的管理入口。

同一批次另以 3,145,772 字节文件检验 `adaptive-failover`。两端都明确为已配对节点启用文件传输服务。

| 开始作业时的网络状态 | 正式作业和接收结果 |
| --- | --- |
| IPv4 QUIC 使用第一条私网，IPv6 TCP 使用第二条私网 | 三轮均由 QUIC 确认 3 块、TCP 确认 4 块，重分配 0 块。两条接口各自观察到对应协议流量。 |
| IPv4 路由已撤掉，IPv6 TCP 仍可用 | 三轮均返回 `failed / receipt_not_confirmed`，原因是 `dial / channel_closed`，确认 0/7 块，接收端没有该条目。后两轮对原条目显式新建 TCP 作业，新的作业 ID 均在 TCP 上收到 7/7 个回执，接收盘和 HTTP 下载均与原文件一致。 |
| IPv6 TCP 的源地址已撤掉，IPv4 QUIC 仍可用 | 后两轮都在本次双模式作业内将 1 个尚未发送的分块重新分给 QUIC。产品将 TCP 标为不可用，1 条 QUIC 连接确认 7/7 块，接收数据一致。 |
| 同时选两条已注册、指向同一监听的 `quic` 和 `quic-mux` 候选 | 三轮均返回 HTTP 409、`network_path_not_registered_or_conflicting`。这个作业接口最多接纳两条不同传输模式的路径。 |

本轮使用 `4db3ffe2a` 的 Linux ARM64 Server。在同一 Ubuntu 24.04.4 来宾内，每轮创建两个网络命名空间、两对 veth、两个临时 Home 和独立的节点身份。只在各自回环管理口执行相互配对、`clipboard-bulk-authorize`、`clipboard-bulk-path-add`，用 WebUI 的 `POST /v1/management/webui/clipboard/items` 导入任务文件。路由切换时，两端把对端稳定 IPv4 地址的路由移至第二对 veth，再关闭第一对的 A 端。两条私网出口各限速 14 Mbps，以便在连续传输中观察分块。表中速率按原文件字节及产品作业起止时间计算。物理 Wi-Fi、真实公网 NAT、广域 QUIC 吞吐和原生多路径选择仍待验。CLI 的 `aih network probe-quic` 只交换 32 字节挑战。

原始 HTTP 回执、六份每包截取前 80 字节的 pcap、独立 `tcpdump` 复算、文件完整 SHA-256 和清理记录位于 `.test-artifacts/r01-r18-g03-quic-mobility/`。六个 Server 进程均正常退出，临时身份、接口、命名空间、流控和观察工具均已清理。来宾原来两个服务的 PID 和监听保持一致，健康端点在清理后均返回 200。

### 显式双路径作业遇到本机无路由时的改派（R13）

上述三轮记录保留了原版 `dial / channel_closed` 的结果。对同一私网条件的后续核验显示，原版 QUIC 在握手发包时由内核返回 `sendmsg = -1 ENETUNREACH`，管理端只得到通道关闭。独立的无载荷 UDP `connect` 在同一普通用户、同一目标地址下也立即返回 `ENETUNREACH`。

修订后，操作者明确选择 `adaptive-failover` 和两条已获准路径时，发送端在初始 QUIC 分块发出前用无载荷 UDP `connect` 向本机内核查询路由。只有内核明确返回网络不可达，才将该分块交给另一条选定的路径。适用模式为逐块 `quic`、任务内 `quic-mux` 和 `quic-mux-idle`。已取得的连接、跨作业共享连接、后续分块和已开始发送的业务均沿用原处理。

| 正式入口及独立对照 | 观测结果 |
| --- | --- |
| 发送端 IPv4 无路由，接收端另有已授权的 IPv6 TCP 路径 | A → B 和 B → A 各用三种 QUIC 模式传送新文件。六个 3,145,772 字节作业都沿用原作业 ID，TCP 收齐 7/7 块，每次仅改派 1 块。每个目标只产生一个文件条目，接收盘和 WebUI HTTP 下载都与源文件逐字节相同。两方向 `quic-mux` 文件的 SHA-256 分别以 `7a711e9f9cb84239`、`836dd6ef201e408a` 开头。 |
| 全新实例首次拨号无路由 | 目标 UDP 系统调用只有一次 `connect = -1 ENETUNREACH`，该作业未发送 QUIC 数据报。TCP 确认全部文件。 |
| 同一目标受任务私网的本地路由权限限制 | 内核返回 `connect = -1 EACCES`，随后原 QUIC 拨号也收到 `sendmsg = -1 EACCES`。作业为 `failed`，确认 0/5 块，改派 0 块，接收端没有文件条目。恢复该私网路由后，新作业正常收到 5/5 块。 |
| 其他调度、连接复用及授权撤销 | 双向的单路 fixed、两路 fixed 和普通 adaptive 在无路由时都沿用原拨号并失败。健康单路的一连接五流、共享连接建立及下一作业复用均没有额外的目标 UDP `connect`。两端分别通过正式入口撤销对端后，再次请求发送均在作业准入时返回 HTTP 409，接收端没有对应条目。 |

Linux 真机回执来自专用 Ubuntu 来宾，Windows 和 macOS 另做无载荷套接字对照。已登记 Windows 对缺少 IPv6 路由的文档地址返回 Winsock `NetworkUnreachable` 10051，两种回环地址成功。Mac 现有 IPv6 路由可用，两个回环及文档地址的 UDP `connect` 均成功。文件作业的双向结果取自 Ubuntu 的两个独立网络命名空间。候选 Server 已构建为 Linux ARM64、macOS ARM64 和 Windows x64，两个变更包通过 `go vet`。

`.test-artifacts/r01-r18-r13-route-choice/` 下的 `baseline.json`、`candidateA.json`、`candidateB.json`、`candidatePolicy.json` 保存原始回执和接收摘要。按私有 Server PID 与业务目标筛选的系统调用在 `syscall-evidence.json`，Windows 与 macOS 的系统结果另存于对应的 `*-udp-route.json`。

### 原 QUIC 路由恢复后的路径选择（R10 / R13）

在 `712abd4fb`（归档 SHA-256 `00ce0c46...`，Linux ARM64 Server SHA-256 `ef09bb17...`）的两次双向观测中，源端先撤掉指向已配对节点的 IPv4 路由，再提交同一设备的 QUIC（`gq-mux`）和 IPv6 TCP（`gq-tcp6`）路径。等 8,388,652 字节文件已有 2/17 块获得确认，才将原 IPv4 路由恢复到原接口、原地址。两次原作业均在 TCP 上收齐 17/17 块（各自仅改派 1 块），整个作业在原 QUIC 接口均观测到 0 个目标 UDP 数据报。路由恢复没有触发作业内重新探测、重放已确认分块或重新分配剩余分块。

| 恢复路由后发起的新操作 | 产品回执与接口流量 |
| --- | --- |
| 立即按 `health-preferred` 提交新文件（3,145,772 字节），候选顺序为 QUIC、TCP | 两次都依据 `recent-path-evidence` 选择 TCP，收到 7/7 块、QUIC 接口 0 报。此时路径健康缓存（TTL 60 秒）里 QUIC 为 `dial-unavailable`，TCP 为 `payload-confirmed`。 |
| 正向另起一次明确批准双路的 `adaptive-failover` 作业（6,291,500 字节） | 新作业距原作业结束 2.201 秒，立即在恢复的接口上出现新的 QUIC Initial（1,063 报、1 条连接、6 条流）。QUIC 确认 6 块、TCP 确认 7 块，重分配 0 块，两条路径均刷新为 `payload-confirmed`。 |
| 反向静默等待原 QUIC `dial-unavailable` 记录到期（实测 60.221 秒，空闲窗 0 报）后提交 `health-preferred` | 原 QUIC 记录到期后，TCP 的成功记录仍有效。该作业仍依据 `recent-path-evidence` 选 TCP 收到 7/7 块（QUIC 接口 0 报），并刷新了 TCP 的成功时间戳。 |
| 反向继续静默等待刷新后的 TCP 记录到期（实测 60.253 秒，空闲窗 0 报）后再提交 `health-preferred` | 两条健康记录均到期后，路径健康快照为空。新作业依据 `confirmed-order` 自动回到 QUIC（1 条连接、7 条流、1,059 个 QUIC 报、0 个 TCP 报），收齐 7/7 块并将 QUIC 记为 `payload-confirmed`。随后的显式双路作业（6,291,500 字节）恢复 QUIC 6 块 + TCP 7 块并发传输。 |

两轮共 8 个文件作业的接收端计数均为 1，HTTP 下载均为 200，接收盘与 HTTP 字节均与源文件 SHA-256 逐字节一致；空闲等待期间未产生后台探测流量，两组私网 Server 退出码均为 0 且无残留命名空间进程。该结果覆盖私网内本地路由恢复后的路径健康 TTL 行为；广域公网 NAT、物理 Wi-Fi 切换和公网协调器打洞仍受 B06/H04 边界约束。原始回执、构建信息与校验摘要位于 `.test-artifacts/r01-r18-r13-path-return/`（`build.json`、`forwardA.json`、`reverseB.json`、`verified-summary.json`）。

# Network Fabric P1 实施台账

Owner: Network Fabric 专项。P0 仍有迁移与真机验收门禁，P1 基础开发可独立验证，不上线。限定本任务路径。

| ID | 实施 | 状态 |
|---|---|---|
| P1-A | Node ID / 持久化 Ed25519 identity / trust CAS epoch | 已实现，本地真实 SQLite 验证 |
| P1-B | 双向 TLS 1.3 认证、service ALPN、ready ack | 已实现，本地真实 TCP 验证 |
| P1-C | 运行中本地 trust revoke / epoch 变更关闭连接 | 已实现，实测断开与拒绝重连 |
| P1-D | 用户确认配对、生产生命周期、单 manager 所有权、Windows 安全存储 | pending/confirm 本机管理 API、Darwin/Linux 独占租约及 manager 所有权实测；实验性本机 CLI 与有界前台 probe 生命周期已验证；Windows DPAPI/ACL/LockFileEx 源码及 amd64/arm64 交叉编译完成（真机待验）；正式生产 Server 生命周期、WebUI 待实施 |
| P1-E | Node/Service/Path Registry、统一 Dialer、真实 Adapter 路径证据与 Authorize 接入 | 内存候选注册、按服务查询、DialPath + TCP adapter + P0 Authorize 实现并真机本地验证；候选持久化与重启实测完成；自动发现及其他 adapters 待实施 |
| P1-F | 跨设备 mTLS / restart / revoke、隔离与资源限制、正式评审 | Manager pending/active 上限及关闭等待已实现，本地真实压力探针通过；跨设备、生产生命周期及独立评审仍待验 |

P2 现有传输协议适配 → P3 自主 P2P → P4 QoS/multipath → P5 业务迁移 → P6 生产验证，不能跳过前置契约。验证依据 spec，日志保留于 .test-artifacts。每个逻辑任务 scoped commit，禁止修改 peer 工作区。未取得独立 reviewer，仅明确记录 self-review；本轮不 push 或部署。

首个 P2 TCP 适配器已实现，只证明 socket endpoint，不宣称物理直连或 P2P。证据 path.log / mtls-race.log，未部署。

本轮持久化/配对/所有权：12 项真实探针 PASS，race detector 通过。未取得独立 reviewer，按 self-review/plan-check 记录，不部署。

P2 第二个适配器 SSH 已实现并通过真实本地 SSH/mTLS 4 项验证。P2 远程生产 resolver、真实跨设备/多跳、Tailscale/WG/FRP 与 Relay 待验收/实施。

实验性 aih network CLI 全量编译与真实双进程操作 10 项 PASS；尚未部署，非正式业务服务。

P4 基线：显式候选集合、短期连接健康记录、TCP 建连失败限定回退及 probe-any CLI 实现；不代表自动发现、持续健康采样、多通道或 QoS 已完成。

P2 Tailscale/WireGuard adapter 和 CLI 显式操作入口已落地，真实 Mac 负向 6 项及跨平台相关包编译通过；正向 overlay/mTLS、每 peer 路径证据、pluginhost 自动 resolver 仍待验。

P4 周期性明确候选健康探针与 probe-watch CLI 已实现并实测两周期；生产调度器、跨进程健康存储、动态拓扑、Multipath/QoS 待实施。

P2 LAN 显式接口/源地址/同前缀约束和实际本机私有地址认证探针 4 项 PASS；LAN 自动发现、跨设备验证、Windows 接口绑定仍待实施/验收。

P1 正式 Server opt-in 生命周期、受限管理 API、两个实际 Server 进程 12 项 PASS；仍未部署，业务服务及 WebUI/overlay resolver 需继续。

本机 WebUI FabricTopologyPanel 已挂现有 NetworkConnectorPanel，真实 Chrome 隔离组件 + AIH Server 验证 6 项 PASS；完整 WebUI tsc 受其他模块诊断阻塞，完整 app/生产验收仍待完成。

P2 活动 network.connector 目录、代次检查和显式 overlay 管理探针已实现；空插件真机 Server 6 项 PASS，正向活动实例、自动读取实际实例配置及热切换待验。

P3 LAN 显式签名 multicast discovery、真实 Mac 收发与发现后配对探针 7 PASS；生产 Server/WebUI 发现集成、跨物理设备及公网协调/NAT 穿透仍待实施。

P5 clipboard-text 显式单条文本业务切片已接入 Server，真实 3 进程 10 PASS；默认关闭，仅 loopback，生产 UI/跨设备/完整同步/图片文件待实施。

Server LAN 发现生命周期、管理扫描及接口绑定探针已实现，真实隔离 Server 8 PASS；跨设备及生产 UI 待验。

P4 Server 显式常驻 TCP Health Manager 与 start/stop/snapshot 已实现，两实际 Server 8 PASS；动态 Overlay、自动恢复、QoS 待实施。

WebUI LAN 发现、Health start/stop、Clipboard 显式选择与目的节点/端点绑定确认完成；真实 Chrome/Server 9+1 PASS。完整前端构建与跨设备、图片文件同步、Overlay 自动 resolver、P2P 协调/Relay/QoS 仍开放。

P3 自主协调器及受控 opaque relay 真实三进程 9 PASS；UDP 公网候选、打洞、QUIC、Server 生命周期和 AWS 跨设备部署仍开放。

P3 QUIC UDP endpoint adapter 与真实 Mac 双节点 mTLS probe 8 PASS；STUN、同 socket NAT 打洞、公网候选交换及跨设备待完成。

P3 自主 IPv4 UDP endpoint observation + 同 socket punching + QUIC 数据面实现，Mac 真实三进程 9 PASS；公网 NAT、STUN/ICE、多候选、Server 常驻、自动回退、业务迁移及跨设备验收待继续。

Server P2P 生命周期、显式协调器 scope、同步接收、QUIC 优先和明确超时 Relay fallback 已实现，4 真实 Server 13 PASS；跨设备与常驻接收仍待继续。

常驻 Relay 接收与认证 idle 续约、撤销/停止完成；4 真实 Server 12 PASS。QUIC 常驻、业务连接池、持久恢复及多路径调度仍开放。

跨设备验收：Mac/AWS ARM64 自主 relay 经既有 SSH forward 与内层 mTLS 已真实通过；AWS 公网临时 UDP QUIC 未成功，原生公网 relay/rendezvous 和 NAT 穿透仍未验收。

P5 Clipboard 文本经自主 Relay、常驻接收及完整候选 pin 已实现；本机三 Server 8 PASS、Mac/AWS 真实业务 7 PASS（SSH 承载），QUIC、文件及业务 UI 待实施。

P5 Clipboard 独立 QUIC ALPN 数据面已接入 Server，真实 UDP 8 PASS、Relay 回归 8 PASS；跨设备公网 QUIC、WebUI、文件与 Multipath/QoS 待实施。

P4/P5 Clipboard bounded bulk (TCP+QUIC), explicit missing-chunk resume, text priority gate 完成；17真实验收 PASS。磁盘流式大包、持久续传、Relay/Overlay bulk、动态调度、WebUI、跨设备与通用 QoS 待实施。

P4/P5 接收端 SQLite 持久化分块及回执、正常重启与 SIGKILL 后缺块续传完成；真实验收各23 PASS。仍为32MiB有界包，发送端流式、接收端最终流式物化、大容量、跨设备bulk、持久接收任务与动态选路仍开放。

P4/P5 发送端磁盘流式快照/分块 ReadAt 已实现，32MiB 边界与多文件实测及异常重启回归25 PASS；接收最终流式物化、容量扩张、跨主机bulk及动态路径仍开放。

P4/P5 接收端文件流式物化及安全目录发布完成，最终29真实 PASS；32MiB仍保留，容量扩张、最终物化崩溃残留清扫、跨主机bulk与动态选路仍开放。

P4/P5 128MiB显式容量扩展、默认32MiB、DB页配额与降级拒绝，真实文件257块及全量回归通过。GB级容量、请求预算、磁盘空间调度与跨设备bulk仍开放。

P4 adaptive bulk schedule 可选模式及路径统计已真实验收14 PASS；显式慢TCP1/快QUIC32。安全故障重分配仍开放。

P4 opt-in adaptive-failover 安全 pre-channel 缺块重分配真实11 PASS，原 adaptive 回归14 PASS；GB级容量、长任务与跨设备bulk仍开放。

P5 bulk长任务、进度、取消、生命周期及受理时信任/内容绑定完成，真实16 PASS，28MiB延迟链路62.65s；磁盘准入、最终确认预算与GB级容量仍开放。

P5 bulk磁盘余量准入与配置完成，真实11 PASS、128MiB回归31 PASS；GB容量扩展前仍需最终确认时间预算和大包实测。

P5 显式1GiB长任务、90秒post-body回执预算已实现，真实adaptive-failover双协议2049块/16.55秒/哈希一致/全回执复用，15 PASS，128MiB回归31 PASS。固定模式大规模QUIC拨号间歇失败仍开放，优先持久连接池和跨设备bulk；无公网性能结论。

P4/P5 quic-mux 任务级连接池/顺序认证 stream 复用完成，固定调度1GiB两轮真实成功、每轮17 PASS、1024 stream/1 QUIC连接，旧回归31+11 PASS，mux故障11 PASS。Relay bulk、跨设备bulk、通用多路复用和长期压力测试仍开放。

P5 bulk Relay 独立授权与常驻接收、Relay/QUIC-MUX 混合传输通过11 PASS，文本Relay回归8 PASS；跨设备bulk及Relay连接复用待验证。

P5 Mac/AWS 跨主机真实 bulk Relay 2MiB+17、5块、实际远端SHA256与零载荷重发9 PASS；SSH承载而非原生公网直连。后续Relay连接复用、跨主机大容量及overlay仍开放。

P5 relay-session 任务级顺序分块会话复用完成，32MiB/65块/1会话真实11 PASS、旧bulk 11及文本8 PASS。跨主机复验与大容量、并行stream、overlay仍开放。

P5 Relay Session 跨主机2MiB+17文件5块/1会话，7.250秒/重发3.591秒，9真实PASS；后续较大跨主机文件、活跃撤销专项、overlay业务接入。

P5 TCP Session 独立监听与共享顺序分块协议完成，真实活跃取消/撤销15 PASS、128MiB混合回归32 PASS。Tailscale/WireGuard适配及Relay活跃撤销、较大跨主机传输仍开放。

P5 TCP Session + QUIC-MUX 固定1GiB双长连接实测18 PASS；活跃Relay撤销发现嵌套Channel锁重入并修复，本机协调器撤销9 PASS、Relay11/TCP15回归。AWS源设备活跃撤销复验与overlay仍开放。

AWS锁修复复验受SSH端口转发未就绪阻塞，未进入业务阶段；证据cross16-retry.log，隔离资源清理完成。Overlay 数据面未实现，当前Mac WG无运行接口。

P5 quic-mux-shared 跨任务独占空闲缓存、20秒回收、路径和双端信任检查完成，真实15 PASS、128MiB回归32 PASS。跨业务/多任务并发/活跃共享撤销/跨主机仍开放。

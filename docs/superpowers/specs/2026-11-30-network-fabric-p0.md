# AIH Network Fabric — P0 架构与安全契约

日期：2026-11-30；状态：P0 实施中，禁止以文档或单包测试关闭项目。

## 原始需求与现状
2026-11-22/23 Claude 374bc8ee-3b6b-4aa2-a62f-1613c15ca51c：Mac/Windows/AWS 现有网络复用、远端代理借用、厂商无关 P2P。11-25/26 Claude 497229b5-6fb7-4606-8de6-fcd5f12cad00 与 CodeBuddy 01a21052-5a54-775c-9579-56c086140974：跨设备加密剪贴板、LAN、跨协议并发、文本优先。11-28 Claude 04613113-5766-4f4f-86c8-ca9828e0646e：代理断链 fail closed。CodeBuddy 01a202ad-1275-7394-9cd3-81f5715ce1b3：FRPC、Tailscale 与 WireGuard 边界。历史验收见 docs/remote/2026-11-23-*；不要将 SSH 承载 WireGuard 等同于原生 UDP。

## ADR-001：控制、传输、业务、出口分离
保留 network.connector@1 负责外部程序生命周期；未来 network.transport@1 声明经授权的数据面入口（socket/forwarder），不得将流量塞入插件 JSON-RPC。核心独立负责信任、节点服务、路径证据、策略、连接管理。业务使用 NodeID + ServiceID + Policy，不绑定厂商。现有 SSH、Clipboard、Workspace、Proxy 保留业务协议，逐步迁移。FRPC/Cloudflare 只有其实际可支持的业务能力。AIH Peer 会话投递不等于网络 P2P。

## ADR-002：节点身份与信任
NodeID = aih:n1: + hex(SHA256(Ed25519 public key))。每个安装实例独立身份，地址、Hostname、SSH ID、Overlay peer ID 都只是映射。状态 unpaired/pending/trusted/revoked。批准服务范围、信任 epoch、配对记录及撤销必须持久化；私钥使用系统受限存储。P0 core/network 实现纯策略；P1 实现实际握手、持久化、分发撤销、活跃连接关闭。插件不能自行声明已经完成身份认证。握手使用成熟 TLS/安全协议并将 peer key、服务、路径与同一实际连接绑定；不能只探测后再建立无关连接。

## ADR-003：路径证据
路径 = source node + target node + path ID + transport + mode。区分 direct-p2p、lan-direct、peer-relay、derp-relay、outbound-tunnel、wireguard-tunnel、unknown、unavailable。证据须绑定目标、来源、时间和有效期，配置证据不能充当实际身份或服务可达证明。多节点旧 v1 单状态保守返回 unknown。Tailscale active CurAddr 仅为该 peer 路径观察；Relay 字段不证明真实数据经 DERP。WireGuard 接口存在不等于握手；近期握手不等于业务可达。Cloudflare PID 不等于 edge 或 origin 可达。P1 提供逐 peer/path 观测、主动验证、失效监听。

## ADR-004：凭据与 fail closed
选路前验证身份、信任 epoch、授权服务、加密、证据时效、允许的 mode 与出口。任何失败不得降级到未授权网络。仅可信同节点路径可复用业务级短期令牌；不得把管理密钥发送给任意备用 Endpoint。P0 禁用旧 Clipboard 备用 Endpoint（保留配置供迁移），允许原主 profile 使用 TLS 或显式字面 loopback，拒绝跳转、URL userinfo/query/fragment。字面 loopback 是旧兼容边界，不是节点身份或防本地恶意进程证明；本地隧道归属须在 P1 核验。Workspace HTTP/WS 只允许字面 loopback；TLS 路径仍需节点身份绑定。现有 Clipboard AES-GCM 为受信任服务器同步模式，服务端拥有密钥，不能称为对中继端到端保密。P1 设计独立设备密钥交换与服务令牌；不直接迁移或删除生产密钥。

## ADR-005：插件权限与发布
新 network.connector/transport 制品要求可信发布者签名；显式启用也要求已签名记录。签名不是 OS 沙箱；现有运行实例不自动停用，迁移先签名/验收再替换。恢复时实时重新验签、旧 Node 入口、信任根撤销及已运行实例清退须另行核验；不声称已全面强制。独立插件仓库版本更新、签名包发布和生产启用为独立交付门禁。

## P0 边界
不创建新 VPN、不重启或修改生产网络、不实现 NAT 穿透。现阶段安全基线只在旧业务入口做最小门禁；全局身份与数据面准入尚未连通。不采用伪造网络证明、跨节点 Management Key 或隐式 unsafe 回退。P1-6 分别为节点/传输、现有适配、自主 P2P、QoS/multipath、业务迁移、跨平台生产验收。

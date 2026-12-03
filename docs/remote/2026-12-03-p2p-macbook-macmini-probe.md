# Mac mini ↔ Ubuntu MacBook 公网 UDP 探针

**日期：2026-12-03 UTC · 类型：独立网络探针，不是 AIH 原生 P2P 验收**

## 结论

- 两台物理设备使用数值 IPv4 STUN 地址时，取得稳定的公网 UDP 映射。
- 随后两端直接向对方映射地址发送数据，双方各收到 **241 个认证 UDP 包**。
- 这证明这两台设备在本次网络条件下可以进行直接 UDP 通信。
- 探针不是 AIH Rendezvous/QUIC 产品链路，不能据此宣告 AIH 原生 P2P 完成。

## 测试设备

| 设备 | 系统 | 本地网络 |
|---|---|---|
| Mac mini | macOS | Wi-Fi / IPv4 |
| 实体 MacBookPro12,1 | Ubuntu 26.04.1 LTS / x86_64 | Wi-Fi / IPv4 |

公网地址已从版本控制文档中省略；完整原始观测保留在执行设备的忽略目录。

## STUN 与直连结果

两台设备分别向两个数值 STUN IPv4 地址查询。每台设备在两个服务器上观测到相同的公网 IP/UDP 端口映射；两台设备的映射不同。

随后使用同一 UDP socket 进行双向认证探测：

| 方向 | 结果 |
|---|---|
| Mac mini → MacBook | 直接收到对端数据，241 个认证包 |
| MacBook → Mac mini | 直接收到对端数据，241 个认证包 |

本次没有通过 SSH 或应用层 Relay 转发 UDP 业务数据。STUN 服务器只提供地址映射信息。

## 延迟与吞吐观测

RTT 每方向 20 个样本：

| 方向 | RTT 中位数 | RTT P95 |
|---|---:|---:|
| Mac mini → MacBook | 9.85 ms | 87.11 ms |
| MacBook → Mac mini | 9.09 ms | 81.39 ms |

每个速率档持续约 2 秒，属于短时 UDP 探针，不是链路容量测试：

| 发送方向 | 目标速率 | 有效吞吐 | 丢包 |
|---|---:|---:|---:|
| Mini → Book | 5 Mbps | 4.63 Mbps | 5.76% |
| Mini → Book | 20 Mbps | 4.41 Mbps | 77.53% |
| Mini → Book | 50 Mbps | 4.03 Mbps | 91.77% |
| Mini → Book | 100 Mbps | 4.43 Mbps | 95.49% |
| Book → Mini | 5 Mbps | 4.87 Mbps | 0% |
| Book → Mini | 20 Mbps | 19.65 Mbps | 0% |
| Book → Mini | 50 Mbps | 47.93 Mbps | 0.48% |
| Book → Mini | 100 Mbps | 79.91 Mbps | 16.96% |

**观察：** Mini → Book 的有效吞吐约 4 Mbps，Book → Mini 最高约 80 Mbps，明显不对称。需要用原生 QUIC/TCP、长时间多轮测试定位原因；当前不能断言瓶颈属于 Wi-Fi、运营商、路由器或探针。

## 发现的问题

1. Mac mini 上 STUN 域名解析曾返回代理 Fake-IP 地址；直接连接域名超时。
2. 使用经过验证的数值 STUN IPv4 地址后，探针成功。
3. MacBook 只有 IPv6 link-local 地址，没有 IPv6 默认路由；IPv6 Socket 返回 `Network is unreachable`。
4. Mac mini 有 IPv6 默认路由并可访问 IPv6 STUN；两端 IPv6 P2P 因 MacBook 网络条件不足未能测试。

## 后续代码防误路由修复（2026-12-03）

- AIH Rendezvous 现在拒绝 `198.18.0.0/15` 代理 Fake-IP，并在 `path-add-rendezvous` 登记阶段给出明确错误。
- 这是 fail-closed 保护，不是 DNS 代理绕过或完整 Fake-IP 识别；目前仍要求使用已验证的物理数值 IP。
- 最新分支的 networkfabric 测试二进制已分别在实体 Ubuntu MacBook x86_64 与 AWS Ubuntu ARM64 实际执行通过；Mac mini 原生测试/race/vet 通过。aihserver 的 Linux 实体测试本轮未执行，不能以交叉构建代替。

## 最新设备网络前置条件（2026-12-03）

| 设备 | 当前网络事实 |
|---|---|
| Mac mini | IPv4 192.168.31.8；有公网 IPv6；代理 utun 接口存在 198.18.0.1 Fake-IP |
| Ubuntu MacBook | IPv4 192.168.3.8；IPv6 只有 fe80:: link-local，无默认路由 |
| AWS EC2 | 私网 IPv4 172.31.36.89，实例有公网 IPv4；无公网 IPv6 |

Mini 与 Book 不在同一私网子网，Mini 到 Book 的 192.168.3.8 TCP 探测超时；不能依赖 LAN 直连。AWS 当前只有 loopback 管理监听，没有 AIH 公网 Rendezvous；实例角色缺少 ec2:DescribeInstances，安全组规则无法读取。本轮没有改安全组或启动公网监听。

## 对 AIH 项目的意义

| 能力 | 本次结论 |
|---|---|
| 设备间 IPv4 UDP 直连 | 通过，限本次两台设备和网络 |
| AIH 自研 Rendezvous | 未通过公网双机验收 |
| AIH 原生 QUIC P2P | 未通过公网双机验收 |
| IPv6 双机直连 | 未测试；可选增强，不阻塞闭环 |
| CGNAT / 对称 NAT / 双重 NAT | 未测试 |
| Relay 自动回退与恢复直连 | 未测试 |
| 长时间吞吐与稳定性 | 未测试 |

本次独立 UDP 探针证明两台设备在当时网络条件下可双向 IPv4 UDP 直连，但不是 AIH 原生链路。最新双栈分支的 networkfabric 测试已在 Mac mini、实体 Ubuntu MacBook x86_64、AWS Ubuntu ARM64 通过；AIH 原生公网 IPv4 双机 QUIC 验收仍需真实协调器。公网 IPv6 双机直连由用户确认不强求，不阻塞闭环。

## 原始日志

执行设备本地忽略目录：

`.test-artifacts/p2p-macbook-macmini-20261203/`

- `numeric-stun.log`
- `ipv4-numeric-punch.log`
- `ipv6-prerequisite.log`
- `route-dns-ipv6.log`

日志没有提交公网 IP、认证 token 或设备凭据。此文档只保存必要的脱敏测试结论。

## 后续工程实现：双栈 Rendezvous（实现与本地验收已完成）

![AIH 双栈 Rendezvous 与设备直连流程](../assets/network-rendezvous-dual-stack.svg)

在独立分支 `feat/networkfabric-dualstack-rendezvous-20261203` 中开始实现 AIH 原生双栈：

- Rendezvous TCP/UDP 控制与观测 socket 按地址族分别绑定；可同时配置 IPv4 与 IPv6 监听。
- IPv4 保留现有 12-byte v1 地址帧，兼容已有 IPv4 客户端。
- IPv6 使用 48-byte v2 帧：4-byte `0.0.0.0` 无效 IPv4 sentinel、`AIHR` magic、版本/地址族/地址长度及两个 16-byte 地址/端口；旧 IPv4 解码器会因 sentinel 被拒绝，且不牺牲任何有效 IPv4 地址。
- 参与配对的两端必须使用相同地址族；跨 IPv4/IPv6 端点直接拒绝，不做伪转换。
- 保留原有节点授权、服务授权、同 socket 打洞、QUIC TLS 身份验证及路径证据要求。

服务端双栈配置（均为显式 opt-in）：

```text
AIH_NETWORK_FABRIC_P2P_ENABLED=1
AIH_NETWORK_FABRIC_P2P_BIND_IP=<本机 IPv4>
AIH_NETWORK_FABRIC_RENDEZVOUS_LISTEN=<IPv4>:<port>
AIH_NETWORK_FABRIC_P2P_BIND_IPV6=<本机 IPv6>
AIH_NETWORK_FABRIC_RENDEZVOUS_LISTEN_IPV6=[<IPv6>]:<port>
```

IPv6 只接受本机实际拥有的非 link-local 地址；不得把 `fe80::/10` 当作公网候选。没有 IPv6 地址时不配置 IPv6 监听。

**本地自动化验收：通过。** Mac mini M4（Darwin/arm64）通过两个目标 Go 包测试、race 与 vet；AWS Linux ARM64 实际执行交叉编译测试二进制，两个包均 PASS。详见[双栈验收报告](./2026-12-03-dual-stack-rendezvous-validation.md)。公网 IPv6 双机直连为可选项；不修改 Book 的 netplan、路由器 RA 或上游网络。AIH 原生公网 IPv4 双机链路仍待验。

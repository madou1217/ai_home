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

## 对 AIH 项目的意义

| 能力 | 本次结论 |
|---|---|
| 设备间 IPv4 UDP 直连 | 通过，限本次两台设备和网络 |
| AIH 自研 Rendezvous | 未通过公网双机验收 |
| AIH 原生 QUIC P2P | 未通过公网双机验收 |
| IPv6 双机直连 | 外部网络条件阻塞 |
| CGNAT / 对称 NAT / 双重 NAT | 未测试 |
| Relay 自动回退与恢复直连 | 未测试 |
| 长时间吞吐与稳定性 | 未测试 |

AIH 当前 Rendezvous 源码仍有 IPv4-only socket 和候选地址编码限制。后续应先实现双栈协议和可信候选交换，再用同样两台物理设备完成 AIH 原生 QUIC 直连验收。

## 原始日志

执行设备本地忽略目录：

`.test-artifacts/p2p-macbook-macmini-20261203/`

- `numeric-stun.log`
- `ipv4-numeric-punch.log`
- `ipv6-prerequisite.log`
- `route-dns-ipv6.log`

日志没有提交公网 IP、认证 token 或设备凭据。此文档只保存必要的脱敏测试结论。

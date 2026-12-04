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

Mini 与 Book 不在同一私网子网，Mini 到 Book 的 192.168.3.8 TCP 探测超时；不能依赖 LAN 直连。AWS 当前只有 loopback 管理监听，没有 AIH 公网 Rendezvous。后续通过 IMDS 取得安全组 ID，再用实例角色 + Boto3 `DescribeSecurityGroups` 做只读检查，确认入站仅 TCP 22（`0.0.0.0/0`），没有 TCP/UDP 3478，出站 IPv4 全允许。`AuthorizeSecurityGroupIngress(DryRun=True)` 对临时 3478 白名单返回 `UnauthorizedOperation`，实例角色缺少该变更权限；本轮没有改安全组或启动公网监听。

## 12 月 3 日稍后复测：当前映射与物理接口

- 两台设备再次查询数值 STUN 地址；每台设备在 Google STUN（19302、3478）和 Cloudflare STUN（3478）上返回相同公网 IPv4 映射，第四个备用端口超时。
- Mini 使用通配 UDP socket 时两个 STUN 目标均超时；显式绑定 Wi-Fi 物理接口 en1 后恢复响应。Book 的 UDP 查询正常。
- 公网映射地址和端口只保留在设备忽略日志中，不写入版本库。
- 这不是新一轮 241 包双向打洞；241 包结果仍指早些时候的独立探针。映射一致只提示这组目标上的映射行为稳定，不能据此判定完整 NAT 过滤类型。
- AIH 客户端应显式设置 P2P bind 到设备真实物理 IPv4，不能绑定代理 utun 的 198.18.0.1 Fake-IP，也不能默认用 127.0.0.1。

## 2026-12-04 UTC：STUN 映射与 AIH 集成回归复测

- Mac mini 显式绑定 Wi-Fi 物理地址 `192.168.31.8`，Ubuntu MacBook 显式绑定 `192.168.3.8`；两端各自使用同一个 UDP socket 查询 Google STUN `74.125.250.129:19302`、`74.125.250.129:3478` 和 Cloudflare STUN `162.159.207.0:3478`。
- 每台设备在三个 STUN 目标上返回相同的映射地址/端口；公网地址不写入仓库，仅保留在本机忽略日志。映射一致只说明本轮目标下的映射稳定，不能据此判断 NAT filtering、CGNAT 或对称 NAT。
- Mini 的默认物理路由为 Wi-Fi `en1`。此前通配 UDP socket 超时，显式绑定物理接口后恢复。
- 从 Mini 到路由器的 NAT-PMP/SSDP 只读探测未取得可用响应；没有请求端口映射，也没有修改路由器配置。
- 新增完整 AIH Rendezvous/QUIC 集成测试在 Mac mini、实体 Ubuntu MacBook、AWS EC2 三台设备各自 loopback 上 IPv4/IPv6 各 3 轮通过。它覆盖真实 Rendezvous token observation、同 socket UDP punch、QUIC TLS 节点身份、Fabric 握手和 challenge echo；不是跨设备公网打洞。

## AWS 协调器入口检查

- AWS 安全组 `sg-015eb6d7f7274f60e` 只读检查结果：入站仅 TCP 22（`0.0.0.0/0`），没有 TCP/UDP 3478；出站 IPv4 全允许。
- 当前运行的 `aih-server` 是 `1.0.17-rc.1-linux-arm64-22f290d0` 制品，使用 `--host 127.0.0.1`；进程没有 `AIH_NETWORK_FABRIC_*` 环境变量，Fabric/P2P 未启用。9527/9528 仅监听 loopback。
- 另一个安全加固项：SSH 22 当前对整个 IPv4 公网开放，建议后续限制为管理出口 `/32` 或使用受控运维通道；本轮不改。
- AWS 当前 aih-server 的 9527/9528 仅监听 loopback。没有公网 Rendezvous 监听，也没有更改安全组/防火墙。
- 下一步如获授权，可临时开放 TCP+UDP 3478，并将来源限制到两台设备当时的公网 IPv4 /32；随后启用隔离的测试协调器。未获授权前不做变更。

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

在独立分支 `feat/networkfabric-dualstack-20261204-main-sync` 中开始实现 AIH 原生双栈：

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


## 2026-12-04 follow-up

- 已清除 `rendezvous_integration_test.go` 中两行执行回执污染；Mac mini M4 上 networkfabric/aihserver/CLI 定向测试、race、vet 和 Linux ARM64 交叉构建通过。
- AWS Ubuntu ARM64 上 `go test ./internal/runtime/networkfabric` 原生通过（5.475 s）。`aihserver` 与 `cmd/aih-server` 的完整测试尝试因临时编译目录触发磁盘 quota 而中止；不将其记为通过。临时检出和 Go build 目录已清理。
- AWS 当前没有 Rendezvous TCP/UDP 3478 入站；实例角色无权授权临时规则。未修改安全组/防火墙，原生公网 AIH P2P 仍阻塞。
- Mac mini↔AWS 的 Tailscale Overlay IPv4/IPv6 AIH probe 是另一项独立验收，详见 [Tailscale Overlay 双栈报告](./2026-12-04-tailscale-overlay-aihfabric-validation.md)；不计入本报告的 AIH 原生 P2P 结果。

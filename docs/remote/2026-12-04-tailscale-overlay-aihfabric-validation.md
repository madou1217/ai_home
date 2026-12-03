# 2026-12-04：AIH Fabric Tailscale Overlay 双栈验收

**结论：限定范围通过。** Mac mini M4 → AWS Ubuntu ARM64 的 AIH Network Fabric Tailscale adapter，分别通过 IPv4 与 IPv6 tailnet endpoint 完成真实 mTLS probe。该结果验证的是 **Tailscale Overlay TCP adapter**，不是 AIH 原生 UDP 打洞，也不计入原生 P2P 闭环。

## 1. 测试环境

| 项目 | Mac mini | AWS Linux |
|---|---|---|
| 平台 | macOS 27.2.1 / arm64 | Ubuntu / ARM64 |
| AIH CLI | 1.0.17-rc.1 | 已部署二进制；版本元信息缺失 |
| Tailscale | 1.104.7 | 1.104.7 |
| Fabric NodeID | `aih:n1:65e198…607fe` | `aih:n1:56233a…7404` |
| Tailscale 地址 | `100.111.196.96` / `fd7a:…:d3b:c461` | `100.101.15.49` / `fd7a:…:db3b:f33` |

测试使用两台真实设备，不是同机多进程模拟。

## 2. 测试拓扑

AWS 上的 tailscaled 使用 `--tun=userspace-networking`，Tailscale 地址并未作为普通内核网卡地址绑定。因此，AIH probe listener 绑定 AWS loopback，再由 Tailscale Serve 做 tailnet-only TCP 转发：

```text
Mac mini
  aih network probe-overlay
       |
       | Tailscale nc / Overlay
       | IPv4 或 IPv6
       v
AWS Tailscale Serve :39872
       |
       | TCP forward
       v
127.0.0.1:39871
       |
       v
aih network probe-listen
       |
       v
Fabric mTLS + fabric-probe
```

AWS Serve 只对 Tailnet 开放，不是公网 Funnel。没有开放 AWS 安全组、修改防火墙或增加公网监听。

## 3. 真实测试结果

| 路径 | AIH path ID | 结果 | 建连与 probe |
|---|---|---:|---:|
| Mac mini → AWS / IPv4 | `mac-aws-ts-20261204` | PASS | 1361 ms |
| Mac mini → AWS / IPv6 | `mac-aws-ts6-20261204` | PASS | 1285 ms |

两次均由真实 `aih network path-add-overlay` 与 `aih network probe-overlay` 执行，返回：

- `ok: true`
- `mode: tailscale-stream`
- 目标 NodeID 与预期 AWS Fabric NodeID 一致
- TLS/Fabric probe 成功

另行检查 Tailscale 对等链路：首次探测先经 DERP，随后 `tailscale ping` 观察到 IPv4 direct endpoint，后续探测约 369 ms。**这是 Tailscale peer 的独立路由证据，不足以证明上述每一条 AIH TCP stream 都走 direct，也不能据此把 AIH native P2P 标为通过。**

## 4. 信任与安全

- 双方核对完整 Fabric NodeID 和公钥后，测试授权范围仅为 `fabric-probe`。
- 测试完成后，双方均执行 revoke：peer trust epoch 2 → 3，状态为 `revoked`。
- 不向远端复制设备私钥；报告不包含管理密钥、API Key 或 SSH 私钥。
- 未修改 Tailscale 登录、设备身份、AWS 安全组、系统防火墙或生产 AIH Server 配置。

## 5. 清理验收

- AWS 与 Mac mini 上的临时 AIH path candidate 均已删除。
- AWS Tailscale Serve TCP 39872 与 Mac mini 临时 Serve TCP 39882 均已关闭；两端 `serve status` 均为 `No serve config`。
- AWS 临时 systemd 用户服务已停止并 reset-failed；状态为 `inactive`。
- AWS 临时日志已删除；两端 39871/39872 测试监听已确认不存在。
- 测试 trust 已撤销；持久 `identity.db` 保留，避免破坏设备身份。

## 6. 未完成项（不能因本次通过而删除）

1. **反向方向** AWS → Mac mini 的 AIH Fabric overlay probe 未完成。
2. **MacBook 实机** 本轮没有 MacBook 参与；Mini ↔ Book 的测试仍需单独执行。
3. **原生 P2P** Rendezvous + UDP/QUIC hole punching、双向业务数据和 NAT 矩阵仍未闭环。
4. **路径归因** 需要在 AIH 连接建立的同一时间窗口采集 direct/DERP/Relay 证据，不能只用独立 ping 推断。
5. **故障恢复** direct → relay → direct、断网、重连、地址变化及长时间运行仍需真机验收。
6. **OpenSSH 环境** 本轮 Mac 远程执行身份 UID 501 缺少 NSS 用户记录，系统 OpenSSH 报 `No user exists for uid 501`。本轮临时使用 Go SSH 客户端，并保留 `known_hosts` 主机校验打通 AWS；底层用户目录服务问题尚未修复。

## 7. 对原始需求的影响

- R10：增加一条真实设备、真实 mTLS 的 Overlay path 证据；整体仍为部分完成。
- R13：Tailscale adapter 的 Mac mini ↔ AWS IPv4/IPv6 单向路径通过；自动选路、反向路径、WireGuard 和通用故障回退仍开放。
- B13 / C04：更新为“有明确限定范围的 Overlay 证据”，不再写成“Book 未入 Tailnet，所以完全没有双机对照”。
- R11 / B02：状态不变。本次不计入 AIH 原生 P2P。

参考： [Tailscale Serve CLI 文档](https://tailscale.com/docs/reference/tailscale-cli/serve)。

# 2026-12-09 R10 Network Fabric：设备身份、信任、授权、路径证据与统一服务闭环验收

> **对应原始需求：** `R10`（Network Fabric：设备身份、信任、授权、路径证据、fail closed），同步闭环/推进子项 `C01`、`C02`、`C03`、`C06`、`C12`、`B14`、`H01`、`J03`。
> 本轮先对 Network Fabric 核心运行时、CLI 与 Server 管理面进行逐行源码审计，修复 5 项真实生产缺口（含物理局域网 64 KiB QUIC 实测暴露的尾帧截断缺陷），随后以同一新鲜四平台八产物在 **4 台真实物理设备**（Local Mac mini M4 ARM64、AWS Ubuntu ARM64、实体 Ubuntu Desktop x86_64、实体 Windows 11 x64 Build 26300）及真实无头 Chrome 上完成 **109/109 PASS** 端到端验收。

## 1. 源码审计与 5 项真实生产修复

1. **修复 CLI 路径登记硬编码 `fabric-probe` 阻塞 C12 业务使用（`cmd/aih/network.go`）**：
   - 既有 `aih network path-add` / `path-add-quic` / `path-add-relay` / `path-add-overlay` / `path-add-rendezvous` 全部硬编码 `Service: "fabric-probe"`，导致用户无法登记 `proxy-borrow` 等 C12 业务路径，`aih proxy serve --fabric <node>` 必然报 `network_path_missing`。
   - 补齐向后兼容的可选 `--service <service-id>` 参数（缺省仍为 `fabric-probe`，显式拒绝 `fabric-relay`/`fabric-rendezvous`/`fabric-signaling-v3` 等协调控制作用域），并新增只读诊断命令 `aih network peers` 与 `aih network paths`。
2. **修复 Server 管理面缺少 `proxy-borrow` 授权、路径登记与中继接收（`internal/host/aihserver/network_fabric_api.go`、`network_fabric_p2p.go`、`network_fabric_receivers.go`）**：
   - 在严格 `DisallowUnknownFields()` 契约下为 `pair-confirm` 新增显式 `proxyBorrow` 选项，并新增与 `clipboard-authorize` 同安全等级的 `proxy-borrow-authorize`（独立 `confirmedNodeId` 核验 + 严格 CAS `epoch` 递增 + 即时刷新通道）；
   - 允许 `path-add` 与 `p2p-path-add`（`quic`/`relay`）在目标节点具备 `AllowedServices["proxy-borrow"]` 时登记 `proxy-borrow` 路径（未授权返回 `409 network_node_untrusted`）；
   - 为 `p2p-receiver-start` / `runReceiver` 补齐 `proxy-borrow` 业务派发（保持每秒 `receiverValid` 信任代次监测）。
3. **统一 `AIH_NETWORK_FABRIC_QUIC_LISTEN` 走 `ServiceListener.ServeQUIC`（`internal/host/aihserver/network_fabric_p2p.go`、`network_fabric.go`）**：
   - 使单一 UDP/QUIC 端口同时按 ALPN 分发 `fabric-probe`（`aih-fabric-quic/1`）与 `proxy-borrow`（`aih-fabric-quic/1/proxy-borrow`），与 TCP `ServiceListener` 保持一致。
4. **修复 `ServiceListener.dispatch` 内联 QUIC 处理器尾帧竞争（`internal/runtime/networkfabric/service_listener.go`）**：
   - QUIC 内联处理器正常返回后先执行 `ch.CloseWrite()` 刷新 TLS `close_notify` 与 QUIC 流 `FIN`，并设 2 秒有界读等待对端消费响应后再关闭流，消除立即 `RESET_STREAM` 截断尾帧的问题。
5. **修复跨物理机 QUIC 64 KiB `proxy-borrow` 实测暴露的尾包截断缺陷（`internal/runtime/networkfabric/{channel.go,quic.go,quic_bulk_pool.go}`、`internal/runtime/proxytransport/forwarder.go`）**：
   - **实测复现现象：** Windows 11 (`192.168.3.76`) ↔ Ubuntu Desktop (`192.168.3.8`) 物理局域网 64 KiB `proxy-borrow` 测试中，TCP 直连 65,536/65,536 B SHA-256 精确一致，而 QUIC 直连尾部被截断至 62,017 B。
   - **根因：** `proxytransport.relay()` 在上游写完后立即调用 `ch.Close()`，触发 `muxStreamConn.Close()` 发送 `CancelWrite(0)`（QUIC `RESET_STREAM`），丢弃仍在 QUIC 发送缓冲中的约 3.5 KiB 数据。
   - **修复：** 为 `Channel`、`muxStreamConn`、`quicStreamConn` 实现优雅写半关闭 `CloseWrite()`（发送 TLS `close_notify` + QUIC `Stream.Close()` `FIN`），并在 `proxytransport.relay()` 改为半关闭并设 5 秒有界等待；同时保持撤销与取消路径直调 `raw.Close()` 即刻中止（实测撤销仍为 1.8 ms / 双活跃通道 13.2 ms 即刻 EOF）。

- **静态与竞态回归验证：**
  - `GOOS=darwin/linux/windows` 三端 `go vet`（`core/network`、`networkidentity`、`networktransport`、`networkfabric`、`proxytransport`、`aihserver`、`cmd/aih`、`cmd/aih-server`）：全部 0 告警通过。
  - `go test -count=1 -race ./internal/runtime/networkfabric/... ./internal/runtime/proxytransport/... ./internal/host/aihserver/... ./cmd/aih/...`：全绿通过。
  - `go run ./cmd/provider-manifest --check` 与 `go run ./cmd/provider-lint`：PASS。

## 2. 统一四平台新鲜二进制基线（SHA-256）

所有真机 Suite 1 与 Suite 2 均在同一最终修复二进制上连续复验通过（完整记录见 `.test-artifacts/r01-r18-r10-network-fabric/binary_sha256.txt`）：

| 平台 | 产物 | SHA-256 |
|---|---|---|
| macOS ARM64 (`darwin/arm64`) | `aih-darwin-arm64` | `93e39cee74fc102954565de3a6640a548e30a20eb0f8ea546ea8cdef8c3c96bb` |
| macOS ARM64 (`darwin/arm64`) | `aih-server-darwin-arm64` | `c0e543a864ce14a0971417acc8ab9de15b4750358cbf67130925e4daca0085b8` |
| Linux ARM64 (`linux/arm64`, AWS) | `aih-linux-arm64` | `edc97ededc7b2de9af76babe3be0ee71997cc749606ef2aa16c3aa6313ceebbe` |
| Linux ARM64 (`linux/arm64`, AWS) | `aih-server-linux-arm64` | `c206e393334ec2957c6bb32335d3e7b51248924c1a02c677e8ff60cc4cdd0b42` |
| Linux x86_64 (`linux/amd64`, Ubuntu Desktop) | `aih-linux-amd64` | `c11ca95242d6a05e5c0d9e9fff3cf146c1fa06a167271699c59243a4f3d06b8f` |
| Linux x86_64 (`linux/amd64`, Ubuntu Desktop) | `aih-server-linux-amd64` | `d5dac98b6cdcf6ff81295d8ed3bb2555c4c36cf72c87108e1197209ca9d39edf` |
| Windows x64 (`windows/amd64`, Windows 11) | `aih-windows-amd64.exe` | `563d40d5e51dfda464efbf98742d12c225e3f00e9c23ea5d4387a3b302844c8d` |
| Windows x64 (`windows/amd64`, Windows 11) | `aih-server-windows-amd64.exe` | `6d5774e96190998cab76adfcd87c61009d41c39a1950973d966f8b4c2a92f3f7` |

## 3. 四物理主机实测拓扑与验收矩阵

```mermaid
flowchart LR
  Win["Windows 11 x64 Build 26300<br/>MeaDeo666 · 192.168.3.76 (以太网)<br/>NTFS Protected DACL + DPAPI + LockFileEx"]
  Ubu["Ubuntu Desktop x86_64<br/>MacBookPro12,1 · 192.168.3.8 (wlp3s0)<br/>TCP/QUIC ServiceListener + Relay Coordinator"]
  Mac["Mac mini M4 ARM64<br/>Darwin · 192.168.31.8<br/>aih-server + WebUI Chrome Audit"]
  Aws["AWS Ubuntu ARM64<br/>Linux 7.0 · 172.31.36.89<br/>Ed25519 Identity + Untrusted/Trusted mTLS"]

  Win <-->|"物理局域网直连 (零 SSH 转发)<br/>lan-interface / tcp-endpoint / quic-endpoint<br/>proxy-borrow TCP & QUIC 64 KiB SHA-256"| Ubu
  Win <-->|"3-Host Peer-Relay (peer-relay)<br/>proxy-borrow 64 KiB SHA-256 · relayBytes +79,265 B"| Ubu
  Ubu <-->|"SSH 承载 TCP / Relay 收发<br/>实时双活跃通道撤销 (1.8ms)"| Mac
  Aws <-->|"SSH 承载 TCP<br/>未信任拒止 + 认证 mTLS 探针"| Mac
```

| 套件 | 覆盖范围与真实物理主机 | 结果 | 原始证据文件 |
|---|---|---|---|
| **Suite 1** | 四机持久身份、Windows 原生 DPAPI/DACL/`LockFileEx`、管理面 7 项守卫、配对/CAS Epoch/作用域隔离/错误引脚/未信任节点、实时多活跃通道撤销与重启持久化 | **60/60 PASS** | `.test-artifacts/r01-r18-r10-network-fabric/suite1_identity_trust_revocation_results.json` |
| **Suite 2** | 物理局域网直连（`lan-interface`/`tcp-endpoint`/`quic-endpoint`）、Fake-IP 拒止、C12 `proxy-borrow`（TCP/QUIC/三物理主机 `peer-relay` 各 64 KiB SHA-256 + `B14` 遥测）、AWS mTLS、`p2p-gather`、`health-start`/`path-remove` 与真实无头 Chrome `FabricTopologyPanel` 视觉审计 | **49/49 PASS** | `.test-artifacts/r01-r18-r10-network-fabric/suite2_transports_c12_webui_results.json` · `.test-artifacts/r01-r18-r10-network-fabric/webui_fabric_topology.png` |
| **合计** | **4 台真实物理主机 + 无头 Chrome（同一最终二进制）** | **109/109 PASS** | — |

### 3.1 Suite 1 核心实测摘要（60/60 PASS）

- **四平台持久 Ed25519 身份与落盘隔离（`ID.1`、`ID.2`）**：
  - Mac (`0700`/`0600`)、AWS ARM64 (`700`/`600`)、Ubuntu x86_64 (`700`/`600`) 与 **Windows 11 Build 26300** 四机冷创建与重读均返回一致的 `aih:n1:...` NodeID（4 机完全独立）；
  - Windows 11 原生验证：`network-fabric` 目录受保护 DACL（`AreAccessRulesProtected=True`），属主 `MEADEO666\madou`，访问主体仅含 `NT AUTHORITY\SYSTEM` 与 `MEADEO666\madou`；`identity.db` 磁盘字节确认包含 **`AIH-DPAPI-1\x00`** DPAPI 信封；
  - 排他持有锁：Mac `flock`、Ubuntu `flock` 与 Windows 11 Win32 **`LockFileEx`** 均在活跃持有者存在时 fail-closed 拒绝第二并发进程（`network identity directory already owned or unavailable`）。
- **管理面安全守卫与配对/授权门禁（`ID.3`、`TRUST.1`、`AUTH.1`）**：
  - `/v1/management/network-fabric/*` 全部 7 项守卫实测通过：无认证 `401 unauthorized`、`X-Forwarded-For` / `Forwarded` `403 fabric_proxy_denied`、非回环 `Host` `403 fabric_local_management_only`、带查询串 `400 fabric_query_denied`、未知字段 `400 fabric_invalid_input`、非 JSON `415 fabric_json_required`、正常 `200 snapshot`；
  - 负例全部 fail-closed：错误 `confirmedNodeId` 返回 `409 network_identity_mismatch`；旧 CAS `epoch` 返回 `409 network_trust_epoch_mismatch`；未授予 `proxy-borrow` 时登记路径返回 `409 network_node_untrusted`；未信任第三方（AWS）拨号被 mTLS 拒止（`tls: bad certificate`）；错误 NodeID 引脚（Ubuntu 将 Mac 端口引脚为 AWS NodeID）返 `network_identity_mismatch`；线缆级作用域越权（Ubuntu 仅具 `fabric-probe` 尝试拨号 `proxy-borrow`）被 `tls: bad certificate` 拒止；借用代理对 `CONNECT 127.0.0.1` 返回 `403 Forbidden`（SSRF 防护）。
  - Windows 11 原生 `aih.exe network probe-dial` 与 `peers`/`paths` 全部通过（`mode=tcp-endpoint`, `40 ms`）。
- **实时多活跃通道撤销与重启持久化（`REV.1`）**：
  - 撤销前 `GET /v1/management/network-fabric/sessions` 观测 **`readyChannels=3`**（Ubuntu Desktop 2 条并发活跃 `proxy-borrow` 流通道 + 独立 Client B 1 条流通道）；
  - 执行 `POST /revoke`（`epoch=3→4`，耗时 **`1.8 ms`**）后，Ubuntu 的 2 条活跃通道即刻终止（`EOF` 耗时 `13.2 ms` / `0.0 ms`，服务端 Ubuntu 通道归 `0`），同时无关可信节点 Client B 通道保持存活并正常回显 `ECHO:STILL_ALIVE_B`；
  - Mac `aih-server` 完整重启（PID 更换）后，Ubuntu 保持 `revoked`/`epoch=4` 且重拨被拒（`tls: bad certificate`），Windows 11 保持 `trusted`/`epoch=2` 探针 `38 ms` 成功；Windows 11 本地执行 `aih.exe network revoke` 后再拨即刻返回 `network_node_revoked`。

### 3.2 Suite 2 核心实测摘要（49/49 PASS）

- **跨物理机真实局域网直连（Windows 11 `192.168.3.76/以太网` → Ubuntu Desktop `192.168.3.8/wlp3s0`，零 SSH 转发，`TX.1`）**：
  - 在不改动任何防火墙规则的前提下绑定 Ubuntu 既有放行端口（TCP `39510`/`39610`、UDP QUIC `55555`）：
  - `probe-lan`（绑定中文网卡名 `以太网`）：**`mode: lan-interface`**, `77 ms`；
  - `probe-dial`：**`mode: tcp-endpoint`**, `24 ms`；
  - `probe-quic`（真实跨机物理局域网 UDP/QUIC）：**`mode: quic-endpoint`**, `35 ms`；
  - Fake-IP 负例（`198.18.0.5:9999`）：fail-closed 拒绝（`network_path_not_registered_or_conflicting`）。
- **C12 统一服务 `aih proxy serve --fabric` 全三种传输与零管理密钥实测（`TX.2`）**：
  - 核实 Windows 11 隔离 `AIH_HOME_DIR` 中零 `aih.db`、零远端 Management Key、零 SSH 配置；
  - **物理局域网 Direct TCP (`tcp-endpoint`)**：`pathEvidence.source = "tcp socket remote endpoint"`，64 KiB（`65,536 B`）随机载荷端到端回环 SHA-256 精确一致；
  - **物理局域网 Direct QUIC (`quic-endpoint`)**：`pathEvidence.source = "actual authenticated QUIC UDP stream"`，经本次 `CloseWrite()` 修复后 **65,536/65,536 B SHA-256 精确一致**；
  - **三物理主机 Peer-Relay（Windows 11 x64 → Ubuntu Desktop x86_64 协调器 → Mac mini M4 ARM64 `p2p-receiver-start`）**：
    - `probe-relay` 如实报告 `mode: peer-relay`（`294 ms`，绝不冒充 `direct-p2p`）；
    - 未传 `--allow-relay` 尝试走中继路径时按策略 fail-closed 退出 1；
    - 传入 `--allow-relay` 后借用成功，`pathMode: "peer-relay"`、`pathEvidence.source = "authenticated coordinator paired opaque stream"`，三机中继 64 KiB（`65,536 B`）载荷 SHA-256 精确一致，且 Ubuntu 协调器 `GET /sessions` 观测到 **`relayBytes: 0 → 79,265`（`+79,265 B`）** 真实遥测增量（`B14`）。
- **AWS mTLS、`p2p-gather`、持续健康监测与路径移除 fail-closed（`TX.3`）**：
  - AWS ARM64 → Mac mini M4 mTLS 探针通过（`tcp-endpoint`）；Mac `p2p-gather` 采集到 3 条候选且 0 条 Fake-IP；
  - `health-start`（5s 间隔）累计真实可达采样（`outcome: reachable`, `42 ms`），`path-remove` 后再探测返回 `409 network_path_not_registered_or_conflicting`。
- **真实无头 Chrome `FabricTopologyPanel` 页面与视觉规范审计（`WEB.1`）**：
  - 访问 `/ui/toolkit?panel=network-access`，点击「读取拓扑」与「刷新 Session 诊断」均返回 HTTP `200`（`fabricNetworkFailures=0`、`runtimeExceptions=0`）；
  - 页面完整渲染本机 NodeID、已信任/已撤销节点与 Epoch、`Mode: tcp-endpoint` / `Mode: quic-endpoint` / `Mode: peer-relay` / `Evidence: configured` 标签、Session 通道快照与 42 ms 认证探测采样；
  - 严格满足 `AGENTS.md` 视觉约束：`alertCount=0`（零 `.ant-alert` 大块告警卡片）、`thickLeftBarCount=0`（零粗左彩色装饰条），全页截图归档 `.test-artifacts/r01-r18-r10-network-fabric/webui_fabric_topology.png` 并经人工复核。

## 4. 四端清理与如实边界声明

- **四物理机零残留核验：** Mac（`PROCS=0 DIRS=0`）、AWS（`PROCS=0 DIRS=0`）、Ubuntu Desktop（`PROCS=0 DIRS=0`）、Windows 11（`PROCS=0 DIRS=0`）；全程未修改任何防火墙、安全组、系统网络配置或正式生产身份数据库。
- **如实边界（不越界宣称）：**
  - 本次验证的是隔离 Server 与真实物理局域网/SSH 承载链路下的设备身份、配对、授权、诚实路径证据、实时撤销与 C12 统一 `ServiceListener`/`ServiceDialer`/`ServiceProxyBorrow`；
  - **跨公网原生 UDP P2P 打洞**仍受 AWS 安全组入站权限（`B06`）阻塞，归属 `R11`；
  - **正式生产服务全量切换**、分布式多节点撤销广播、自动证书轮换运维（`H05`）与 24/48h 长跑稳定性分别归属 `R18` 与 `R17`。

# AIH 双栈 Rendezvous：构建、真机回归与剩余门禁

**日期：2026-12-03 · 基线 main：29ed2c79 · 工作分支：feat/networkfabric-dualstack-20261204-main-sync-main-sync2**

## 结论

双栈实现已在 Mac mini M4、实体 Ubuntu MacBook x86_64、AWS Ubuntu ARM64 完成分层验证：

- Mac mini：networkfabric、aihserver、两个 CLI 测试、Race、Vet 通过；新增完整 Rendezvous/QUIC 集成测试的 IPv4/IPv6 loopback 各执行 3 轮通过。
- 实体 Ubuntu MacBook x86_64、AWS Ubuntu ARM64：最新 networkfabric 测试二进制在设备本机执行通过；新增完整 Rendezvous/QUIC IPv4/IPv6 loopback 集成测试各执行 3 轮通过。
- Linux AMD64/ARM64：networkfabric 与 aihserver 测试二进制交叉构建、Vet 通过。
- aihserver 测试包在 Linux 实体设备尚未执行；不能把交叉构建算作真机通过。
- 上述新增 Rendezvous 集成测试在每台设备本机的 loopback 上运行，验证协议完整性，不是 Mac mini↔Book 的公网跨设备链路。

**AIH 原生公网双机 P2P 仍未闭环。** 独立 UDP 探针成功不等于 AIH Rendezvous/QUIC 成功；AWS 当前没有公网 Rendezvous 监听，安全组也没有被修改。

## 实现范围

- IPv4 保留 12-byte v1 地址帧；IPv6 使用版本化 v2 帧。
- TCP/UDP Rendezvous 按地址族绑定；配对双方必须同族。
- 保留节点/服务授权、同 socket UDP 打洞、QUIC TLS 身份验证和路径证据。
- 对 198.18.0.0/15 代理 Fake-IP fail-closed；候选登记阶段提前拒绝并给出 fabric_rendezvous_proxy_fake_ip。
- 不自动改代理、DNS、路由表或系统网络；不把 Fake-IP 转换成猜测的物理 IP。

## 最新代码验证矩阵

| 设备 | 系统/架构 | 实际执行 | 结果 |
|---|---|---|---|
| Mac mini M4 | macOS / arm64 | networkfabric、aihserver、cmd/aih、cmd/aih-server 测试 | PASS |
| Mac mini M4 | macOS / arm64 | networkfabric + aihserver Race；相关包与两个 CLI Vet | PASS |
| Mac mini M4 | macOS / arm64 | 完整 Rendezvous→UDP punch→QUIC TLS 身份→Fabric 握手→32-byte challenge echo；IPv4/IPv6 loopback 各 3 轮 | PASS |
| 实体 Ubuntu MacBook | Ubuntu 26.04.1 / x86_64 | networkfabric 测试二进制；完整 Rendezvous/QUIC IPv4/IPv6 loopback 各 3 轮 | PASS |
| AWS EC2 | Ubuntu 26.04.1 / arm64 | networkfabric 测试二进制；完整 Rendezvous/QUIC IPv4/IPv6 loopback 各 3 轮 | PASS |
| Linux AMD64 | 交叉目标 | networkfabric、aihserver 测试二进制构建与 Vet | PASS |
| Linux ARM64 | 交叉目标 | networkfabric、aihserver 测试二进制构建与 Vet | PASS |

Linux 真机执行使用 Mac mini 构建的对应架构测试二进制，通过现有 SSH 管理连接传输后在目标设备本机运行。新增集成测试在每台设备自己的 loopback 内创建三个独立 Manager（source、target、coordinator），完成 IPv4/IPv6 Rendezvous、同 socket UDP punch、QUIC TLS 节点身份验证、Fabric channel 握手及挑战回显；不经过公网，不证明跨设备 NAT 穿透。AWS/Book 的 aihserver 测试二进制本轮没有执行；其 Linux 结果只记交叉构建/Vet，不记真机 PASS。

## 网络环境事实

| 设备 | IPv4 | IPv6 |
|---|---|---|
| Mac mini | 192.168.31.8 | 有公网 IPv6；代理 utun 接口另有 198.18.0.1 Fake-IP。STUN 通配绑定超时，显式绑定物理 en1 后恢复响应 |
| Ubuntu MacBook | 192.168.3.8 | 只有 fe80:: link-local，无 IPv6 默认路由 |
| AWS EC2 | 私网 172.31.36.89，实例有公网 IPv4 | 只有 link-local，无公网 IPv6 |

Mac mini 到 MacBook 的私网地址不在同一子网，直接 TCP 探测超时。公网 IPv6 双机直连由用户明确降为可选项，不阻塞闭环。

## 公网协调器阻塞

- AWS 当前 aih-server 的管理端口 9527/9528 只监听 127.0.0.1；没有 AIH 公网 Rendezvous TCP/UDP 监听。安全组还将 SSH 22 暴露给 `0.0.0.0/0`，建议后续收敛到管理出口 `/32` 或改用受控运维通道；本轮未修改。
- 通过 AWS IMDS 取得实例与安全组 ID，再用实例角色 + Boto3 `DescribeSecurityGroups` 完成只读检查。安全组 `sg-015eb6d7f7274f60e` 当前仅允许 TCP 22 入站（`0.0.0.0/0`），没有 TCP/UDP 3478；出站 IPv4 全允许。
- 对 TCP+UDP 3478、来源仅限两台设备当前公网 IPv4 `/32` 的 `AuthorizeSecurityGroupIngress(DryRun=True)` 检查返回 `UnauthorizedOperation`；当前 EC2 实例角色没有 `ec2:AuthorizeSecurityGroupIngress` 权限。没有更改安全组、系统防火墙或生产服务。
- 当前运行的 AWS `aih-server` 来自 `1.0.17-rc.1-linux-arm64-22f290d0` 制品目录，启动参数为 `--host 127.0.0.1`；进程环境没有任何 `AIH_NETWORK_FABRIC_*` 变量，Fabric/P2P 未启用。9527/9528 仅监听 loopback。
- 此前临时公网监听探针被执行安全检查拒绝；没有绕过限制重试。安全组只允许 TCP 22 入站（`0.0.0.0/0`），TCP/UDP 3478 均无规则。
- 下一步需要已有且获准的公网协调器，或由有权限的 AWS 管理角色明确授权临时协调器端口（建议 TCP+UDP 3478，并将来源限制为两台设备当前公网出口 `/32`）。当前实例角色不能执行安全组变更；授权与规则确认前不启动公网监听。

## 独立 UDP 探针（不是 AIH 原生 P2P）

12 月 3 日早些时候 Mini↔Book 使用数值 IPv4 STUN 地址取得映射，再以同一 UDP socket 双向直连；两端各收到 241 个认证包。稍后的映射复测中，两台设备分别从 Google STUN 两个端口和 Cloudflare STUN 一个端口取得一致映射；Mini 必须显式绑定物理 en1，通配绑定超时。该结果只证明地址映射/当时 UDP 直连能力，不证明 AIH Rendezvous、QUIC、Relay 回退或 NAT 类型矩阵已通过。

## 可复现命令

~~~bash
go test -count=1 -timeout=5m ./internal/runtime/networkfabric ./internal/host/aihserver ./cmd/aih
 go test -run TestRendezvousQUICIdentityAndDataPlaneIPv4IPv6 -count=3 -v ./internal/runtime/networkfabric
go test -count=1 -timeout=5m ./cmd/aih-server
go test -race -count=1 -timeout=10m ./internal/runtime/networkfabric ./internal/host/aihserver
go vet ./internal/runtime/networkfabric ./internal/host/aihserver ./cmd/aih ./cmd/aih-server

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o /tmp/networkfabric-amd64.test ./internal/runtime/networkfabric
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o /tmp/aihserver-amd64.test ./internal/host/aihserver
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c -o /tmp/networkfabric-arm64.test ./internal/runtime/networkfabric
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c -o /tmp/aihserver-arm64.test ./internal/host/aihserver
~~~

## 证据日志与 SHA-256

Mac mini 本地忽略目录：旧日志 `.test-artifacts/p2p-pr19-current-main-20261203/`；本轮日志与二进制 `.test-artifacts/p2p-pr19-current-main-20261204/`。

| 证据 | SHA-256 |
|---|---|
| mac-tests.log | b686082c4bb7ec32b948e40072b25d20db9942990d29fce6907c9c20f537c044 |
| mac-race.log | 573cc3cb32a9ad4c84377ab46ffe9558c9e7bb584af58c5ae141d2fa2c8bf9e9 |
| mac-vet.log | e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855 |
| mac-aih-server-command-tests.log | 2e9e163254f4348286921477bf91091430ea1e3e2a84f895b40b5b62acba91f4 |
| mac-aih-server-command-vet.log | e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855 |
| book-amd64-tests.log | f3d117b8e785220ab06d232b8b148c4ef5f3b5a558e62d43a334a9148ecbc1e3 |
| aws-arm64-tests.log | 547d10780301a096aad74ee3319a9c5cf173f8c15a1f257e021b2c683d1ac761 |
| networkfabric-linux-amd64.test | aff3db50703a7a211d5857270426ed810eee3c0ef09045d35fba763cbeba9452 |
| aihserver-linux-amd64.test（main 同步后） | 00c49134a33cd3c41cd55dcc189b5100bd742e475e159d7de8dfa1433a8edff5 |
| networkfabric-linux-arm64.test | c1b103a2c0b8b93ca2b9c79e10b0cbe44f5048e00516a5f3f218aa3295c773d5 |
| aihserver-linux-arm64.test（main 同步后） | 69f9c4a154efcc8a448143d222dd19a1169704dbdecc05de4f5d60631305441d |
| rendezvous_integration_test.go | c42324f731296435fab4132ded028a702b618fdfb5ab67ba1a0b549aa2357ec1 |
| mac-rendezvous-integration-race.log（3 轮） | 0e43baa382cb9bd831298da470151c60fdf4c093a18c7940b0ce1230f435df66 |
| mac-networkfabric-full.log | aa189a8b2db42abf064966e153de053c89782fec38a47248f87af8b1c0d0b64d |
| book-rendezvous-integration.log（3 轮） | ef841b1f0011bd33d67c5aeef193aae40afda22c89c2f98ab9a5b3b6dfc8cbb0 |
| aws-rendezvous-integration.log（3 轮） | 7422f4e5d72e2e2afc105efc7f50094c9baec2992b9e404002651efa9b157382 |
| mac-tests-after-integration.log | 9499c72efcd3e8269b87bd67a35b6e75d3719b1eeedca6e8af31ddb8e146c84f |
| mac-vet-after-integration.log | e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855 |
| networkfabric-rendezvous-linux-amd64.test | c290bfba0b0a071930a5c791f63d2f2edbba3bb8dd701a94da0811cf8506a1ec |
| networkfabric-rendezvous-linux-arm64.test | e5f27fdc26f24230b02887038d59fba2f6cc3e3bc6c11954b7004bb115c8128e |

## 2026-12-04：Rendezvous / QUIC 完整集成回归

新增 `TestRendezvousQUICIdentityAndDataPlaneIPv4IPv6`：每台设备独立启动三个内存身份 Manager，在 loopback 上运行真实 TCP/UDP Rendezvous listener，随后执行 UDP token observation、同 socket punch、QUIC TLS peer certificate identity、Network Fabric channel authentication 和 32-byte challenge echo。Mac mini Race 下 3 轮通过；实体 Ubuntu MacBook x86_64 和 AWS Ubuntu ARM64 各 3 轮通过；IPv4 与 IPv6 loopback 均覆盖。

**边界：** 这是协议/实现集成验收，不是跨物理设备网络验收。真实 Mini↔Book AIH 公网 P2P 仍需公网协调器入站 TCP+UDP 3478；当前 AWS 安全组未开放该端口，未作任何规则修改。

## 尚未闭环

1. 获准的公网 Rendezvous 协调器和真实 Mini↔Book AIH IPv4 QUIC 身份握手/双向业务数据。
2. CGNAT、对称 NAT、双重 NAT 与普通 NAT 可达性矩阵。
3. 直连失败自动 Relay，网络恢复后重新尝试直连。
4. 断线重连、地址变化、长时间运行和真实路径证据。
5. 公网 IPv6 双机直连仅为可选增强，不阻塞上述 IPv4 主线。

## 2026-12-04 follow-up: source hygiene and Linux re-test

- Removed two Desktop Commander execution-receipt lines accidentally appended to `rendezvous_integration_test.go`; they caused a Go parser error. The cleaned test file is carried into the main-synchronized branch.
- Mac mini M4 / Darwin arm64: targeted `go test`, `go test -race`, `go vet`, CLI build, and Linux ARM64 test-binary cross-build PASS.
- AWS Ubuntu ARM64: exact PR source `go test -count=1 ./internal/runtime/networkfabric` PASS (5.475 s).
- AWS `internal/host/aihserver` and `cmd/aih-server` physical test attempt did not complete: the temporary build hit the instance disk quota during compile/link. This is an environment/resource failure, not a passing test. The temporary checkout and Go build directory were removed; approximately 2.7 GB disk space was free afterward.
- AWS inbound has no Rendezvous TCP/UDP 3478; the instance role cannot authorize the temporary rule. No security group or firewall changes were made. Native public IPv4 P2P therefore remains blocked pending an authorized coordinator.


## 2026-12-04：主分支同步后的 Mac mini 原生复验

- 分支已同步 `main` 的 RemoteFS 收口提交 `f3824b3d`；当前 PR head merge commit 为 `22f785bdf92b319c7f62529cf617db14445296a8`，`main...PR` 无落后提交。
- Mac mini M4 / Darwin arm64 / Go 1.27.3：`go test -count=1 ./internal/runtime/networkfabric ./internal/host/aihserver ./cmd/aih` 全部 PASS。
- `go test -race -count=1 ./internal/runtime/networkfabric ./internal/host/aihserver` PASS；`go vet` 三个目标包 PASS。
- `cmd/aih` Darwin arm64 原生构建 PASS；Linux ARM64 `CGO_ENABLED=0` 交叉构建 PASS。
- 该轮没有更改或重启 AWS 生产 `com.meadeo.ai_home.service`，没有修改安全组、防火墙或生产 Tailscale 配置。
- 尝试将测试客户端绑定 Mac mini 的 Tailscale IPv4 `100.111.196.96`，内核返回 `EADDRNOTAVAIL`；该地址未配置为可供普通 socket 绑定的本机接口，因此不把用户态 Tailscale 控制/代理路径冒充 AIH 原生 UDP P2P 验收。
- 真实跨设备公网 IPv4 AIH QUIC 仍需获准的 TCP+UDP 3478 协调器；公网 IPv6 双机直连继续为可选项。


## PR #24 合并记录（2026-12-04）

- 双栈 Rendezvous、IPv6 v2 framing、同族配对、Fake-IP fail-closed 与 IPv4/IPv6 loopback 集成测试已通过 [PR #24](https://github.com/madou1217/ai_home/pull/24) 合并到 main。
- Squash merge commit：`c3303adfcb8c2e285f4974a95486a109b86d25ee`。
- 合并不代表真实跨设备 AIH 原生公网 P2P 已验收。AWS 协调器入站 TCP/UDP 3478 仍受 IAM 权限限制；没有修改安全组/防火墙。公网 IPv6 双机直连仍为可选增强。

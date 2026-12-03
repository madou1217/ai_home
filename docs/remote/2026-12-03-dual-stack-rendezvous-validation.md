# 双栈 Rendezvous：构建与跨平台自动化验收

**日期：2026-12-03 · 代码提交：`9635098353e829059777cd5d1c9f0d6b1009f1bd`**

## 结论

双栈 Rendezvous 的代码已在 Mac mini M4 与 AWS Linux ARM64 两个平台完成构建/测试。Mac 端额外通过 race 检测和 `go vet`。

这证明协议编解码、IPv4/IPv6 socket、UDP 观测、同族配对和 Host 配置测试通过；**不代表 AIH 原生公网 IPv4 双物理机 P2P 已通过**。

公网 IPv6 双机直连为可选增强项，不是本项目闭环的前置条件。Ubuntu MacBook 当前只有 IPv6 link-local 地址、没有 IPv6 默认路由，因此没有进行公网 IPv6 双机测试。

## 测试环境

| 设备 | 系统/架构 | Go | 用途 |
|---|---|---|---|
| Mac mini M4 | Darwin / arm64 | go1.27.3 | 原生测试、race、vet、Linux ARM64 交叉编译 |
| AWS EC2 | Linux 7.0.0-1018-aws / aarch64 | 运行交叉编译测试二进制 | Linux ARM64 原生执行 |

## 实际执行结果

| 检查 | Mac mini M4 | AWS Linux ARM64 |
|---|---|---|
| `internal/runtime/networkfabric` | PASS | PASS |
| `internal/host/aihserver` | PASS | PASS |
| Race 检测（两个包） | PASS | 未执行 |
| Go Vet（两个包） | PASS | 未执行 |
| IPv4 / IPv6 TCP+UDP loopback listener | PASS | PASS |
| IPv6 UDP token 观测 | PASS | PASS |
| IPv6 v2 wire / legacy IPv4 兼容 | PASS | PASS |
| 混合地址族配对拒绝 | PASS | PASS |
| Host IPv6 bind 配置 / 异常地址拒绝 | PASS | PASS |

AWS 测试使用 Mac mini 构建的 `linux/arm64` Go 测试二进制，经现有 SSH 管理通道传输后，在 AWS 主机本机执行；不是交叉编译后就算通过。测试结束后已删除 AWS 上的临时二进制。

## 可复现命令

在仓库根目录执行：

```bash
go test -count=1 -timeout=5m ./internal/runtime/networkfabric ./internal/host/aihserver
go test -race -count=1 -timeout=10m ./internal/runtime/networkfabric ./internal/host/aihserver
go vet ./internal/runtime/networkfabric ./internal/host/aihserver

CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go test -c -o /tmp/networkfabric-linux-arm64.test ./internal/runtime/networkfabric
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go test -c -o /tmp/aihserver-linux-arm64.test ./internal/host/aihserver
```

将两个测试二进制复制到 AWS Linux ARM64 后分别执行：

```bash
/tmp/networkfabric-linux-arm64.test -test.count=1 -test.v
/tmp/aihserver-linux-arm64.test -test.count=1 -test.v
```

## 日志留存

Mac mini 本地忽略目录：

`.test-artifacts/p2p-dualstack-20261203-post-rebase/`

| 文件 | SHA-256 |
|---|---|
| `mac-tests.log` | `ea8a062852c0824005b36ca176fd24f541f915d6de4a583e6d29b640eeb7e59f` |
| `mac-race.log` | `04d4cce1452b980678c9eb0d2debe8178f2d34b80e651098a0d8d8f4b06833e6` |
| `mac-vet.log` | `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855` |
| `aws-networkfabric.log` | `a87ca88db21e84a7bfbdf1884b7caf74227dd83b6f9e337d237637cb995c178c` |
| `aws-aihserver.log` | `5046101904f57cb8c294d4a37610f2f4559fd335a596375416494e90a544bfe8` |

日志不包含公网 IP、设备密钥或配对 token。AWS 临时测试文件已清理。

## 尚未完成的验收

1. Mac mini ↔ Ubuntu MacBook：AIH 原生 IPv4 Rendezvous + QUIC 身份握手 + 双向业务数据。
2. 通过已授权、可用的协调器完成双物理设备验收；不能把 loopback 或 SSH TCP 隧道当成公网 UDP P2P。
3. 不同 NAT / CGNAT / 对称 NAT / 双重 NAT 的可达性矩阵。
4. 直连失败自动 Relay，网络恢复后重新尝试直连。
5. P2P 物理链路的重连、长时间运行和路径证据。

公网 IPv6 双机直连不列入上述阻塞项；本地 IPv6 实现与自动化测试继续保留。

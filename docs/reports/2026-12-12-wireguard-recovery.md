# WireGuard 恢复、插件业务与 Pages 交付验收

核对时间：2026-12-12 23:08（Asia/Shanghai）。本报告续接[22:00 的现场记录](2026-12-12-transport-pages-current.md)，保留此前真实失败及其时间边界。

当前 Windows / Mac 的七条文件传输路径，以及经 WireGuard 路由的私网主机地址，均有双向内容校验证据；最新两端探测为 8/8 ready。远程桌面由插件启动，媒体主路是原生 QUIC。独立多出口聚合仍缺第二条真实出口；精确输入到显示延迟与 24/48 小时无故障稳定性没有完成验收。

## WireGuard 修复与部署

独立插件仓库 `aih-plugin-wireguard` 的 main 已推送 `afb949d` 和 `0dad81f`，双端已安装同一个可信签名的 **0.2.25** 包：

- 启动和重启在同一次已授权系统操作中读取公开握手信息，最多等待 12 秒，不再为启动结果额外弹诊断授权。
- macOS 重启前清理本接口的旧映射，等待合法 utun 名称、实际 Unix socket 和可读取的 WireGuard 接口就绪，再读取握手。此前只等待 `.name` 文件存在，会把旧映射或尚未就绪的新接口当成可用接口，产生 `Unable to access interface` 误报。
- macOS 停用使用同一个持久 LaunchDaemon 生命周期，移除对应服务与 root 配置；保留命令真实错误。
- Windows 启动已有近期握手时显示握手已验证，避免成功状态仍提示等待验证。
- 普通状态轮询不请求管理员授权。授权取消、超时、接口运行和真实握手继续分开判断。

签名包 SHA-256 为 `9761bed63c5f6f84e5a38daf4475b368200dc2d919dea4361185e72d09d9ff54`，keyId 为 `network-wireguard-local`，两端签名验证成功、权限声明与上一版一致。

Mac 重启请求 `4d075c3b` 成功，退出码 0；在 22:56:32 读到新配置对端的近期握手，结果为 `wireguard-tunnel / verified`、证据传输为 `wireguard-udp`。Windows 前一轮合并启动也已读到真实 `wireguard-udp / verified` 握手。公开快照有效期为 180 秒，过期只表示当前没有新的公开诊断快照，不能据此认定数据面断开。

两端插件业务页可直接配置、启停、重启、查看回执与验证对端业务。实际浏览器在 Windows 的 v0.2.25 页面点击“验证对端业务路径”，显示“WireGuard · 对端业务已验证”，对端身份、文本和文件监听检查通过；没有为该业务验证触发新授权。

## 双向文件验收

每项使用新生成的随机文件，逐条强制选路，核对接收大小、完整 SHA-256 和发送端本次新完成的 `lastTransferTransport`。验证时间必须晚于样本创建时间；传输未完成时不能提前读取旧的完成记录并恢复自动选路。现场曾发生这种提前复核，相关样本不计入通过表，另用新样本完成复验。

| 业务路径 | Windows → Mac | Mac → Windows | 每个方向样本 |
| --- | --- | --- | --- |
| 原生 QUIC P2P | 通过 | 通过 | 256 KiB |
| Tailscale | 通过 | 通过 | 256 KiB |
| Rendezvous | 通过 | 通过 | 256 KiB |
| SSH 隧道 | 通过 | 通过 | 256 KiB |
| Fabric 中继 | 通过 | 通过 | 256 KiB |
| Server Relay | 通过 | 通过 | 256 KiB |
| WireGuard，0.2.25 重启后 | 通过 | 通过 | 1 MiB |
| 私网主机地址，经 WireGuard 路由 | 通过 | 通过 | 1 MiB |

汇总为 **16/16 方向通过**。23:03 的双端最新探测同时报告 8/8 ready。前六项沿用当晚已完成的逐路实传，后两项为本轮重启后的新内容复测；不能解释为 16 项同时并发通过或任意文件大小都已覆盖。

WireGuard 重启后 Windows → Mac 的样本 SHA-256 为 `84bf2d576806a3e940318fcf64d204c6ac07a802d1a0ba710ca9701cd4717afc`，反向为 `60b2b0165efe6508d83fdfbaf442cfaaa825233ea87361a053a9058980365821`。两者落地内容与来源一致，发送完成路径均为 `wireguard`。

私网项验证的是两个指定主机地址的双向路由，页面明确显示“LAN 地址（WireGuard 路由）”。它共享 WireGuard 隧道出口，不能当作同局域网直连、整个子网互通或第二条独立网络。操作结束恢复两端 `preferredTransport=auto`、`transferLanes=1`，没有重新传输用户已删除的原 ZIP。

本表只证明本轮样本可达和内容正确。已有一次 Server Relay 接收约 96 秒，以及协调器瞬时失败记录，均保留；不据此承诺所有路径相同速度、低延迟或长期无故障。

## 插件启动、请求取消与单出口行为

主仓库 `4fa5465ad` 已实现插件启动与物理接口分组，`7e8e47866` 提供独立设备插件工作区，`ea33871c3` 保留有诊断问题时的业务控制。实际入口为 `/ui/plugins?plugin=remote-desktop.apps` 与 `/ui/plugins?plugin=network.wireguard`；原 Toolkit URL 仅保留兼容导航。

23:03 再次从正式桌面业务 API 启动，返回 `ok=true`、`launcherPlugin=remote-desktop.apps`。随后 `connected`、`bridgeHealthy=true`、Mac Moonlight 进程运行，主路 `quic-p2p-ipv6`，累计接收约 618 MB，桥 RTT 16 ms。该 RTT 不是按键到画面显示延迟。

真实双机取消验收已记录：发起连接 150 ms 后关闭 HTTP 请求，后台仍完成连接并保持健康；连接中显式调用断开后，状态保持 disconnected，后续可重新连接并通过插件启动。HTTP 取消不再等同于用户要求断开。

单出口 aggregate 模式复测中，四条传输连接只有一张绑定物理网卡。采样期间仅 primary 的媒体流量持续增长，其余为 standby，`aggregationActive=false`。同一 IP 的不同端口、同一网卡的 IPv4/IPv6、Tailscale 和中继均不能证明独立出口，2 Mbps 宽带不会因四个连接变成 8 Mbps。用户当前无法提供第二出口，因此独立聚合的吞吐叠加与独立断路验收继续未完成。

## 文档与 Pages

正式 README、能力清单、指南与 Pages 保留原始 Logo，聚焦 CLI、AIH Server 和 Server 附带的 Web 工作台；Lumen、Translation、Markdown 与远程桌面专项只保留日期工程记录，不进入正式核心指南。

既有 Pages 成功部署 `e2e42909b`，工作流 [48983200013](https://github.com/madou1217/ai_home/actions/runs/48983200013)；21 个线上文件 HTTP 200 且字节与该部署提交一致。Logo SHA-256 保持 `64d204731532ff73e6a3a488143a10c9f077e25367bdca550767b0c4b2735dfd`，退役的五个专项指南返回 404。

本轮实际浏览器追加核对模型请求失败场景：场景切换、单步至步骤 3、原始错误终态正常；此前 Server / 工作区切换与自动播放验收保留。流程明确是处理顺序说明，不生成实时设备或请求成功状态。本文随新文档提交发布，最终工作流与线上字节校验记录追加在证据目录。

## 审查、证据与保留项

采用 self_review，核对四个插件变更文件、有限等待、服务归属、错误回执、权限不变和公开诊断边界。Python AST、macOS 启停 shell 语法、插件校验及 `git diff --check` 通过；没有新增测试用例。Windows 和 Mac 的正式插件诊断均返回 issues 空列表。

原始证据保留在双端 `.test-artifacts/transport-final-20261212/`，不提交二进制、临时脚本或证据 JSON：`combined-repaired-acceptance.json`、`startup-ready-restart-Darwin.json`、`authorization-receipt-upgrade-0.2.25-*.json`、各 send/receive/verify 记录、`closure-final-paths-*.json`、`closure-final-plugin-launch-Darwin.json`、`closure-final-desktop-Darwin.json`、`pages-publication-current.json`。

未完成项继续明确保留：第二真实出口与独立聚合吞吐、精确输入到显示延迟（用户选择跳过录像测量）、24/48 小时无故障稳定性。保留用户指定的 `perf/memory-20261210` 活动 worktree、插件仓库原未跟踪 `SHA256SUMS` 和其他会话的源码改动；本阶段没有新增临时分支。

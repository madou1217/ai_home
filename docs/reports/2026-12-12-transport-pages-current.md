# 插件启动、传输路径与文档发布续验

核对时间：2026-12-12 22:00（Asia/Shanghai）。本记录是当日现场工程验收，保留此前记录的时间边界。

续验：23:08 已恢复 WireGuard 与私网主机地址的双向业务，并验证插件重启和近期握手，见[恢复交付报告](2026-12-12-wireguard-recovery.md)。下文为 22:00 的失败快照，不能视为后续当前状态。

当前结果：远程桌面通过插件启动，原生 QUIC 数据面运行；六条文件路径双向内容校验通过；WireGuard 当前不可用，经隧道路由的私网地址也未通过。不能用早先通过的记录证明此刻七路径全部可用。

## 已定位并交付的修复

主仓库 `ea33871c3` 修复插件诊断读取：诊断报告的 `ok=false` 表示报告中有问题，前端仍应展示插件业务控制；HTTP 请求错误继续正常报错。前端已成功构建并部署，实际浏览器可见插件独立业务页与 WireGuard 的配置、启停、重启、私网路由、握手验证和授权回执操作。页面入口为 `/ui/plugins?plugin=network.wireguard`；远程桌面为 `/ui/plugins?plugin=remote-desktop.apps`。旧 Toolkit 入口只是兼容跳转。

独立 WireGuard 插件仓库 `main` 已提交并推送 `451f8b7`，版本 `0.2.22`：

- Windows 以系统 ShellExecuteEx 发起显式管理员请求，以前台窗口为所有者；原生错误码保留，取消代码 1223 不再丢失于 PowerShell 异常包装。
- 用户等待超时后保留该请求的受保护脚本与回执位置，允许核对晚到结果；单纯超时不记为执行成功。普通状态读取不弹授权。
- 启用私网回程时在同一次已授权操作中读取公开握手信息，减少单独诊断授权。
- 延续网卡 GUID 校验与恢复记录，网卡索引变化不应覆盖原恢复值。

两端宿主均安装启用相同可信签名包，SHA-256 `1ba313adf9214fe6eabee87a14e7a6d7304565929fe4f9435e1ce2144d68aafd`，keyId 为 `network-wireguard-local`；权限声明与上一版本相同。Python AST、插件校验、diff 检查通过，Windows 宿主诊断 issues 为空；这些检查不代替管理员操作的成功验收。没有新增测试用例。

## WireGuard 当前实际失败

Mac 保存的 Windows IPv6 Endpoint 已不在 Windows 当前地址列表内，插件已保存修正后的端点，但重启未获有效授权回执，不能称配置已应用。当前 Windows 以太网索引为 27，WireGuard 为 11；先前恢复记录保存过索引 21 和 81，因此必须按 GUID 确认接口后处理。

本轮 Mac 重启请求 `c46b8ae9` 在远程实屏确实显示 Darwin Bootstrapper / Allow Access 密码框，180 秒后为 authorization-timeout。新版 Windows 私网回程请求 `ea684037` 为 authorization-timeout，没有操作开始或成功回执。consent.exe 曾在控制台会话 1 出现，但不能据此判断用户看见或批准了窗口。

现场双方隧道地址不通，Lumen 验证将 WireGuard 标为 unavailable；私网路径同样不可用。保留恢复记录，不把接口存在或旧 diagnostics.json 视为当前握手。后续需在目标设备完成一次实际可见的系统授权，再验收近期握手、双向文件、私网回程、隧道重启后恢复；本报告不将这些项目标为完成。

## 文件内容验收

本轮逐条选定路径，Windows 与 Mac 各发送随机 256 KiB 文件，核对接收文件大小、SHA-256，以及发送端 lastTransferTransport。以下 12 个方向均通过：

| 路径 | Windows → Mac | Mac → Windows |
| --- | --- | --- |
| 原生 QUIC P2P | 通过 | 通过 |
| Tailscale | 通过 | 通过 |
| Rendezvous | 通过 | 通过 |
| SSH 隧道 | 通过 | 通过 |
| Fabric 中继 | 通过 | 通过 |
| Server Relay | 通过 | 通过 |
| WireGuard | 当前失败，待系统授权修复 | 当前失败，待系统授权修复 |
| 私网地址路径 | 未通过 | 未通过 |

Windows → Mac 的 Server Relay 接收阶段用时约 96 秒；本轮只证明样本内容和承载路径，不据此承诺低延迟或大文件性能。操作后两端恢复 preferredTransport=auto、transferLanes=1。未重新创建或传输用户原先删除的 ZIP。

## 桌面与单出口

21:58 Mac 正式业务启动返回 HTTP 200、ok=true、launcherPlugin=remote-desktop.apps。随后状态为 connected、bridgeHealthy=true、Moonlight 进程运行，主路为 quic-p2p-ipv6，已收约 247 MB。实际远程画面可见 Moonlight，当前桥计数不能代替光学输入到显示延迟或完整丢帧统计。

现场四条连接为两条同网卡的 QUIC（IPv6 与 IPv4 STUN）、Tailscale TCP-MUX 和云中继；一个 primary，其余 standby。绑定物理接口数为 1，aggregationActive=false。相同 IP 不同端口没有新增带宽，2 Mbps 单宽带不会变成 8 Mbps。独立聚合还需要第二条真实出口，用户当前无法提供；保持该项未验收。

网页请求取消与显式断开行为沿用已保存的真实双机验收，本轮核对代码仍保留独立建连生命周期和显式取消，不把 HTTP 取消直接当作用户断开。原生 P2P 桌面运行不等于所有方向、长期稳定性或精确端到端延迟已完成。

## 正式文档与 Pages

正式文档继续聚焦 CLI、AIH Server 与其附带 Web 工作台，保留原始 Logo。Lumen、Translation、Markdown 和远程桌面专项不纳入正式核心指南；工程记录留在日期报告中。

线上 Pages 对应部署提交 `e7eb9ffc10520393543b3a97095d5cf6a6102c9e`，工作流 [48952709928](https://github.com/madou1217/ai_home/actions/runs/48952709928) 成功。逐文件 HTTP 200 且内容与部署提交一致；原始 Logo SHA-256 保持 `64d204731532ff73e6a3a488143a10c9f077e25367bdca550767b0c4b2735dfd`。已退役的专项指南在线均返回 404。

实际浏览器操作通过：单步从步骤 1 到 2、切换 Server 与工作区场景、播放至步骤 4 完成。生成校验通过：6 项能力、3 个交互流程、10 个指南、307 个本地链接；脚本语法检查通过。流程是已标明的处理说明，不伪造实时服务成功状态。

## 证据与审查

原始证据位于双端 `.test-artifacts/transport-final-20261212/`：

- combined-live-acceptance.json 与各 send/receive/verify 日志：12 个方向、内容哈希及实际路径。
- current-routes-Windows.json：六路 ready、WireGuard 与私网不可用。
- plugin-launch-current-Darwin.json、desktop-latest-Darwin.json：插件启动与原生桌面状态。
- refreshed-tunnel-Darwin.json、private-routing-enable-private-routing.json：系统授权超时结果。
- authorization-receipt-upgrade-0.2.22-*.json：签名包与宿主安装启用结果。
- pages-publication-current.json：线上文件、退役路径、原始 Logo 与交互核对。

采用 self_review，审查源码 diff、依赖文件、权限声明、凭据边界和实际业务结果。已验证修复按显式路径提交。保留原未跟踪 SHA256SUMS、其他会话的缓存目录及用户要求保留的 perf/memory-20261210 工作区。

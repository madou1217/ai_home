# 插件业务入口、桌面与 Lumen 传输验收（2026-12-12）

截至北京时间 06:25，本轮已核对正式双端进程、源码提交、插件业务页、实际桌面画面和文件内容。七条跨网路径通过双向内容校验。LAN 直连、第二条独立网络出口和 WireGuard 最新公开握手记录仍有未满足条件，不能报告为全部闭环。

## 修复与提交

主产品 `main` 已包含以下修复，并已现场核验远端 `refs/heads/main` 为 `8bff653cbc24ef85b2fe7eda7412e631703e27b1`：

| 提交 | 结果 |
| --- | --- |
| `e038d9243` | 插件功能页按已加载贡献项提供网络连接、应用安装、运行实例、证书及账号操作；明确提示尚未接入的能力，不能只凭插件已安装判断业务可用 |
| `1f5594030` | 协调路径验证实际对端身份及文本、文件监听；修复指定路径文件内容发送 |
| `22b2528cc` | 桌面启动通过 `remote-desktop.apps`，核验启动后的实际进程；按绑定物理网卡和公网出口证据识别独立路径 |
| `8bff653cb` | 页面请求取消不再中断已开始的桌面会话准备；显式断开使用独立取消原因并回到 disconnected 状态 |

本轮在独立 WireGuard 插件仓库修复诊断错误处理，`main` / 远端 `main` 为 `b6f72ba3c165a0077b27e8f436a59046556531c0`，版本 `0.2.14`。Windows 授权超时或读取失败、macOS 授权取消/超时/字段不完整有明确错误，不再把读不到信息当成没有握手；状态说明公开记录 180 秒有效期。失败的诊断操作不展示上次操作的输出。普通状态轮询不自动弹授权窗口。

两端安装的是相同可信签名包，摘要 `a004d8facb4eb0102bad3b21419296a627209b8ff24ea0308e14f444867e2d0a`。升级前后权限声明一致。Windows 插件运行诊断返回 healthy=true、issues=[]；既有未签名插件等 warning 不等于本次业务全部已验证。

## 业务入口和启动

入口为 `/ui/toolkit?panel=native-resources&plugin=remote-desktop.apps`，即「开发工具 → 插件与资源 → AIH 能力插件 → 远程桌面 → 功能」。旧远程桌面面板链接归一到插件工作区。Toolkit 保留容器和导航；安装、启动、停止由插件贡献项调用完成。

真实浏览器页面已检查远程桌面功能、配对、插件应用管理、传输连接状态，以及 WireGuard 的安装、配置、启停、重启、探测和握手验证入口。页面使用行内状态，没有用大面积告警卡代替业务内容。当前活跃插件贡献项均能映射到现有业务适配器；本轮逐页现场检查范围为远程桌面和 WireGuard，不据此声称所有插件业务逐项实测完成。

`canceled-connect-acceptance.json` 记录以下真实双机操作全部通过：

- 发出 connect 请求 150 ms 后关闭 HTTP 连接，会话仍完成并保持 connected。
- 建连期间显式 disconnect，状态回到 disconnected，lastError 为空。
- 再次连接并启动 Moonlight，响应 `launcherPlugin=remote-desktop.apps`，客户端进程实际运行。

## 单宽带与多路连接

相同 IP 的不同端口、同一物理网卡的 IPv4/IPv6、Tailscale 和云中继都可能共用接入带宽，不能将 lane 数当成独立出口数。2 Mbps 的线路不会因为四个连接变成 8 Mbps。

调度器仅在健康路径具有不同绑定网卡和不同公网出口证据时将其加入聚合池；其余连接保留为备用。真实 aggregate 模式的五次快照均为 4 个传输连接、1 个物理网卡、aggregationActive=false，随后恢复 auto。

Windows 当前唯一在线物理接口为以太网（192.168.3.76/24），Wi-Fi 已断开；Mac 使用 en1（192.168.31.8/24）。当前没有第二条独立出口，未验收带宽叠加增益、独立出口故障切换。

## Lumen 实际内容传输

05:49 开始的一轮验收对每条路径分别强制选择，双向传输随机 256 KiB 文件，核对落地大小、SHA-256 和发送端最新实际路径记录。14/14 通过：

| 路径 | Windows → Mac | Mac → Windows |
| --- | --- | --- |
| QUIC P2P | 通过 | 通过 |
| Tailscale | 通过 | 通过 |
| WireGuard | 通过 | 通过 |
| Rendezvous | 通过 | 通过 |
| SSH 隧道 | 通过 | 通过 |
| Fabric 中继 | 通过 | 通过 |
| Server Relay | 通过 | 通过 |

WireGuard 插件升级后 06:17 再次强制该路径，双向各 1 MiB，同样核对大小、SHA-256、最新发送路径，2/2 通过。两端路径探测也均报告上述七条 ready。

LAN 直连未通过。两端分别为 192.168.3.0/24 和 192.168.31.0/24，Mac 到 Windows 私网地址仍走本地默认路由，没有双向互通的局域网路由。页面明确显示不可达且禁止强制选择。不能用公网 QUIC、Tailscale 或 SSH 冒充 LAN 直连；后续需两端同局域网或配置双向路由后实测。

验收后两端恢复自动优选、transferLanes=1、同步开启；06:23 状态无 inFlight、无同步错误。这里没有重新创建或传输用户之前删除的原 ZIP。

## 桌面实流

06:19 的正式 Mac 状态为 connected、bridgeHealthy=true、Moonlight 运行中，主路 `quic-p2p-ipv6`，4 个连接、1 个物理网卡、aggregationActive=false，RTT 17 ms，接收约 214 MB，接收端桥丢弃计数为 0。不能把桥计数当成完整端到端网络丢包率。

06:22 经 Windows 的「model的Mac mini」远程窗口实际看到 Mac Moonlight 画面与统计叠层：1280×720、HEVC、约 30.10 FPS，网络丢帧 0.00%、抖动丢帧 0.00%，平均网络延迟约 40 ms，解码约 1.57 ms，主机处理平均约 4.4 ms。该截图观察没有持久保存；未将网络延迟冒充输入到显示的端到端延迟。上轮真实按键接收日志为 `desktop-final-input-received.log`，记录 K received；本轮没有再次执行人工输入。

## 构建与产物

- 正式 Windows 可执行文件 SHA-256：`f3a901676703e9d5c0a9cdac67f6a239da32563090942235e6397839055b8b97`。
- 正式 Mac 可执行文件 SHA-256：`a3fb6c0337bc099438ff86d729bbdec85e31710f865276ba1fee7cdf523c0f14`。
- Windows / Darwin Go vet 与构建原始记录 exit 0。
- 本轮 TypeScript 检查 exit 0。
- 最初直接执行 web 构建遗漏 npm 注入的 node_modules/.bin 路径，报 spawn max ENOENT；补齐构建环境后在同一提交执行正式 build-locked 脚本 exit 0。失败与通过日志均保留，没有把失败记录改为成功。
- WireGuard 修改执行 Python AST 语法检查、git diff --check、签名打包、两端宿主安装启用和真实双向业务传输；没有新增测试用例。

## 未完成条件和证据

1. LAN：等待同局域网或双向路由条件。
2. 独立多网络聚合：等待第二条不同宽带/移动数据出口；用户此前选择先完成 P2P 与桌面。
3. WireGuard 最新公开握手记录：用户上一轮已报告双端授权；本轮没有拿到新的成功回执，Windows 返回授权未完成或读取失败、Mac 返回授权超时，记录未刷新。实际 WireGuard 业务传输通过不等于握手诊断入口通过；没有再次自动循环弹窗。

原始证据均在两端 `.test-artifacts/plugin-business-ui-20261212/`，包括：

- `route-acceptance-20261212-054904.json`：七路径、双向文件和实际路径证据。
- `route-acceptance-20261212-061734.json`：升级后 WireGuard 双向 1 MiB。
- `canceled-connect-acceptance.json`：页面取消、显式取消、插件启动。
- `single-egress-aggregate-live-review.json`：单物理接口 aggregate 模式实测。
- `continued-final-mac-desktop.json`：桌面当前主路与接收计数。
- `windows-diagnostics-014-verify.json`、`mac-diagnostics-014-verify.json`：新的诊断失败语义。
- `continued-final-web-correct-path.json` / `.log`：前端成功构建记录。

本轮采用 self_review，审查完整 diff、明确异常类型、状态与凭据输出边界、签名与权限对比、真实内容及路径验证。工作在已有 main，没有新建临时分支；用户要求保留的 perf/memory-20261210 worktree 继续保留，未清理他人未提交文件或发布校验文件。

# WireGuard 授权回执续验

日期：2026-12-12，时区 Asia/Shanghai。

用户本轮反馈两端均已授权。本轮实际核查没有取得新的握手诊断成功回执：Windows 与 Mac 的 diagnostics.json 仍分别停留在 02:10:07 和 02:10:23，不能据此报告当前握手。

## 本轮定位与修复

- Windows 普通权限调用 wg show lumen latest-handshakes 实际返回 Permission denied，退出码 1。生成的诊断脚本语法检查通过。
- 经宿主 network.wireguard.connector 各发起一次 verify-handshake：Windows 实际出现 PowerShell UAC，最终返回授权未完成或读取失败；Mac 的 launchctl 作业与 SecurityAgent 运行，实际远程画面可见 Darwin Bootstrapper 管理员密码框，最终等待 180 秒超时，临时状态文件始终为空。未取得授权后的命令开始或完成证据。
- 没有再次自动循环发起授权。系统窗口须由用户处理；对用户已授权的反馈，仅记录为反馈，不替代命令回执。
- 原插件将 Windows 取消/命令失败合并为一句错误，Mac 清理临时文件后丢失阶段。本轮在插件增加独立 authorization_receipt.py，原子保存 authorization.json：请求编号、操作、请求/更新时间、阶段与数字退出码。阶段区分未启动、授权取消、授权超时、命令超时、命令失败、无效回执和成功。记录不包含命令、凭据或原始输出。
- 状态轮询不触发授权。仅原有显式操作发起系统授权；插件权限声明无增加。

## 交付与验证

- 插件仓库 main 提交 fea7793，已推送 origin/main。
- WireGuard 0.2.15，两端宿主安装启用成功，可信签名 keyId=network-wireguard-local。
- 两端相同包 SHA-256：8d45ece15aabdd0629571c3a972fda63a9054db87b3289f884cff8ae4a3b317d。
- Python AST 检查通过；Windows 生成的内层/外层 PowerShell 均经真实 PowerShell 解析，错误数为 0；git diff --check 通过。没有新增测试用例。
- 0.2.15 部署后强制 WireGuard 双向各传随机 256 KiB，接收文件大小、SHA-256、发送端最新实际路径均匹配，2/2 通过：route-acceptance-20261212-065048.json。
- 部署前本轮同样实传 2/2 通过：route-acceptance-20261212-063959.json。
- 读状态探测通过；未对 0.2.15 发起新的系统授权，因此本次新增授权回执各阶段的人工流程尚未完成真实验收，不能宣称握手诊断入口已闭环。
- 两端已恢复 preferredTransport=auto、transferLanes=1、同步开启，状态没有 inFlight 和同步错误。

本轮采用 self_review，核查完整 diff、回执内容、权限和签名以及真实文件传输。插件原有未跟踪 SHA256SUMS 保留，主仓库其他会话的 __pycache__ 保留。

## 当前桌面与路径

06:52 Mac 实际状态 connected，bridgeHealthy=true，Moonlight 运行；主路 quic-p2p-stun（IPv4 UDP 打洞直连），RTT 13 ms，4 条连接、1 个物理网卡、aggregationActive=false，累计接收约 438 MB。接收桥累计丢弃 1，不能将桥计数当成 Moonlight 端到端丢帧统计。

06:42 实际远程画面可见 Moonlight 1280x720、HEVC、30.06 FPS，网络/抖动丢帧均 0.00%，平均网络延迟 26 ms；该次画面未另存本地截图。与上轮相同，本轮没有新增人工按键验收。

两端 Lumen 状态报告 QUIC P2P、Tailscale、WireGuard、Rendezvous、SSH、Fabric relay、Server relay 均 ready。除 WireGuard 本轮新增实传外，其余六条沿用前一阶段真实验收，不声称本轮全部重测。

LAN 仍为不可达：两端是不同私网，缺双向路由。独立多网络带宽聚合仍缺第二条真实出口。不能以虚拟隧道冒充 LAN，也不能以连接数冒充独立宽带。

## 继续条件

WireGuard 当前数据面可用。最新握手诊断需要对升级后的单次显式请求取得有效系统回执，并核对 configured peer 的近期握手与收发计数；用户此前反馈已授权的旧窗口结果不复用。LAN 与独立出口聚合继续保留原条件，未标为完成。

# P2P 与远程桌面验收（2026-12-11）

当前环境的双向 HTTPS 内容同步、QUIC P2P 视频传输、桌面低网络延迟及多次重连已有实测证据。完整交互验收仍保留一项人工键盘输入确认；独立多网络聚合按用户决定暂缓，两端各只有一条物理上行。

## 实现与配置

- 双向 Lumen 正式入口为 Tailnet HTTPS。已验证双方真实正文及 SHA-256 一致；目标域名为各端对应的 .ts.net 名称。
- 直连 QUIC 的 socket 绑定到真实物理接口。Mac 验收记录为 en1，有本地地址、公网映射及实际媒体字节。
- 自动模式优先健康 QUIC，媒体包逐次发送到最佳路径，发送失败尝试备用路径。TCP、Tailnet TCP 和云中继继续保持可用，自动模式的状态显示为 standby。
- 修复前自动模式可把视频在 UDP、TCP 及中继间分流；显式冗余模式会增加重复流量。对照实测中，原冗余配置丢帧 6.06%，单条 QUIC 为 0%。
- 用户主动选择的 aggregate/redundant 模式继续保留原策略，本次修改只调整 auto 模式。

## 实测结果

参数为请求 1920×1080 / 60 FPS / HEVC / 5 Mbps。实际帧率如表，不据请求值声称达到稳定 60 FPS。

| 场景 | 运行秒数 | 平均网络延迟 | 网络丢帧 | 渲染 FPS |
|---|---:|---|---|---:|
| 原配置：冗余 | 90.4 | 23 ms (variance: 16 ms) | 6.06% | 40.79 FPS |
| 对照：单条 QUIC | 92.27 | 40 ms (variance: 33 ms) | 0.00% | 36.73 FPS |
| 修复：静态桌面 | 75.99 | 9 ms (variance: 4 ms) | 0.00% | 10.67 FPS |
| 修复：断开重连 | 60.76 | 26 ms (variance: 21 ms) | 0.00% | 19.04 FPS |
| 修复：持续运动 | 60.79 | 16 ms (variance: 11 ms) | 0.00% | 48.40 FPS |
| 修复：再次重连 | 38.01 | 39 ms (variance: 37 ms) | 0.00% | 50.24 FPS |

持续运动的 12 个采样全部为 quic-p2p-stun 且桥健康，累计接收 13,986,055 字节，桥 RTT 8–34 ms。该轮网络平均延迟 16 ms、解码 1.69 ms、主机处理平均 3.8 ms、帧队列 10.75 ms、渲染 0.46 ms。16 ms 是 Moonlight 网络统计，未冒充物理按键到光子的端到端延迟。

## 验收边界

- **P2P 媒体传输：通过。** 正式双端进程、物理接口绑定、实际媒体字节及客户端日志相互印证。
- **桌面低延迟与重连：在本轮空闲宽带窗口通过。** 持续运动和多次重连的网络丢帧均为 0%；运动场景实际渲染约 48–50 FPS。
- **远程键盘输入：待人工确认。** macOS 明确返回 osascript is not allowed to send keystrokes (1002)，自动注入未通过；没有绕开系统权限。Windows 临时验收窗口记录 Mac 端人工按 K 的结果。
- **独立多网络聚合：暂缓。** 6 条已连接 lane 包含同一物理接口上的 QUIC、Tailnet 和中继，不构成独立网络出口证明。
- **带宽争用：仍受真实网络容量限制。** 暂停系统大下载后效果显著改善，不能承诺宽带满载时维持相同延迟。

## 验证与交付

- macOS arm64、Windows amd64、Linux amd64 的相关 go vet 均通过；macOS 与 Windows server/CLI 成对构建并部署，Windows 安装产物 SHA-256 为 855152928fbe38bec6baa4b01f6cf44bbfba84a7011609f96f537847e8c88433。
- 本次调度源码仅修改 internal/runtime/remotedesktop/multipath_scheduler.go。并行会话的 markdown-desktop 改动及 perf/memory-20261210 worktree 保留。
- 先前四个网络修复已推送并核验远端 main 为 52338f0ad63d0ac5db57db1bb2ce6c9bdab9b93d。Git 使用本次任务代理租约及现有 SSH 身份，结束释放租约。
- 原始证据位于 .test-artifacts/network-closure-20261211/，关键摘要、日志与恢复包另存 Windows C:/Users/madou/.codex/reports/network-closure-20261211/。
- 未新增测试用例。验证使用真实双机同步、部署进程和 Moonlight 实流。

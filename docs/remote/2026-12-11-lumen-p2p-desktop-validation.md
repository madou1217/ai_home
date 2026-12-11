# 2026-12-11 Lumen 公网 P2P 与桌面实测

## 结论与验收边界

本记录针对用户当前 Windows 11 与 Mac mini 的正式 Lumen/AI Home 环境。P2P 数据面已经实际建立；远程桌面低延迟稳定性与真实输入仍未全部验收。两端各只有一条宽带出口，IPv4/IPv6、多条 UDP socket 或多个 lane 均不计为独立多网络聚合。用户已同意先完成 P2P 与桌面，独立出口聚合等待第二条真实网络。

| 项目 | 当前证据 | 状态 |
|---|---|---|
| Windows ↔ Mac 公网直连 | QUIC IPv4 STUN 与全局 IPv6；socket 绑定真实物理接口，Mac 为 en1，Windows 为以太网；有实际媒体字节 | 已验证当前设备间直连 |
| 管理入口 | Tailnet HTTPS Serve，现有身份认证与会话证书指纹校验 | 已实际使用 |
| 桌面持续运动 | 一轮 304.40 秒：58.03 FPS、平均网络 30 ms、网络丢帧 0.62%、抖动丢帧 0.01%；约 92 MB 媒体经 QUIC，TCP/中继无媒体 | 单轮改善成立 |
| 重连稳定性 | 随后一轮 304.46 秒：41.86 FPS、平均网络 77 ms、网络丢帧 14.09%，约 3 分钟时出现约 1218 ms 控制延迟与多 lane 重建 | 未通过稳定性验收 |
| 最新队列修复后的运动验收 | 短轮连通性成立，但 Windows 实际截图显示锁屏，本轮已中止并记录为无效运动样本 | 待用户解锁后复验 |
| 真实画面与 Mac 输入 | 用户反馈未看到 Moonlight；尚无可归因于本轮 Mac 手动输入的确认 | 待验收 |
| 独立多网络聚合 | 两端各一条出口，无第二条独立网络 | 按用户要求延后，未闭环 |

## 本轮故障分析与修复

重连失败样本中，同一 session 的 QUIC lane 在约 165–192 秒间逐条消失、重建，累计接收计数随 lane 替换而回落；不能将此回落解释为文件或媒体回退。此前实现对 QUIC SendDatagram 施加 250 ms 外层等待，超时主动 Close 整条 lane，再串行尝试其他 lane。quic-go 的发送队列会在拥塞时阻塞，因而该策略会把短时拥塞升级为重连，并可能让控制包依次等待多个 lane。

修复采用每 lane 固定容量媒体队列与单个发送 worker：队列满或 worker 已阻塞时立即返回拥塞，过期队列项丢弃；不再因单次媒体发送等待关闭 QUIC。已经交给 quic-go 的 datagram 无撤回 API，不能据此承诺严格的 100 ms 线速发送上限。补充连接关闭原因日志，并释放短控制流的接收方向，避免持续心跳持有流额度。新 lane 的 RTT 从首个实际探测取值，取消虚构的 10 ms 初始值。

同时收敛已有修改：多 lane 时保留一个物理 IPv6 socket 和 IPv4 回退；主机按客户端候选地址族建 socket；自动模式对同族的小 RTT 波动保持当前健康路径；WebSocket 媒体队列项有 100 ms 过期时间，可靠 TCP 帧不按媒体过期处理。WebSocket 写失败仍会关闭对应连接，这是该库的连接语义，需在真实故障切换验收中观察。

## 验证与交付要求

- 不新增测试用例，使用三平台 go vet、实际交叉构建和两台真实设备的正式进程验收。
- Darwin ARM64、Windows AMD64、Linux AMD64 的 remotedesktop go vet 均通过；Mac 与 Windows 成对 CLI/Server 构建成功，部署后完整 SHA-256 一致。
- 审查方式为 self_review；未声称独立审查。TLS、会话认证、端口白名单与 Tailnet 入口保持现有安全约束。
- Windows 解锁后重跑持续运动、重连、故障切换，并单独确认 Mac 画面与一次手动按键；不得用锁屏、静态画面、历史 K 记录代替。
- 不把 Moonlight 的平均网络延迟称为 input-to-photon 延迟；尚未进行高速相机或等价的物理端到端测量。
- 不撤销、不提交其他会话的 markdown-desktop 修改。用户明确保留的 perf/memory-20261210 worktree 保留。

## 本地证据

Mac 仓库 `.test-artifacts/network-closure-20261211/`：`v6-stable-result.json`、`v6-stable-samples.json`、`final-reconnect-result.json`、`final-reconnect-samples.json`、`final-reconnect-moonlight.log`、`congestion-fix-vet.json`、`congestion-fix-build-complete.json`、`congestion-stable-invalid-reason.json`、`congestion-stable-result.json`。Windows 验收与部署哈希记录位于用户的 Codex reports/network-closure-20261211 目录。

本记录补充当前用户环境，不扩大既有 R01–R18 的限定范围验收；其余需求本轮状态无变化。总台账见 [Remote Network 主台账](../architecture/remote-network-master-closure-ledger.md)。

# 插件设备路由与业务页面验收补充（2026-12-12）

本补充对应主仓库 `main` 上继 `c689c058a` 之后的设备路由修复。源码在 Mac `/Users/model/projects/feature/ai_home`；Windows 当前目录只保存本会话证据与安装产物。既有七路径传输、启动与取消修复沿用，并在本轮完成新的双向文件传输和页面验收。

## 已完成的修改

- 插件清单、诊断、贡献调用及生命周期管理经过已认证的同源代理，按所选 Server 路由；远端回环隧道使用协议、主机和端口判断，显示配置设备名。
- `plugin-control-client.ts` 在异步操作前后核对绑定设备。安装文件读取、应用计划、实际执行、运行实例、日志和远程桌面 API 均保留发起时设备。
- `use-device-operation-scope.ts` 在组件退出/设备切换时销毁静态确认框，拒绝迟到响应重新创建旧设备确认。
- 桌面与移动应用页面、插件工作区、网络连接器、实例面板及后台任务队列随设备切换重建/清空；应用缓存按设备隔离。
- 应用清单不再等待辅助账号和进程探测；先到的账号缓存也不会丢失。客户端状态尚未返回时显示正在读取，而非误报未安装。
- 插件内使用 AIH 代理入口、读取插件应用描述的嵌套请求也绑定同一设备。
- Apollo 凭据默认遮蔽；没有将密钥写进 URL、日志或验收文档。

## 真实页面验收

通过现有本机页面 `/ui/toolkit?panel=native-resources&plugin=remote-desktop.apps` 操作，使用浏览器 DOM 与截图核对，未新增测试用例：

1. Windows 本机为 4 个插件，Mac (tunnel) 为 10 个插件，设备标题随选择变化。
2. WireGuard 的查看授权回执按钮在 Windows 返回请求 `82145376…`，在 Mac 返回 `6535a88a…`，两者均为系统命令完成、退出码 0。切换后上一设备的操作结果清除，无需为旧请求重新弹授权。
3. 插件内可见网络安装、卸载、配置、启停、重启、探测、握手验证、回执入口，以及远程桌面连接、插件启动、码率、配对和应用管理。
4. Windows 应用清单包含 Apollo / Moonlight / Sunshine 三项与 Windows 路径；Mac 包含 Moonlight / Sunshine 两项与 `~/Applications/Moonlight.app`。
5. 在 Windows 页面点击安装 Sunshine，仅打开计划确认；从第二个同源页面切换到 Mac，原确认在动画结束后数量为 0，原页面显示 Mac 清单。未点击确认执行。切回 Windows 恢复其清单，临时页面已关闭。
6. Mac 桌面当时为 connected，主路 `quic-p2p-ipv6`，4 个传输连接、1 个物理网卡、`aggregationActive=false`，桥 RTT 约 19–25 ms；页面明确告知多个端口不增加宽带总容量。此 RTT 不是输入到显示的端到端延迟。
7. 截图核对功能页使用行内状态，没有大面积警告卡或粗左侧状态竖条。

## 内容与实际路径复测

原始记录 `route-acceptance-20261212-090740.json`，14/14 通过。对 QUIC P2P、Tailscale、WireGuard、Rendezvous、SSH 隧道、Fabric 中继、Server Relay 七条分别强制选路，Windows → Mac / Mac → Windows 各传随机 256 KiB 文件，逐次验证落地大小、SHA-256 和发送端最新实际传输路径。

结束后两端恢复 `preferredTransport=auto`、`transferLanes=1`、同步开启。没有重新传输用户已删除的原 ZIP。

## 构建与审查

- 前端 TypeScript `--noEmit`：exit 0，日志 `final-device-typecheck.log`。
- 正式前端 `node scripts/build-locked.cjs`：exit 0，日志 `final-device-web-build.log`。
- Windows amd64 / Darwin arm64 `CGO_ENABLED=0 go vet ./internal/host/aihserver`：均 exit 0。
- Go 代理改动此前双端 build 已成功，`plugin-routing-build-results.json` 包含命令结果与产物摘要；本轮未再修改 Go 代理逻辑。
- 最终 Web 包 SHA-256：`cf136f6a993b2670a97d997a92087df0fef1d5140129035c300d727726575712`。Mac 正式进程直接服务仓库 `web/dist`；Windows 校验摘要后部署至 `~/.ai_home/web/dist` 并保留原目录以便恢复。
- `final-device-routing-probe.json` 保存认证清单/诊断/调用及匿名拒绝证据。
- 采用 self_review：核对完整 diff、路由代理认证、异步操作设备绑定、弹窗生命周期、逐设备缓存、任务队列与凭据遮蔽。按显式路径提交，提交前后复核范围；不改写历史。

## 仍未满足的真实网络条件

- LAN：Windows `192.168.3.76`、Mac `192.168.31.8`，无两网段双向路由，LAN 路径不可达。不能将公网 QUIC / Tailscale 冒充 LAN；需同局域网或配置实际双向路由后验收。
- 独立多网络：Windows 当前只有以太网上线，Wi-Fi 断开；没有第二条不同出口。多个连接、IPv4/IPv6 或隧道不能证明带宽叠加。用户已选择先完成 P2P 与桌面。
- WireGuard 界面正常读取成功授权回执；公开握手快照有效期 180 秒，过期后显示待验证。成功的文件业务实传不等于新刷新了公开握手快照。
- 低延迟桌面已有实流、RTT 和先前网络/解码统计；本轮没有重新执行人工按键或输入到显示的精确延迟测量。

保留用户明确要求保留的 `perf/memory-20261210` 活跃 worktree；本轮没有新建分支或删除其他会话内容。

## 提交、CI 与最后实流观察

- 代码及本报告已显式路径提交为 `0a35e3f8f93166fd09e8bb1aaeb66589e07f3e28`，23 个文件、526 行增加、313 行删除；推送后 `git ls-remote origin refs/heads/main` 与之相同。
- 该代码提交的 GitHub CI 全部 completed / success：[web-build](https://github.com/madou1217/ai_home/actions/runs/48911588605)、[go-tests](https://github.com/madou1217/ai_home/actions/runs/48911588550)、[provider-contract](https://github.com/madou1217/ai_home/actions/runs/48911588601)。
- 本轮再经 Windows「model的Mac mini」远程窗口实际看到 Moonlight 统计叠层：1280×720、HEVC，30.10–30.13 FPS；网络丢帧、抖动丢帧均 0.00%；平均网络延迟连续观察为 15 / 20 / 11 ms，解码约 1.54 / 1.65 / 1.51 ms。主机处理平均约 4.5–6.6 ms。此为观察时刻统计，不代表长时保证或输入到显示延迟；没有持久保存含其他个人窗口的截图。
- 两次正式状态之间 Mac 继续接收约 27.5 MB，bridgeHealthy=true、Moonlight 仍运行；主路保持原生 QUIC P2P（IPv4 打洞和 IPv6 之间自动优选）。
- 发送端 lane drops 计数包含排队拒绝、过期及发送失败，后续可能经备用路径发送成功，不能与 Moonlight 画面丢帧率等同。对应原始计数保存在 `final-device-media-counters.json`；没有以接收桥 drops=0 覆盖发送端不同计数。
- 最终已跟踪工作区和暂存区干净；仅保留未跟踪的 `plugins/network-socks-http-bridge/__pycache__/`。已结束本会话遗留的两条挂起只读 SSH 查询，没有停止正式隧道、插件或服务。

## 强制选路失败续验（09:32–09:39）

本阶段只补充真实故障验收和状态核对，没有修改产品源码、重新构建或重启服务。

- 只读调用两端 WireGuard 插件的 `authorization-status`，Windows 请求 `82145376…`、Mac 请求 `6535a88a…` 均返回系统命令完成、退出码 0。读取没有发起新授权。公开握手快照已超过 180 秒，因此当前仍显示待验证；没有将历史授权成功写成当前握手证明。
- 真实文件失败验收记录：`pinned-route-failure-20261212-093253.json`，SHA-256 `98299eb43a107c18952917f38450e490a079a4b298bd3a0552212fd43c158aa8`。
- Windows 强制 `lan-direct`，发送新的随机 256 KiB 文件并由 Mac 请求内容。八次观察均 `materialized=false`，没有落地文件，没有新的发送成功回执。对应日志明确记录 `clipboard_selected_fabric_transport_failed`，没有改走 SSH、Tailscale 或其他路径。
- Windows 将 `tailscale` 临时绑定到既有 SSH profile，同时强制 `tailscale`。探测明确显示“请为该路径绑定对应的 Server 配置”。另一个随机 256 KiB 文件同样八次观察未落地、没有新的成功回执，日志记录 `clipboard_transport_unavailable: tailscale`。
- 两个失败场景的内容请求均返回 `cancelled`，在恢复自动选路前已取消。选路和 profile 映射恢复原值；两端最终为 `preferredTransport=auto`、`transferLanes=1`、`syncEnabled=true`。
- 恢复检查有一次 Windows 的 Rendezvous 返回“协调 Server 连接失败”，随后重新探测通过。失败快照保留在 `followup-windows-final-status.json`，恢复快照为 `followup-windows-probe-repeat.json`；没有删除失败记录或宣称长期无波动。
- 针对这次新出现的 Rendezvous 瞬时失败，补做强制该路径双向随机 256 KiB 实传，文件大小、SHA-256 和发送端最新实际路径均匹配，2/2 通过：`route-acceptance-20261212-093725.json`，SHA-256 `83724004200341642acf81149464aff3c7169b09fd8790556e9a055dcda46569`。结束后再次恢复两端自动选路。
- 当前 Mac 正式桌面仍为 connected、bridgeHealthy=true、Moonlight 运行，4 个连接、1 个物理网卡、`aggregationActive=false`，观察主路为原生 `quic-p2p-stun`；Windows 主机侧也报告原生 QUIC P2P。最新桥 RTT 为 43 ms；没有在本阶段重新观察画面统计或测量输入到显示延迟。
- 本阶段仍未具备 LAN 双向路由或第二条独立出口。前者需两端同局域网或两个私网之间真实双向路由；后者按用户此前选择暂缓验收。本阶段故障检查证明严格选路行为，不能代替这两项网络验收。

审查采用 self_review，逐项比对失败日志、成功回执时间、接收端落地文件、配置恢复结果及上述证据摘要。文档交付只涉及本报告的增量，原始证据保留在 `.test-artifacts/plugin-business-ui-20261212/`，不提交脚本、二进制或证据 JSON。

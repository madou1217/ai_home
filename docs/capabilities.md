# 当前能力与验收范围

本文件由 `node scripts/build-docs-site.cjs` 从 [capabilities.json](capabilities.json) 生成。核对日期：2026-12-12；源码基线：`ca6bc747dbc33b67f1cafbdb89d4feca3f9e6429`。

本页按 2026-12-12 的 main 源码及双端验收记录编写。最新公开发行包仍为 2026-12-09 的 v1.0.0，不包含其后的全部修复。

## 业务能力

“实现提供”表示当前入口与代码存在；“真机实测”仅代表对应报告中的设备和操作通过。它们都不等于所有平台、所有上游和所有故障条件通过。

| 能力 | 证据层级 | 用户入口 | 范围与限制 |
| --- | --- | --- | --- |
| 账号与模型 | 实现提供 | 账号管理 / 模型目录 | 具体登录方式、模型和额度读取取决于对应 Provider；目录登记不等于所有平台均已实测。 |
| 本机推理网关 | 实现提供 | aih codex / aih claude | 固定账号 Relay 仍经过 Server；Native Direct 直接使用原生账号。账号和模型须先可用，不承诺任意跨协议能力等价。 |
| 会话与工作区 | 实现提供 | AI 会话 / SSH 开发机 | 原生客户端、受管终端与网页会话有不同生命周期。Connector 不自动启动模型，也不是操作系统沙箱。 |
| 远程桌面插件 | 真机实测 | 开发工具 → 插件与资源 → 远程桌面 → 功能 | 本轮实测 Windows Apollo → Mac Moonlight。其他主客端组合不能沿用这份验收。 |
| Lumen 跨设备内容 | 真机实测 | 剪贴板 Lumen | 七条跨网路径双向文件 14/14 通过，文件为随机 256 KiB。该结果不代表所有大小、网络和时长的覆盖。 |
| 按设备操作插件 | 真机实测 | 开发工具 → 插件与资源 | 已实测 Windows 与 Mac 的插件清单、远程桌面和 WireGuard 页面；不能据此声称每个插件的每项操作都已验收。 |
| 写作与翻译入口 | 实现提供 | 灵感工坊 / 独立桌面客户端 | Markdown 本地文件可离线编辑；翻译需要可用模型。桌面构建依赖系统 WebView，不将构建通过等同于各平台完整验收。 |

## 双端文件路径

七条跨网路径双向随机 256 KiB 文件 14/14 通过。每次核对大小、SHA-256 和发送端最新实际路径；不将探测成功代替实传。

| 路径 | 类型 | Windows → Mac | Mac → Windows | 条件与范围 |
| --- | --- | --- | --- | --- |
| QUIC P2P | 原生加密直连 | 通过 | 通过 | 双端 QUIC 服务和 IPv4 打洞或 IPv6 可达 |
| Tailscale | Tailnet 入口 | 通过 | 通过 | 双端入网、入口身份验证通过；实际可能直连或经 DERP |
| WireGuard | 插件隧道 | 通过 | 通过 | 双端隧道及对端业务监听可达；握手诊断快照独立过期 |
| Rendezvous 打洞 | 协调后 QUIC 直连 | 通过 | 通过 | 独立协调节点可达且两端打洞成功；观察到过瞬时协调连接失败 |
| SSH 隧道 | 加密转发 | 通过 | 通过 | 已认证隧道及对应 Server 入口可用 |
| Fabric 中继 | 独立中继节点 | 通过 | 通过 | 协调、中继、信任与目标业务握手通过 |
| Server Relay | 已认证 HTTPS 入口 | 通过 | 通过 | 绑定匹配同步目标身份的独立 HTTPS Server |
| LAN 直连 | 可路由局域网 | 未通过 | 未通过 | 当前两端跨私网且无双向路由；等待同局域网或真实路由互通 |

## 尚需条件与验收

- **LAN 直连**（等待网络条件）：当前 Windows 与 Mac 位于不同私网，未完成双向 LAN 实传。
- **独立多出口带宽聚合**（等待第二条出口）：当前四个连接只对应一个物理接口，aggregationActive=false；一条 2 Mbps 宽带不会变成 8 Mbps。
- **按键到画面延迟**（未精确测量）：已有实流与网络、解码统计；RTT 不能替代完整输入到显示的端到端延迟。
- **其他平台与长期稳定性**（需分别验收）：Windows 主机到 Mac 客户端的结果不自动覆盖反向、Linux、其他编码器或长期运行。

## 源码与报告

- **账号与模型**：[cmd/aih/account.go](../cmd/aih/account.go)、[application/accounts](../application/accounts)、[web/src/pages/Accounts.tsx](../web/src/pages/Accounts.tsx)。本轮核对实现，未逐平台重验。
- **本机推理网关**：[cmd/aih/run.go](../cmd/aih/run.go)、[cmd/aih/provider_command.go](../cmd/aih/provider_command.go)、[internal/transport/http/relaycore](../internal/transport/http/relaycore)。本轮核对实现，未逐平台重验。
- **会话与工作区**：[web/config/routes.ts](../web/config/routes.ts)、[cmd/aih/workspace.go](../cmd/aih/workspace.go)、[internal/transport/http/webuiworkspaceconnectorapi](../internal/transport/http/webuiworkspaceconnectorapi)。本轮核对实现，未逐平台重验。
- **远程桌面插件**：[plugins/remote-desktop-apps](../plugins/remote-desktop-apps)、[internal/host/aihserver/webui_remote_desktop_routes.go](../internal/host/aihserver/webui_remote_desktop_routes.go)、[internal/runtime/remotedesktop](../internal/runtime/remotedesktop)；[验收记录](reports/2026-12-12-device-routing-acceptance.md)
- **Lumen 跨设备内容**：[application/clipboard](../application/clipboard)、[internal/runtime/clipboardruntime/transfer_send.go](../internal/runtime/clipboardruntime/transfer_send.go)、[internal/runtime/clipboardruntime/transport_routes.go](../internal/runtime/clipboardruntime/transport_routes.go)；[验收记录](reports/2026-12-12-device-routing-acceptance.md)
- **按设备操作插件**：[web/src/services/plugin-control-client.ts](../web/src/services/plugin-control-client.ts)、[web/src/hooks/use-device-operation-scope.ts](../web/src/hooks/use-device-operation-scope.ts)、[web/src/components/toolkit/AihPluginPanel.tsx](../web/src/components/toolkit/AihPluginPanel.tsx)；[验收记录](reports/2026-12-12-device-routing-acceptance.md)
- **写作与翻译入口**：[markdown-desktop/README.md](../markdown-desktop/README.md)、[lingua/README.md](../lingua/README.md)、[web/src/pages/StudioMarkdown.tsx](../web/src/pages/StudioMarkdown.tsx)。本轮核对实现，未逐平台重验。

详细方法和失败记录见[验收说明](guides/verification.md)。历史设计与早期报告按日期阅读，不能单独覆盖当前结论。
